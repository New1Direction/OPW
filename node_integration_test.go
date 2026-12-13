//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"weightlink/credits"
	"weightlink/nodeui"
	"weightlink/protocol"
	"weightlink/transport"
	"weightlink/wire"
)

func requireNodeFile(t *testing.T, path string, kind os.FileMode) {
	t.Helper()
	st, err := os.Lstat(path)
	if err != nil || st.Mode().Type() != kind || st.Mode().Perm() != 0600 {
		t.Fatalf("expected private file %q, mode type %v: %v", filepath.Base(path), kind, err)
	}
}

// This setup check needs neither sockets nor an installed model.
func TestNodePrivateSetup(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	model := "fixture:local"
	weights := filepath.Join(dir, "placeholder")
	if err := os.WriteFile(weights, []byte("synthetic bundle fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "manifest.json")
	makeManifest := func() error { return run(ctx, []string{"manifest", "--model", model, "--out", file}) }
	if err := makeManifest(); err != nil {
		t.Fatal(err)
	}
	requireNodeFile(t, file, 0)
	if makeManifest() == nil {
		t.Fatal("manifest command overwrote an existing file")
	}
	m, err := measure(ctx, file, model, false)
	if err != nil || !m.unchanged() || raw(m.digest, 32) == nil {
		t.Fatal("invalid manifest", err)
	}
	if _, err = measure(ctx, file, "different", false); err == nil {
		t.Fatal("wrong model accepted")
	}
	if err = os.WriteFile(weights, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if m.unchanged() {
		t.Fatal("changed file did not invalidate measurement")
	}
	if _, err = measure(ctx, file, model, false); err == nil {
		t.Fatal("stale manifest accepted")
	}
	for _, c := range []nodeui.Config{{Mode: "standard"}, {Mode: "confidential", Consent: true}, {Mode: "unknown", Consent: true}} {
		if startProvider(ctx, c, operatorOptions{}, func(nodeui.Event) {}, false) == nil {
			t.Fatal("invalid provider setup accepted")
		}
	}
	parent := t.TempDir()
	if err = os.Chmod(parent, 0755); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(parent, "exposed.db")
	if run(ctx, []string{"credits", "issue", "--db", db, "--out", filepath.Join(parent, "unused"), "--amount", "100"}) == nil {
		t.Fatal("credit operation accepted a shared directory")
	}
	unsafe := filepath.Join(parent, "open-token")
	if err = os.WriteFile(unsafe, []byte(sampleHash()), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(unsafe, 0644); err != nil {
		t.Fatal(err)
	}
	if run(ctx, []string{"credits", "proof", "--in", unsafe, "--out", filepath.Join(parent, "proof")}) == nil {
		t.Fatal("accepted a credential visible to other users")
	}
}

func nodeBalances(t *testing.T, db string) creditResponse {
	t.Helper()
	conn, err := net.DialTimeout("unix", adminAt(db), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err = conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if err = json.NewEncoder(conn).Encode(creditCommand{Action: "balances"}); err != nil {
		t.Fatal(err)
	}
	var out creditResponse
	if err = json.NewDecoder(conn).Decode(&out); err != nil || out.Error != "" || out.Secret != "" || !out.Totals.Conserved {
		t.Fatal("invalid administrative response", err)
	}
	return out
}

// A synthetic local HTTP handler exercises the standard (priced) path. Its
// fabricated counters stay in a temporary database. There is no real model,
// public connection, payout connector or external credit transfer.
func TestNodePricedLoopback(t *testing.T) {
	if os.Getenv("WEIGHTLINK_TEST_SOCKET") != "1" {
		t.Skip("set WEIGHTLINK_TEST_SOCKET=1 for loopback TCP and Unix socket integration")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("", "wl-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	db := filepath.Join(dir, "test.db")
	const model = "fixture:local"
	const question = "FIXTURE_PRIVATE_PROMPT_92"
	const answer = "FIXTURE_PRIVATE_REPLY_14"
	var calls atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /api/tags":
			fmt.Fprintf(w, `{"models":[{"name":%q,"digest":%q}]}`, model, strings.Repeat("ab", 32))
		case "GET /v1/models":
			fmt.Fprintf(w, `{"data":[{"id":%q}]}`, model)
		case "POST /v1/chat/completions":
			b, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
			if err != nil || !bytes.Contains(b, []byte(question)) || bytes.Contains(b, []byte(`"spend"`)) || r.Header.Get("Authorization") != "" {
				t.Error("wrong engine payload or credential disclosure")
				http.Error(w, "bad payload", 400)
				return
			}
			if calls.Add(1) == 1 {
				close(entered)
				select {
				case <-release:
				case <-r.Context().Done():
					return
				case <-ctx.Done():
					return
				}
				fmt.Fprintf(w, `{"model":%q,"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":%q}}],"usage":{"prompt_tokens":6,"completion_tokens":4,"total_tokens":10}}`, model, answer)
			} else {
				http.Error(w, "PRIVATE_BACKEND_FAILURE", 503)
			}
		default:
			t.Error("unexpected request to local engine")
			http.NotFound(w, r)
		}
	}))
	defer fake.Close()
	l, err := listen("127.0.0.1:0", false)
	if err != nil {
		t.Fatal(err)
	}
	relayDone := make(chan error, 1)
	go func() { relayDone <- serve(ctx, l, transport.New(nil), "", "") }()
	defer func() {
		cancel()
		if err := <-relayDone; err != nil {
			t.Error(err)
		}
	}()
	dest, err := target("http://" + l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer dest.client.CloseIdleConnections()
	config := nodeui.Config{Mode: "standard", Name: "Offline fixture", Model: model, Consent: true, Engine: fake.URL + "/v1", Credits: db, Relays: []string{dest.origin}, Workers: 2, Context: 128, InputPrice: 1_000_000, OutputPrice: 2_000_000, MaxAttempts: 5}
	providerCtx, stop := context.WithCancel(ctx)
	ready := make(chan struct{}, 1)
	done := make(chan struct{})
	var providerErr error
	var mu sync.Mutex
	var stats nodeui.Event
	var id string
	go func() {
		defer close(done)
		providerErr = startProvider(providerCtx, config, operatorOptions{}, func(e nodeui.Event) {
			mu.Lock()
			defer mu.Unlock()
			if e.Provider != "" {
				id = e.Provider
			}
			if e.SetMetrics {
				stats = e
			}
			if e.Connected > 0 {
				select {
				case ready <- struct{}{}:
				default:
				}
			}
		}, false)
	}()
	defer func() { stop(); <-done }()
	select {
	case <-ready:
	case <-done:
		t.Fatal("operator stopped before registration", providerErr)
	case <-ctx.Done():
		t.Fatal("operator registration timed out")
	}
	requireNodeFile(t, db, 0)
	requireNodeFile(t, db+".seed", 0)
	requireNodeFile(t, adminAt(db), os.ModeSocket)
	mu.Lock()
	pin := id
	mu.Unlock()
	p := &peer{relays: []*relayTarget{dest}, pins: []string{pin}, maxIn: config.InputPrice, maxOut: config.OutputPrice}
	routes, err := p.directory(ctx)
	if err != nil || len(routes) != 1 || routes[0].Simulation || !protocol.ValidSigningKey(pin) {
		t.Fatal("expected registered local fixture", err)
	}
	route := routes[0]
	if nodeBalances(t, db).Required != 256 {
		t.Fatal("wrong required balance")
	}
	command := func(args ...string) error { return run(ctx, append([]string{"credits"}, args...)) }
	issue := func(amount, target string) error {
		return command("issue", "--db", db, "--amount", amount, "--out", target)
	}
	redeem := func(in, out string) error { return command("redeem", "--db", db, "--in", in, "--out", out) }
	owner := filepath.Join(dir, "owner")
	if issue("255", owner) == nil {
		t.Fatal("underfunded issuance accepted")
	}
	if err = issue("1000", owner); err != nil {
		t.Fatal(err)
	}
	requireNodeFile(t, owner, 0)
	if issue("1000", owner) == nil {
		t.Fatal("overwrote an owner credential")
	}
	proofPath := filepath.Join(dir, "proof")
	if err = command("proof", "--in", owner, "--out", proofPath); err != nil {
		t.Fatal(err)
	}
	requireNodeFile(t, proofPath, 0)
	proof, err := privateText(proofPath)
	if err != nil || raw(proof, 32) == nil {
		t.Fatal("invalid spend proof")
	}
	type result struct {
		a      wire.Answer
		record *entry
		err    error
	}
	ask := func(spend string) result {
		a, e, err := p.ask(ctx, route, wire.Chat{Spend: spend, Messages: []wire.Message{{Role: "user", Content: question}}, MaxTokens: 16}, nil)
		return result{a, e, err}
	}
	if v := ask(""); v.err == nil || v.record != nil || calls.Load() != 0 {
		t.Fatal("unfunded job reached inference")
	}
	finished := make(chan result, 1)
	go func() { finished <- ask(proof) }()
	select {
	case <-entered:
	case v := <-finished:
		t.Fatal("funded call failed before backend", v.err)
	case <-ctx.Done():
		t.Fatal("funded request stalled")
	}
	if totals := nodeBalances(t, db).Totals; totals.Reserved != 1000 || totals.Available != 0 || totals.Earned != 0 {
		t.Fatal("missing full reservation")
	}
	change := filepath.Join(dir, "change")
	if redeem(owner, change) == nil {
		t.Fatal("redeemed a live hold")
	}
	if v := ask(proof); v.err == nil || calls.Load() != 1 {
		t.Fatal("spent the held capability twice")
	}
	close(release)
	v := <-finished
	if v.err != nil || v.a.Content != answer || v.record == nil || protocol.VerifyReceipt(v.record.Receipt) != nil {
		t.Fatal("missing signed result", v.err)
	}
	if b := nodeBalances(t, db).Totals; b.Issued != 1000 || b.Reserved != 0 || b.Earned != 14 || b.Outstanding != 14 || b.Paid != 0 || b.Refundable != 986 {
		t.Fatal("incorrect settlement")
	}
	if v = ask(proof); v.err == nil || calls.Load() != 1 {
		t.Fatal("accepted a settled capability")
	}
	if err = redeem(owner, change); err != nil {
		t.Fatal(err)
	}
	if redeem(owner, filepath.Join(dir, "duplicate")) == nil {
		t.Fatal("redeemed the same change twice")
	}
	next, err := privateText(change)
	if err != nil {
		t.Fatal(err)
	}
	secondProof, err := credits.SpendSecret(next)
	if err != nil || secondProof == proof {
		t.Fatal("failed to rotate credentials")
	}
	if v = ask(secondProof); v.err == nil || v.record != nil || strings.Contains(v.err.Error(), "PRIVATE_BACKEND_FAILURE") {
		t.Fatal("failed backend accepted or leaked private text")
	}
	if b := nodeBalances(t, db).Totals; b.Reserved != 0 || b.Refundable != 986 || b.Earned != 14 || b.Paid != 0 {
		t.Fatal("failed call was charged")
	}
	mu.Lock()
	counts := stats
	mu.Unlock()
	if counts.Attempts != 2 || counts.Errors != 1 || counts.Served != 1 || counts.Active != 0 || calls.Load() != 2 {
		t.Fatal("operator metrics disagree with backend")
	}
	stop()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("provider shutdown timed out")
	}
	if providerErr != nil && !errors.Is(providerErr, context.Canceled) {
		t.Fatal(providerErr)
	}
	if _, err = os.Lstat(adminAt(db)); !os.IsNotExist(err) {
		t.Fatal("admin socket remains after cancellation")
	}
	refund := filepath.Join(dir, "refund")
	if err = redeem(change, refund); err != nil {
		t.Fatal("offline redemption", err)
	}
	requireNodeFile(t, refund, 0)
	store, err := credits.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	b, err := store.Reconcile()
	if err != nil || !b.Conserved || b.Available != 986 || b.Refundable != 0 || b.Earned != 14 || b.Outstanding != 14 {
		t.Fatal("ledger did not survive restart", err)
	}
}
