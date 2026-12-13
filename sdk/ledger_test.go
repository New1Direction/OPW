//go:build unix

package sdk

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"weightlink/credits"
	pb "weightlink/gen/weightlink/v2"
	"weightlink/protocol"
	"weightlink/wire"
)

// Run the SDK stream state machine against an isolated bbolt journal. This
// test-only backend and its keys have no connection to a deployed model.
func TestEncryptedPrepaymentAndSettlement(t *testing.T) {
	store, err := credits.Open(filepath.Join(t.TempDir(), "accounting.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	const clients = 16
	cfg := exampleConfig()
	cfg.Ledger = store
	cfg.Registration.ContextTokens = 128
	cfg.Registration.Concurrency = clients
	cfg.Registration.InputPrice = 1000000
	cfg.Registration.OutputPrice = 2000000
	if _, err := New(cfg); err == nil {
		t.Fatal("simulator accepted a production ledger")
	}
	want := wire.Chat{Messages: []wire.Message{{Role: "user", Content: "offline fixture"}}, MaxTokens: 8}
	var calls atomic.Int32
	var fail, mismatch atomic.Bool
	release := make(chan struct{})
	cfg.Backend = backendFunc(func(ctx context.Context, _ string, chat wire.Chat, emit func(string) error) (wire.Answer, error) {
		calls.Add(1)
		if !reflect.DeepEqual(chat, want) {
			t.Error("engine received a credit proof or unexpected input")
			return wire.Answer{}, errors.New("unexpected engine input")
		}
		select {
		case <-release:
		case <-ctx.Done():
			return wire.Answer{}, ctx.Err()
		}
		if err := emit("o"); err != nil {
			return wire.Answer{}, err
		}
		if fail.Load() {
			return wire.Answer{}, errors.New("fixture stopped after partial answer")
		}
		if !mismatch.Load() {
			if err := emit("k"); err != nil {
				return wire.Answer{}, err
			}
		}
		return wire.Answer{Content: "ok", FinishReason: "stop", Usage: &wire.Usage{Prompt: 3, Completion: 2}}, nil
	})
	unfunded := cfg
	unfunded.Ledger = nil
	if _, err := New(unfunded); err == nil {
		t.Fatal("priced provider accepted without accounting")
	}
	link, reg := openStream(t, provider(t, cfg))
	balances := func() credits.Totals {
		t.Helper()
		n, err := store.Reconcile()
		if err != nil || !n.Conserved {
			t.Fatalf("unreconciled ledger: %v", err)
		}
		return n
	}
	issue := func(amount uint64) string {
		t.Helper()
		token, err := store.IssueCapped(reg.Provider, reg.Model, amount, time.Now().Add(time.Hour), reg.InputPrice, reg.OutputPrice)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	seal := func(token string) (*pb.Frame, *protocol.Reader) {
		t.Helper()
		chat := want
		var err error
		if token != "" {
			chat.Spend, err = credits.SpendSecret(token)
			if err != nil {
				t.Fatal(err)
			}
		}
		q, r, err := protocol.Seal(reg, chat)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := proto.Marshal(q)
		if err != nil || token != "" && (bytes.Contains(raw, []byte(chat.Spend)) || bytes.Contains(raw, []byte(token))) {
			t.Fatal("public query exposed a capability")
		}
		return &pb.Frame{Body: &pb.Frame_Query{Query: q}}, r
	}
	expectFailure := func(token, code string) {
		t.Helper()
		f, _ := seal(token)
		link.in <- f
		got := link.read(t).GetFailure()
		if got.GetId() != f.GetQuery().Id || got.GetCode() != code {
			t.Fatalf("expected %s, received %q", code, got.GetCode())
		}
	}
	minimum := credits.RequiredBalance(reg)
	expectFailure("", "denied")
	expectFailure(issue(minimum-1), "denied")
	if calls.Load() != 0 {
		t.Fatal("unfunded request reached the backend")
	}

	// Each request has a unique query ID. Only the shared proof prevents
	// simultaneous purchases while one backend invocation is blocked.
	token := issue(minimum)
	batch := make([]*pb.Frame, clients)
	readers := make(map[string]*protocol.Reader)
	for i := range batch {
		frame, r := seal(token)
		batch[i] = frame
		readers[frame.GetQuery().Id] = r
	}
	go func() {
		for _, f := range batch {
			select {
			case link.in <- f:
			case <-link.ctx.Done():
				return
			}
		}
	}()
	for range clients - 1 {
		f := link.read(t).GetFailure()
		if f.GetCode() != "denied" || readers[f.GetId()] == nil {
			t.Fatal("competing spend admitted or rejected twice")
		}
		delete(readers, f.Id)
	}
	if n := balances(); n.Reserved != minimum || n.Earned != 0 {
		t.Fatal("missing exclusive hold")
	}
	close(release)
	last := link.read(t).GetChunk()
	reader := readers[last.GetId()]
	if reader == nil {
		t.Fatal("unexpected winning request")
	}
	if !last.GetFinal() || last.GetIndex() != 0 {
		t.Fatal("paid text escaped before the signed final answer")
	}
	if protocol.VerifyReceipt(last.GetReceipt()) != nil || last.Receipt.Simulation {
		t.Fatal("missing signed completion")
	}
	if _, a, err := reader.Read(last); err != nil || a == nil || a.Content != "ok" {
		t.Fatal("invalid final transcript")
	}
	if n := balances(); n.Earned != 7 || n.Outstanding != 7 || n.Reserved != 0 || n.Refundable != minimum-7 {
		t.Fatalf("incorrect settlement %+v", n)
	}
	expectFailure(token, "denied")
	if calls.Load() != 1 {
		t.Fatal("spent proof reached backend twice")
	}

	fail.Store(true)
	retry := issue(minimum)
	expectFailure(retry, "backend")
	if n := balances(); n.Earned != 7 || n.Reserved != 0 || n.Refundable != 2*minimum-7 || calls.Load() != 2 {
		t.Fatalf("failure consumed credit %+v", n)
	}
	reclaimed, err := store.Redeem(retry)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Redeem(retry); err == nil {
		t.Fatal("duplicate refund")
	}
	fail.Store(false)
	mismatch.Store(true)
	expectFailure(reclaimed, "backend")
	if n := balances(); n.Earned != 7 || n.Reserved != 0 || n.Refundable != 2*minimum-7 {
		t.Fatal("mismatched partial and final answer was charged")
	}
}

func TestPaidCancellationWithholdsPartialText(t *testing.T) {
	store, err := credits.Open(filepath.Join(t.TempDir(), "canceled.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	cfg := exampleConfig()
	cfg.Ledger = store
	cfg.Registration.InputPrice = 1000000
	ctx, abort := context.WithCancel(t.Context())
	defer abort()
	cfg.Backend = backendFunc(func(_ context.Context, _ string, _ wire.Chat, emit func(string) error) (wire.Answer, error) {
		if err := emit("partial"); err != nil {
			t.Fatal(err)
		}
		abort()
		return wire.Answer{}, ctx.Err()
	})
	p := provider(t, cfg)
	r := p.Registration()
	amount := credits.RequiredBalance(r)
	token, err := store.Issue(r.Provider, r.Model, amount, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	proof, err := credits.SpendSecret(token)
	if err != nil {
		t.Fatal(err)
	}
	q, _, err := protocol.Seal(r, wire.Chat{Spend: proof, Messages: []wire.Message{{Role: "user", Content: "offline cancellation"}}, MaxTokens: 8})
	if err != nil {
		t.Fatal(err)
	}
	last, code := p.execute(ctx, q, func(*pb.Chunk) error {
		t.Error("unsettled paid delta escaped")
		return nil
	})
	if last != nil || code != "deadline" {
		t.Fatal("canceled query returned a completion")
	}
	n, err := store.Reconcile()
	if err != nil || n.Earned != 0 || n.Refundable != amount || n.Reserved != 0 {
		t.Fatalf("canceled charge %+v %v", n, err)
	}
}
