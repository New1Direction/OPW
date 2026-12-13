//go:build unix

package main

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"weightlink/credits"
	pb "weightlink/gen/weightlink/v2"
	"weightlink/protocol"
	"weightlink/wire"
)

// Synthetic accounting only, from sealed query to private outbox to local journal.
func TestLocalSettlementToJournal(t *testing.T) {
	if os.Getenv("WEIGHTLINK_TEST_SOCKET") != "1" {
		t.Skip("loopback disabled")
	}
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	dir := t.TempDir()
	must(os.Chmod(dir, 0700))
	db, e := credits.Open(filepath.Join(dir, "ledger.db"))
	must(e)
	defer db.Close()
	journal, e := openJournal(filepath.Join(dir, "journal.db"), false)
	must(e)
	defer journal.Close()
	key := strings.Repeat("s", 32)
	srv := httptest.NewServer(&sink{db: journal, secret: []byte(key)})
	defer srv.Close()
	enc := base64.RawURLEncoding.EncodeToString
	_, sig, e := ed25519.GenerateKey(rand.Reader)
	must(e)
	sk, e := ecdh.X25519().GenerateKey(rand.Reader)
	must(e)
	r := &pb.Registration{Model: "fixture", Name: "fixture", EncryptionKey: enc(sk.PublicKey().Bytes()), WeightsSha256: enc(make([]byte, 32)), ContextTokens: 16, Concurrency: 1, Sequence: 1, Expires: time.Now().Unix() + 120, InputPrice: 250001, OutputPrice: 500000}
	must(protocol.SignRegistration(r, sig))
	owner, e := db.IssueCapped(r.Provider, r.Model, 10, time.Now().Add(time.Hour), r.InputPrice, r.OutputPrice)
	must(e)
	proof, e := credits.SpendSecret(owner)
	must(e)
	q, _, e := protocol.Seal(r, wire.Chat{Spend: proof, Messages: []wire.Message{{Role: "user", Content: "accounting test"}}, MaxTokens: 5})
	must(e)
	c, w, e := protocol.Open(r, q, sk, sig)
	must(e)
	must(db.Reserve(c.Spend, r, q, time.Now()))
	chunk, e := w.Finish(wire.Answer{Content: "synthetic answer", FinishReason: "stop", Usage: &wire.Usage{Prompt: 3, Completion: 2, Cached: 1}})
	must(e)
	must(db.Settle(chunk.Receipt))
	if db.Payout(t.Context(), srv.URL+route, strings.Repeat("f", 32)) == nil {
		t.Fatal("bad secret accepted")
	}
	bal, e := db.Reconcile()
	must(e)
	if bal.Outstanding != 2 || bal.Paid != 0 || !bal.Conserved {
		t.Fatal("lost notification")
	}
	for range 2 {
		must(db.Payout(t.Context(), srv.URL+route, key))
	}
	v, e := summary(journal)
	must(e)
	bal, e = db.Reconcile()
	must(e)
	if !bal.Conserved || v.Count != 1 || v.Amount != 2 || v.ExternalPayments || bal.Outstanding != 0 || bal.Paid != v.Amount {
		t.Fatal("mismatched ledgers")
	}
}
