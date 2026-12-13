package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"weightlink/protocol"
)

// All providers, authority keys and requests here are local test fixtures.
// Unlike a ResponseRecorder, an HTTP server exercises chunked transfer and
// delivery of a provisional stream’s receipt only after EOF.
func TestProvisionalReceiptTrailer(t *testing.T) {
	for _, mode := range []string{"live", "terminal", "revoked", "bad-signature", "no-policy", "no-te", "no-te-substring", "no-te-disabled", "no-te-duplicate", "no-receipt", "no-opt-in-duplicate", "no-plain-text"} {
		t.Run(mode, func(t *testing.T) {
			p, f := newSSEFixture(t, "policy")
			f.mode = mode
			if mode == "revoked" {
				f.mode = "live"
			}
			if mode == "no-policy" {
				p.trust = nil
			}
			server := httptest.NewServer(p.site(true, false))
			defer server.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 7*time.Second)
			defer cancel()
			body := `{"model":"fixture","messages":[{"role":"user","content":"Test"}],"stream":true,"stream_options":{"include_usage":true},"max_tokens":32}`
			if mode == "no-plain-text" {
				body = strings.TrimSuffix(body, "}") + `,"tools":[{"type":"function","function":{"name":"test"}}]}`
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/v1/chat/completions", strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Weightlink-Provisional", "true")
			if mode == "no-opt-in-duplicate" {
				req.Header.Add("X-Weightlink-Provisional", "true")
			}
			if mode != "no-receipt" {
				req.Header.Set(includeReceiptHeader, "true")
			}
			if mode != "no-te" {
				req.Header.Set("TE", "trailers")
			}
			switch mode {
			case "no-te-substring":
				req.Header.Set("TE", "notrailers")
			case "no-te-disabled":
				req.Header.Set("TE", "trailers;q=0")
			case "no-te-duplicate":
				req.Header.Add("TE", "trailers")
			}
			resp, err := server.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if strings.HasPrefix(mode, "no-") {
				if resp.StatusCode != 400 || resp.Header.Get("X-Weightlink-Stream") != "" {
					t.Fatalf("unsafe opt-in: %d", resp.StatusCode)
				}
				return
			}
			want := "provisional"
			if mode == "terminal" {
				want = "verified"
			}
			if resp.StatusCode != 200 || resp.Header.Get("X-Weightlink-Stream") != want || resp.Header.Get("X-Weightlink-Simulation") != "false" || resp.Header.Get("X-Weightlink-Provider") != f.r.Provider {
				t.Fatalf("wrong response: %d %v", resp.StatusCode, resp.Header)
			}
			if (want == "provisional" && resp.Header.Get(receiptHeader) != "") || resp.Trailer.Get(receiptHeader) != "" {
				t.Fatal("receipt exposed before EOF")
			}
			var stream strings.Builder
			scan := bufio.NewScanner(resp.Body)
			first := false
			for scan.Scan() {
				line := scan.Text()
				stream.WriteString(line)
				if !first && strings.Contains(line, `"content":"First "`) {
					first = true
					if mode == "revoked" {
						if err = os.WriteFile(p.trust.Grants, []byte("[]"), 0600); err != nil {
							t.Fatal(err)
						}
					}
					// The upstream fixture cannot finish until this text arrived.
					close(f.first)
				}
			}
			if err = scan.Err(); err != nil {
				t.Fatal(err)
			}
			data := stream.String()
			if mode == "revoked" || mode == "bad-signature" {
				if !first || !strings.Contains(data, `"code":"verification_failed"`) || strings.Contains(data, "[DONE]") || strings.Contains(data, "prompt_tokens") || resp.Trailer.Get(receiptHeader) != "" {
					t.Fatalf("failed stream looked valid: %s", data)
				}
				return
			}
			if !strings.HasSuffix(data, "data: [DONE]") || strings.Count(data, "First ") != 1 || strings.Count(data, "世界") != 1 || !strings.Contains(data, `"total_tokens":12`) {
				t.Fatalf("incomplete or duplicated stream: %s", data)
			}
			receipts := append(resp.Trailer.Values(receiptHeader), resp.Header.Values(receiptHeader)...)
			if len(receipts) != 1 || (want == "provisional" && len(resp.Trailer.Values(receiptHeader)) != 1) {
				t.Fatalf("expected exactly one receipt, got %d in headers and %d in trailers", len(resp.Header.Values(receiptHeader)), len(resp.Trailer.Values(receiptHeader)))
			}
			raw, err := base64.RawURLEncoding.Strict().DecodeString(receipts[0])
			var record entry
			if err != nil || decodeStrict(raw, &record) != nil || record.Grant == nil || protocol.VerifyReceipt(record.Receipt) != nil {
				t.Fatal("invalid signed record")
			}
			r := record.Receipt
			if r.Provider != f.r.Provider || r.Model != f.r.Model || r.EncryptionKey != f.r.EncryptionKey || r.Simulation || r.PromptTokens != 10 || r.CompletionTokens != 2 || !p.trust.accepts(*record.Grant, r.Provider, r.EncryptionKey, r.Model, r.Finished) {
				t.Fatal("trailer binding or verifier signature mismatch")
			}
		})
	}
}

// Exercise the actual benchmark binary, including policy preflight, local
// admission, contribution of verified receipts and buffered-mode labelling.
// No model, external host or production grant is involved.
func TestPrivatebenchProvisionalCLI(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the local benchmark command")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	binary := filepath.Join(t.TempDir(), "privatebench")
	build := exec.CommandContext(ctx, "go", "build", "-mod=readonly", "-o", binary, "./cmd/privatebench")
	build.Env = append(os.Environ(), "GOPROXY=off", "GOTOOLCHAIN=local")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build benchmark: %v, %s", err, out)
	}
	for _, mode := range []string{"policy", "terminal", "bad-signature"} {
		t.Run(mode, func(t *testing.T) {
			p, f := newSSEFixture(t, "policy")
			f.mode = mode
			server := httptest.NewServer(p.site(true, false))
			defer server.Close()
			policyPath := filepath.Join(t.TempDir(), "policy.json")
			policyData, err := json.Marshal(p.trust)
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(policyPath, policyData, 0600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(ctx, binary, "--run", "--url", server.URL, "--policy", policyPath, "--model", f.r.Model, "--duration", "10s", "--calls", "1", "--concurrency", "1", "--max-tokens", "32")
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			data, err := cmd.Output()
			var report struct {
				OK       bool            `json:"ok"`
				Attempts int             `json:"attempts"`
				Verified int             `json:"verified_calls"`
				Total    int             `json:"total_tokens"`
				Live     int             `json:"provisional_streams"`
				Buffered int             `json:"buffered_streams"`
				First    json.RawMessage `json:"live_first_content_ms"`
			}
			if json.Unmarshal(data, &report) != nil || report.Attempts != 1 {
				t.Fatalf("missing benchmark report: %v %s %s", err, stderr.String(), data)
			}
			if mode == "bad-signature" {
				if err == nil || report.OK || report.Verified != 0 || report.Total != 0 {
					t.Fatal("invalid completion counted")
				}
				return
			}
			if err != nil || !report.OK || report.Verified != 1 || report.Total != 12 || report.Live+report.Buffered != 1 || (report.Live == 1) != (mode == "policy") || bytes.Equal(report.First, []byte("null")) != (mode == "terminal") {
				t.Fatalf("wrong benchmark classification: %v %s %s", err, stderr.String(), data)
			}
		})
	}
}
