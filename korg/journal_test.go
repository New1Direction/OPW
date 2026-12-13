package korg

import (
	"bufio"
	"bytes"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pb "weightlink/gen/weightlink/v2"
	"weightlink/protocol"
	"weightlink/wire"
)

func row(t *testing.T, withGrant bool) string {
	t.Helper()
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	sk, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	weights := sha256.Sum256([]byte("test-only weights manifest"))
	reg := &pb.Registration{Name: "Hidden name", Model: "Hidden model ✨", EncryptionKey: base64.RawURLEncoding.EncodeToString(sk.PublicKey().Bytes()),
		WeightsSha256: base64.RawURLEncoding.EncodeToString(weights[:]), ContextTokens: 2048, Concurrency: 1, Sequence: 1,
		Expires: time.Now().Unix() + 120, Simulation: !withGrant}
	if err := protocol.SignRegistration(reg, key); err != nil {
		t.Fatal(err)
	}
	request, reader, err := protocol.Seal(reg, wire.Chat{Messages: []wire.Message{{Role: "user", Content: "Hidden question"}}, MaxTokens: 64})
	if err != nil {
		t.Fatal(err)
	}
	_, writer, err := protocol.Open(reg, request, sk, key)
	if err != nil {
		t.Fatal(err)
	}
	usage := wire.Usage{Prompt: 12, Completion: 7}
	if withGrant {
		usage.Cached = 2
	}
	reply, err := writer.Finish(wire.Answer{Content: "Hidden answer", Usage: &usage, FinishReason: "stop"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := reader.Read(reply); err != nil {
		t.Fatal(err)
	}
	r := reply.Receipt
	// Match the on-disk meter entry, including protobuf zero omissions.
	entry := struct {
		Receipt     *pb.Receipt `json:"receipt"`
		Endorsement *grant      `json:"endorsement,omitempty"`
	}{Receipt: r}
	if withGrant {
		// Shape only. No trusted verifier is configured for journal export.
		entry.Endorsement = &grant{Provider: r.Provider, Key: r.EncryptionKey, Model: r.Model, Image: r.InputHash,
			Weights: reg.WeightsSha256, Evidence: r.OutputHash, From: r.Finished, Until: r.Finished + 30, Signature: r.Signature}
	}
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(entry); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestRoundTrip(t *testing.T) {
	dir := t.TempDir()
	ledger, journal, anchor := filepath.Join(dir, "input"), filepath.Join(dir, "journal"), filepath.Join(dir, "tip")
	a, b := row(t, false), row(t, true)
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) string {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	write(ledger, a+b)
	run := func(mode string) error {
		return Command([]string{mode, "--ledger", ledger, "--journal", journal, "--checkpoint", anchor})
	}
	if err := run("export"); err != nil {
		t.Fatal(err)
	}
	if err := run("verify"); err != nil {
		t.Fatal(err)
	}
	if err := run("export"); err == nil {
		t.Fatal("overwrote existing artifacts")
	}
	events, tip := read(journal), read(anchor)
	for _, s := range []string{"Hidden", "signature\"", "encryption_key", "provider\"", "endorsement", "ciphertext", "input_hash", "finished"} {
		if strings.Contains(events, s) {
			t.Fatalf("leaked %q", s)
		}
	}
	lines := strings.Split(strings.TrimSuffix(events, "\n"), "\n")
	if len(lines) != 2 {
		t.Fatal("expected two checks")
	}
	prev := strings.Repeat("0", 64)
	for i, line := range lines {
		var event map[string]any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		if event["prev_hash"] != prev || event["seq_id"] != float64(i+1) {
			t.Fatal("bad link")
		}
		result := event["result"].(map[string]any)
		if result["simulation"] != (i == 0) || result["prompt_tokens"] != float64(12) || result["completion_tokens"] != float64(7) ||
			result["cached_tokens"] != float64(i*2) || event["args"].(map[string]any)["protocol"] != "weightlink/2" {
			t.Fatal("wrong simulation label, protocol or counters")
		}
		prev = event["entry_hash"].(string)
	}
	if tip != "{\"entry_hash\":\""+prev+"\",\"seq_id\":2}\n" {
		t.Fatal("unusable terminal anchor")
	}
	for _, tc := range [][3]string{
		{b + a, events, tip}, {a, lines[0] + "\n", tip}, {a + b, events + lines[0] + "\n", tip},
		{a + b, events, ""}, {a + b, events, tip + tip}, {a + b, strings.Replace(events, "true", "false", 1), tip},
		{a + " " + b, events, tip},
	} {
		write(ledger, tc[0])
		write(journal, tc[1])
		write(anchor, tc[2])
		if err := run("verify"); err == nil {
			t.Fatal("accepted altered evidence")
		}
	}
}

func TestRejectsMalformedInputWithoutPublishing(t *testing.T) {
	a, b := row(t, false), row(t, true)
	for name, data := range map[string]string{
		"empty": "", "duplicate": a + a, "blank": a + "\n", "partial": a + strings.TrimSuffix(b, "\n"),
		"oversized":          strings.Repeat(" ", 65536) + a,
		"wrong signature":    strings.Replace(a, `"completion_tokens":7`, `"completion_tokens":8`, 1),
		"dropped simulation": strings.Replace(a, `,"simulation":true`, "", 1),
		"dropped cache":      strings.Replace(b, `,"cached_tokens":2`, "", 1),
		"null cache":         strings.Replace(b, `"cached_tokens":2`, `"cached_tokens":null`, 1),
		"duplicate field":    strings.Replace(b, `"cached_tokens":2`, `"cached_tokens":2,"cached_tokens":2`, 1),
		"extra field":        strings.Replace(a, `"receipt":`, `"prompt":"private","receipt":`, 1),
		"case alias":         strings.Replace(a, `"id"`, `"ID"`, 1),
		"wrong grant":        strings.Replace(b, "Hidden model", "different", 1),
		"invalid bytes":      a + "\xff\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if _, err := export(strings.NewReader(data), filepath.Join(dir, "journal"), filepath.Join(dir, "anchor")); err == nil {
				t.Fatal("accepted")
			}
			if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
				t.Fatal("partial files left behind")
			}
		})
	}
}

// Optional data-only interoperability check against the two frozen ASCII
// vectors. This reads the spec's test data, without executing external code.
func TestKorgASCIIVectors(t *testing.T) {
	root := os.Getenv("KORG_LEDGER_SPEC_DIR")
	if root == "" {
		t.Skip("set KORG_LEDGER_SPEC_DIR to a local korg-ledger-v1 spec directory")
	}
	var manifest struct {
		Vectors []struct {
			File string `json:"file"`
			Tip  string `json:"tip_entry_hash"`
		} `json:"vectors"`
	}
	raw, err := os.ReadFile(filepath.Join(root, "conformance.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"basic-intact.jsonl", "nested-intact.jsonl"} {
		data, err := os.ReadFile(filepath.Join(root, "vectors", file))
		if err != nil {
			t.Fatal(err)
		}
		scan := bufio.NewScanner(bytes.NewReader(data))
		prev := strings.Repeat("0", 64)
		for scan.Scan() {
			var event map[string]any
			if err := json.Unmarshal(scan.Bytes(), &event); err != nil {
				t.Fatal(err)
			}
			if event["prev_hash"] != prev {
				t.Fatal("incorrect previous hash")
			}
			want := event["entry_hash"]
			delete(event, "entry_hash")
			delete(event, "event_sig")
			prev, err = chain(event)
			if err != nil || prev != want {
				t.Fatalf("%s hash mismatch", file)
			}
		}
		if err := scan.Err(); err != nil {
			t.Fatal(err)
		}
		expected := ""
		for _, v := range manifest.Vectors {
			if v.File == file {
				expected = v.Tip
			}
		}
		if prev != expected {
			t.Fatalf("%s tip mismatch", file)
		}
	}
}
