package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pb "weightlink/gen/weightlink/v2"
	"weightlink/wire"
)

type mock func(*http.Request) (*http.Response, error)

func (m mock) RoundTrip(r *http.Request) (*http.Response, error) { return m(r) }

// The receipt trailer becomes visible only after reading through EOF.
type trailerBody struct {
	io.ReadCloser
	t     http.Header
	token string
}

func (b trailerBody) Read(buf []byte) (int, error) {
	n, e := b.ReadCloser.Read(buf)
	if e == io.EOF && b.token != "" {
		b.t.Set(receiptHeader, b.token)
	}
	return n, e
}

func TestBounds(t *testing.T) {
	args := strings.Fields("--url http://127.0.0.1:1234 --policy policy.json --model fixture --duration 2s --concurrency 4 --calls 10")
	if _, e := parse(args); e == nil {
		t.Fatal("missing run accepted")
	}
	args = append(args, "--run")
	if _, e := parse(args); e != nil {
		t.Fatal(e)
	}
	for _, extra := range []string{"--url http://external.invalid:8988", "--url http://user@127.0.0.1:1", "--url http://127.0.0.1:1/chat", "--calls 0", "--concurrency 33", "--duration 25h"} {
		if _, e := parse(append(args, strings.Fields(extra)...)); e == nil {
			t.Errorf("accepted %s", extra)
		}
	}
}
func TestMeasure(t *testing.T) {
	for _, mode := range []string{"live", "buffered", "simulation", "bad_signature", "bad_grant", "replay", "missing", "short", "usage", "config"} {
		t.Run(mode, func(t *testing.T) {
			b64 := base64.RawURLEncoding.EncodeToString
			str := func(n int) string { b := make([]byte, n); rand.Read(b); return b64(b) }
			pub, key, _ := ed25519.GenerateKey(nil)
			ap, ak, _ := ed25519.GenerateKey(nil)
			now := time.Now().Unix()
			b := bench{options: options{origin: "http://127.0.0.1:9000", model: "fixture", duration: time.Minute, workers: 1, calls: 2, tokens: 32}, p: policy{pins{b64(ap), str(32), str(32)}, filepath.Join(t.TempDir(), "grants.json")}}
			g := endorsement{b64(pub), str(32), b.model, b.p.Image, b.p.Weights, str(32), now - 20, now + 200, ""}
			g.Signature = b64(ed25519.Sign(ak, wire.Frame("weightlink/2/cpu-gpu-approval", g.Provider, g.Encryption, g.Model, g.Image, g.Weights, g.Evidence, fmt.Sprint(g.From), fmt.Sprint(g.Until))))
			data, _ := json.Marshal([]endorsement{g})
			if err := os.WriteFile(b.p.Grants, data, 0600); err != nil {
				t.Fatal(err)
			}
			if mode == "bad_grant" {
				g.Signature = str(64)
			}
			count := 0
			id := str(16)
			b.client = &http.Client{Transport: mock(func(req *http.Request) (*http.Response, error) {
				res := &http.Response{StatusCode: 200, Header: http.Header{}, Trailer: http.Header{}}
				if req.URL.Path == "/config.json" {
					cfg, _ := json.Marshal(map[string]any{"api": mode != "config", "version": 2, "mode": "client", "policy": b.p.pins})
					res.Body = io.NopCloser(bytes.NewReader(cfg))
					return res, nil
				}
				count++
				if req.Header.Get("TE") != "trailers" || req.Header.Get("X-Weightlink-Provisional") != "true" || req.Header.Get("X-Weightlink-Include-Receipt") != "true" {
					t.Error("missing opt-in")
				}
				if mode != "replay" {
					id = str(16)
				}
				q := &pb.Receipt{Id: id, Provider: g.Provider, EncryptionKey: g.Encryption, Model: g.Model, InputHash: str(32), OutputHash: str(32), PromptTokens: 10, CompletionTokens: 2, CachedTokens: 3, Finished: time.Now().Unix()}
				q.Signature = b64(ed25519.Sign(key, wire.Frame("weightlink/2/receipt", q.Id, q.Provider, q.EncryptionKey, q.Model, q.InputHash, q.OutputHash, fmt.Sprint(q.Finished), "10", "2", "3", "0")))
				if mode == "bad_signature" {
					q.Signature = str(64)
				}
				rec, _ := json.Marshal(map[string]any{"receipt": q, "endorsement": g})
				token := b64(rec)
				res.Header.Set("Content-Type", "text/event-stream")
				res.Header.Set("X-Weightlink-Stream", "provisional")
				res.Header.Set("X-Weightlink-Provider", g.Provider)
				res.Header.Set("X-Weightlink-Simulation", fmt.Sprint(mode == "simulation"))
				if mode == "buffered" {
					res.Header.Set("X-Weightlink-Stream", "verified")
					res.Header.Set(receiptHeader, token)
					token = ""
				}
				if mode == "missing" {
					token = ""
				}
				var s strings.Builder
				for _, tail := range []string{`"choices":[{"index":0,"delta":{"role":"assistant"}}]`, `"choices":[{"index":0,"delta":{"content":"ok"}}]`, `"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]`, `"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12,"prompt_tokens_details":{"cached_tokens":3}}`} {
					fmt.Fprintf(&s, "data: {\"id\":\"a\",\"model\":\"fixture\",\"object\":\"chat.completion.chunk\",%s}\n\n", tail)
				}
				if mode != "short" {
					s.WriteString("data: [DONE]\n\n")
				}
				text := s.String()
				if mode == "usage" {
					text = strings.ReplaceAll(text, "tokens\":12", "tokens\":15")
				}
				res.Body = trailerBody{io.NopCloser(strings.NewReader(text)), res.Trailer, token}
				return res, nil
			})}
			var out bytes.Buffer
			err := b.runBench(t.Context(), &out)
			if mode == "config" {
				if count != 0 || err == nil {
					t.Fatal("dispatched without policy")
				}
				return
			}
			var result map[string]any
			if json.Unmarshal(out.Bytes(), &result) != nil {
				t.Fatal("report missing")
			}
			switch mode {
			case "live", "buffered":
				if err != nil || result["total_tokens"] != float64(24) || result["cached_tokens_in_prompt"] != float64(6) || (result["live_first_content_ms"] != nil) != (mode == "live") {
					t.Fatalf("%s %v", out.String(), err)
				}
			case "replay":
				if err == nil || result["verified_calls"] != float64(1) {
					t.Fatal("replay counted")
				}
			default:
				if err == nil || result["verified_calls"] != float64(0) {
					t.Fatalf("bad run: %s", out.String())
				}
			}
		})
	}
}
