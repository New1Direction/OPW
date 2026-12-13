package main

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	pb "weightlink/gen/weightlink/v2"
	"weightlink/protocol"
	"weightlink/wire"
)

func auditFixture(t *testing.T, simulated bool) (*entry, *policy, *pb.Registration) {
	t.Helper()
	_, sign, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	session, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	r := &pb.Registration{EncryptionKey: raw64(session.PublicKey().Bytes()), Name: "Offline fixture", Model: "fixture", Simulation: simulated, ContextTokens: 256, Concurrency: 1, WeightsSha256: sampleHash(), Sequence: 1, Expires: time.Now().Unix() + 120}
	if err = protocol.SignRegistration(r, sign); err != nil {
		t.Fatal(err)
	}
	chat := wire.Chat{Messages: []wire.Message{{Role: "user", Content: "private request"}}, MaxTokens: 40}
	q, reader, err := protocol.Seal(r, chat)
	if err != nil {
		t.Fatal(err)
	}
	_, w, err := protocol.Open(r, q, session, sign)
	if err != nil {
		t.Fatal(err)
	}
	ch, err := w.Finish(wire.Answer{Content: "private reply", FinishReason: "stop", Usage: &wire.Usage{Prompt: 100, Completion: 20, Cached: 30}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = reader.Read(ch); err != nil {
		t.Fatal(err)
	}
	authority, sk, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	p := &policy{Authority: raw64(authority), Weights: r.WeightsSha256, Image: sampleHash(), Grants: filepath.Join(t.TempDir(), "grants.json")}
	g := endorsement{Provider: r.Provider, EncryptionKey: r.EncryptionKey, Model: r.Model, Image: p.Image, Weights: p.Weights, Evidence: sampleHash(), From: ch.Receipt.Finished - 2, Until: ch.Receipt.Finished + 120}
	g.Signature = raw64(ed25519.Sign(sk, g.message()))
	b, _ := json.Marshal([]endorsement{g})
	if err = os.WriteFile(p.Grants, b, 0600); err != nil {
		t.Fatal(err)
	}
	return &entry{Receipt: ch.Receipt, Grant: &g}, p, r
}

func TestDayReport(t *testing.T) {
	// All keys and counters are test data, even for the production-flag branch.
	first, p, r := auditFixture(t, false)
	sim, sp, sr := auditFixture(t, true)
	if !p.allows(r, time.Now()) || sp.allows(sr, time.Now()) || p.allows(sr, time.Now()) {
		t.Fatal("approval gate")
	}
	if err := os.WriteFile(p.Grants, []byte("[]"), 0600); err != nil {
		t.Fatal(err)
	}
	if p.allows(r, time.Now()) {
		t.Fatal("revocation missed")
	}
	path := filepath.Join(t.TempDir(), "usage.jsonl")
	l, err := openLedger(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []*entry{first, sim, first} {
		if err = l.write(e); err != nil {
			t.Fatal(err)
		}
	}
	l.f.Close()
	b, err := os.ReadFile(path)
	if err != nil || bytes.Contains(b, []byte("private request")) || bytes.Contains(b, []byte("private reply")) {
		t.Fatal("plaintext found or missing log")
	}
	at := time.Unix(first.Receipt.Finished, 0)
	data := append(b, []byte("{}\n")...)
	rep, err := summarize(bytes.NewReader(data), at.Add(time.Minute), p)
	if err != nil || rep.Signed.Calls != 1 || rep.Duplicates != 1 || rep.Invalid != 1 || rep.Approved != rep.Signed || rep.Sim != rep.Signed || rep.Approved.Total != 120 || rep.Approved.Cached != 30 || rep.AboveReference != 1090000001-120 || rep.ToTarget != 1200000000-120 {
		t.Fatalf("%+v %v", rep, err)
	}
	for _, tc := range []struct {
		end  time.Time
		want int64
	}{{at, 0}, {at.Add(24 * time.Hour), 1}, {at.Add(24*time.Hour + time.Second), 0}} {
		v, err := summarize(bytes.NewReader(data), tc.end, nil)
		if err != nil || v.Signed.Calls != tc.want || v.Approved.Total != 0 {
			t.Fatalf("window or missing authority: %+v", v)
		}
	}
	first.Grant.Weights = sampleHash()
	var changed bytes.Buffer
	json.NewEncoder(&changed).Encode(first)
	first.Receipt.CompletionTokens++
	json.NewEncoder(&changed).Encode(first)
	rep, err = summarize(&changed, at.Add(time.Minute), p)
	if err != nil || rep.Approved.Total != 0 || rep.Signed.Total != 120 || rep.Invalid != 1 {
		t.Fatal(rep, err)
	}
}

func TestLedgerRejectsDamagedFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage")
	if err := os.WriteFile(path, []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := openLedger(path); err == nil {
		t.Fatal("accepted partial ledger")
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := openLedger(path); err == nil {
		t.Fatal("accepted exposed ledger")
	}
	if err := run(context.Background(), []string{"report", "--end", "2050-01-01T00:00:00Z", "--ledger", path}); err == nil {
		t.Fatal("future window")
	}
}
