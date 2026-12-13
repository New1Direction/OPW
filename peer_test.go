package main

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	pb "weightlink/gen/weightlink/v2"
	"weightlink/gen/weightlink/v2/pbconnect"
	"weightlink/protocol"
	"weightlink/wire"
)

// Test directories run entirely in memory. A failed dispatch still counts
// as a send, because a peer cannot infer whether a backend started work.
type peerDirectory struct {
	pbconnect.NetworkServiceClient
	rows    []*pb.Listing
	offline bool
	calls   atomic.Int32
}

func (d *peerDirectory) List(context.Context, *connect.Request[pb.ListRequest]) (*connect.Response[pb.ListResponse], error) {
	if d.offline {
		return nil, errors.New("offline")
	}
	return connect.NewResponse(&pb.ListResponse{Listings: d.rows}), nil
}

func (d *peerDirectory) Generate(_ context.Context, q *connect.Request[pb.Query]) (*connect.ServerStreamForClient[pb.Chunk], error) {
	d.calls.Add(1)
	if protocol.ValidateQuery(q.Msg) != nil || bytes.Contains(q.Msg.Ciphertext, []byte("private question")) {
		panic("expected a sealed request")
	}
	return nil, connect.NewError(connect.CodeUnavailable, errors.New("uncertain delivery"))
}

func newPeerRegistration(t *testing.T) (*pb.Registration, ed25519.PrivateKey) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	encryption, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	r := &pb.Registration{Name: "Test", Model: "fixture", EncryptionKey: base64.RawURLEncoding.EncodeToString(encryption.PublicKey().Bytes()),
		WeightsSha256: base64.RawURLEncoding.EncodeToString(make([]byte, 32)), Concurrency: 4, ContextTokens: 8192,
		InputPrice: 5, OutputPrice: 10, Sequence: 1, Expires: time.Now().Unix() + 120}
	if err := protocol.SignRegistration(r, key); err != nil {
		t.Fatal(err)
	}
	return r, key
}

func TestPeerDirectoryFiltersAndDeduplicates(t *testing.T) {
	r, k := newPeerRegistration(t)
	other, _ := newPeerRegistration(t)
	bad := proto.CloneOf(r)
	bad.Name = "changed"
	a := &peerDirectory{rows: []*pb.Listing{{Registration: r, Available: 1}, {Registration: other, Available: 4},
		{Registration: bad, Available: 4}, {Registration: r, Available: 5}}}
	b := &peerDirectory{rows: []*pb.Listing{{Registration: r, Available: 3}}}
	p := &peer{pins: []string{r.Provider}, maxIn: 5, maxOut: 10, model: r.Model, relays: []*relayTarget{
		{origin: "a", rpc: a}, {origin: "b", rpc: b}, {origin: "offline", rpc: &peerDirectory{offline: true}}}}
	get := func(want string) {
		t.Helper()
		items, err := p.directory(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if want == "" {
			if len(items) != 0 {
				t.Fatalf("unexpected listing %v", items[0].Registration)
			}
			return
		}
		if len(items) != 1 || items[0].dest.origin != want || items[0].Provider != r.Provider {
			t.Fatalf("wrong route for %s", want)
		}
	}
	get("b") // pin, signature, and advertised capacity all apply
	a.rows[0].Available = 3
	get("a") // equal capacity uses stable origin ordering
	p.maxIn = 4
	get("")
	p.maxIn, p.maxOut = 5, 9
	get("")
	p.maxOut, p.model = 10, "different"
	get("")
	p.model = r.Model
	p.trust = &policy{}
	get("")
	p.trust = nil
	sim := proto.CloneOf(r)
	sim.Simulation = true
	sim.Sequence++
	if err := protocol.SignRegistration(sim, k); err != nil {
		t.Fatal(err)
	}
	a.rows = []*pb.Listing{{Registration: sim, Available: 1}}
	b.rows = nil
	get("")
	p.allowSim = true
	get("a")
	a.rows = []*pb.Listing{{Registration: r, Available: 4}}
	get("") // a signed rollback is still stale
	a.rows = make([]*pb.Listing, 513)
	b.offline = true
	if _, err := p.directory(t.Context()); err == nil {
		t.Fatal("oversized directory accepted")
	}
}

func TestPeerRenewalAndSessionBinding(t *testing.T) {
	r, k := newPeerRegistration(t)
	d := &peerDirectory{rows: []*pb.Listing{{Registration: r, Available: 2}}}
	p := &peer{maxIn: 5, maxOut: 10, relays: []*relayTarget{{origin: "one", rpc: d}}}
	refresh := func() {
		t.Helper()
		if items, err := p.directory(t.Context()); err != nil || len(items) != 1 {
			t.Fatalf("refresh failed: %v", err)
		}
	}
	refresh()
	q := &pb.Query{Provider: r.Provider, RegistrationSignature: r.Signature, Model: r.Model, EncryptionKey: r.EncryptionKey}
	renew := func(rotate bool) {
		t.Helper()
		next := proto.CloneOf(d.rows[0].Registration)
		next.Sequence++
		if rotate {
			newKey, _ := newPeerRegistration(t)
			next.EncryptionKey = newKey.EncryptionKey
		}
		if err := protocol.SignRegistration(next, k); err != nil {
			t.Fatal(err)
		}
		d.rows[0].Registration = next
		refresh()
	}
	renew(false)
	if prev := p.registered(q); prev == nil || prev.Signature != r.Signature {
		t.Fatal("refresh race dropped a valid signature")
	}
	changed := proto.CloneOf(q)
	changed.Model = "another"
	if p.registered(changed) != nil {
		t.Fatal("model substitution accepted")
	}
	renew(true)
	if p.registered(q) != nil {
		t.Fatal("old encryption session remained active")
	}
}

func TestPeerSelectionAndNoFailover(t *testing.T) {
	r, _ := newPeerRegistration(t)
	other, _ := newPeerRegistration(t)
	a := &peerDirectory{rows: []*pb.Listing{{Registration: r, Available: 4}}}
	b := &peerDirectory{rows: []*pb.Listing{{Registration: r, Available: 3}, {Registration: other, Available: 1}}}
	p := &peer{pins: []string{r.Provider, other.Provider}, maxIn: 5, maxOut: 10, relays: []*relayTarget{{origin: "a", rpc: a}, {origin: "b", rpc: b}}}
	routes, err := p.directory(t.Context())
	if err != nil || len(routes) != 2 {
		t.Fatalf("directory: %v", err)
	}
	if _, err := choose(routes, r.Model, int(r.ContextTokens)); err == nil {
		t.Fatal("ignored context limit")
	}
	best, err := choose(routes, r.Model, 32)
	if err != nil || best.dest.origin != "a" {
		t.Fatalf("wrong selection: %v", err)
	}
	chat := wire.Chat{Messages: []wire.Message{{Role: "user", Content: "private question"}}, MaxTokens: 32}
	got, record, err := p.ask(t.Context(), best, chat, nil)
	if err == nil || got.Content != "" || record != nil || a.calls.Load() != 1 || b.calls.Load() != 0 {
		t.Fatal("failed dispatch was retried or treated as success")
	}
	p.maxOut = 0
	if _, _, err := p.ask(t.Context(), best, chat, nil); err == nil || a.calls.Load() != 1 {
		t.Fatal("price cap not rechecked at dispatch")
	}
	best.free = 0
	if _, err := choose([]*route{best}, r.Model, 32); err == nil {
		t.Fatal("busy provider was selected")
	}
}

func TestPeerOriginAndLoopbackGuards(t *testing.T) {
	for _, origin := range []string{"http://relay.invalid", "https://user@relay.invalid", "https://relay.invalid/path", "https://relay.invalid?redirect=x", "https://relay.invalid#pin", "http://127.0.0.1:0"} {
		if _, err := target(origin); err == nil {
			t.Errorf("accepted %s", origin)
		}
	}
	dest, err := target("http://localhost:8989")
	if err != nil || dest.origin != "http://127.0.0.1:8989" {
		t.Fatalf("loopback resolution: %v", err)
	}
	dest.client.CloseIdleConnections()
	h := (&peer{}).site(true, false)
	for _, tc := range []struct{ host, caller, origin string }{
		{"evil.invalid:9000", "127.0.0.1:1", ""},
		{"127.0.0.1:9000", "192.0.2.1:1", ""},
		{"127.0.0.1:9000", "127.0.0.1:1", "https://evil.invalid"},
	} {
		req := httptest.NewRequest(http.MethodGet, "http://"+tc.host+"/config.json", nil)
		req.RemoteAddr = tc.caller
		req.Header.Set("Origin", tc.origin)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 403 {
			t.Fatalf("loopback guard failed: %+v", tc)
		}
	}
}
