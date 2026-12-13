//go:build unix

package credits

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	pb "weightlink/gen/weightlink/v2"
	"weightlink/protocol"
	"weightlink/wire"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func reject(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("unexpected success")
	}
}

type fixture struct {
	s    *Store
	path string
	reg  *pb.Registration
	k    ed25519.PrivateKey
	sk   *ecdh.PrivateKey
}

func setup(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{path: filepath.Join(t.TempDir(), "credits.db")}
	var err error
	f.s, err = Open(f.path)
	check(t, err)
	t.Cleanup(func() { f.s.Close() })
	_, f.k, err = ed25519.GenerateKey(rand.Reader)
	check(t, err)
	f.sk, err = ecdh.X25519().GenerateKey(rand.Reader)
	check(t, err)
	f.reg = &pb.Registration{Model: "fixture", Name: "test", EncryptionKey: enc.EncodeToString(f.sk.PublicKey().Bytes()), WeightsSha256: enc.EncodeToString(make([]byte, 32)), ContextTokens: 16, Concurrency: 2, Sequence: 1, Expires: time.Now().Unix() + 120, InputPrice: 250001, OutputPrice: 500000}
	check(t, protocol.SignRegistration(f.reg, f.k))
	return f
}
func (f *fixture) issue(t *testing.T, n uint64) (string, string) {
	t.Helper()
	token, err := f.s.IssueCapped(f.reg.Provider, f.reg.Model, n, time.Now().Add(time.Hour), f.reg.InputPrice, f.reg.OutputPrice)
	check(t, err)
	proof, err := SpendSecret(token)
	check(t, err)
	return token, proof
}
func (f *fixture) request(t *testing.T) (*pb.Query, *pb.Receipt) {
	t.Helper()
	q, _, err := protocol.Seal(f.reg, wire.Chat{Messages: []wire.Message{{Role: "user", Content: "offline accounting fixture"}}, MaxTokens: 5})
	check(t, err)
	_, w, err := protocol.Open(f.reg, q, f.sk, f.k)
	check(t, err)
	c, err := w.Finish(wire.Answer{Content: "fixture", FinishReason: "stop", Usage: &wire.Usage{Prompt: 3, Completion: 2, Cached: 1}})
	check(t, err)
	return q, c.Receipt
}
func (f *fixture) reopen(t *testing.T) {
	t.Helper()
	check(t, f.s.Close())
	s, err := Open(f.path)
	check(t, err)
	f.s = s
}
func (f *fixture) totals(t *testing.T) Totals {
	t.Helper()
	n, err := f.s.Reconcile()
	check(t, err)
	if !n.Conserved {
		t.Fatal("balance lost")
	}
	return n
}

func TestConcurrentSpendSettleAndReclaim(t *testing.T) {
	f := setup(t)
	token, proof := f.issue(t, 10)
	q, r := f.request(t)
	reject(t, f.s.Reserve(token, f.reg, q, time.Now()))
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			if f.s.Reserve(proof, f.reg, q, time.Unix(r.Finished, 0)) == nil {
				wins.Add(1)
			}
		})
	}
	wg.Wait()
	if wins.Load() != 1 || f.totals(t).Reserved != 10 {
		t.Fatal("double reservation")
	}
	_, err := f.s.Redeem(token)
	reject(t, err)
	other := proto.CloneOf(r)
	other.PromptTokens++
	reject(t, f.s.Settle(other))
	check(t, f.s.Settle(r))
	check(t, f.s.Settle(r))
	reject(t, f.s.Refund(q.Id))
	if a := f.totals(t); a.Earned != 2 || a.Outstanding != 2 || a.Refundable != 8 || a.Paid != 0 {
		t.Fatalf("rounding or accounting %+v", a)
	}
	_, err = f.s.Redeem(proof)
	reject(t, err)
	var replacements = make(chan string, 32)
	for range 32 {
		wg.Go(func() {
			if token, err := f.s.Redeem(token); err == nil {
				replacements <- token
			}
		})
	}
	wg.Wait()
	if len(replacements) != 1 || f.totals(t).Available != 8 {
		t.Fatal("duplicate change")
	}
	next, err := SpendSecret(<-replacements)
	check(t, err)
	reject(t, f.s.Reserve(next, f.reg, q, time.Now()))
	q2, _ := f.request(t)
	reject(t, f.s.Reserve(proof, f.reg, q2, time.Now()))
	check(t, f.s.Reserve(next, f.reg, q2, time.Now()))
	check(t, f.s.Refund(q2.Id))
	check(t, f.s.Refund(q2.Id))
	b, err := os.ReadFile(f.path)
	check(t, err)
	for _, secret := range []string{token, proof, next, "offline accounting fixture"} {
		if bytes.Contains(b, []byte(secret)) {
			t.Fatal("sensitive data persisted")
		}
	}
}

func TestPriceSessionAndSimulationGates(t *testing.T) {
	f := setup(t)
	_, proof := f.issue(t, 8)
	saved := proto.CloneOf(f.reg)
	for _, change := range []func(*pb.Registration){
		func(r *pb.Registration) { r.InputPrice++ },
		func(r *pb.Registration) { r.OutputPrice++ },
		func(r *pb.Registration) { r.Model = "other" },
		func(r *pb.Registration) { r.Simulation = true },
	} {
		f.reg = proto.CloneOf(saved)
		change(f.reg)
		check(t, protocol.SignRegistration(f.reg, f.k))
		q, r := f.request(t)
		reject(t, f.s.Reserve(proof, f.reg, q, time.Unix(r.Finished, 0)))
		reject(t, f.s.Settle(r))
	}
	f.reg = saved
	q, r := f.request(t)
	q.Ciphertext[0] ^= 1
	check(t, f.s.Reserve(proof, f.reg, q, time.Unix(r.Finished, 0)))
	reject(t, f.s.Settle(r))
	check(t, f.s.Refund(q.Id))
	_, proof = f.issue(t, 7)
	q, r = f.request(t)
	reject(t, f.s.Reserve(proof, f.reg, q, time.Unix(r.Finished, 0)))
	reject(t, f.s.Settle(r))
	a := f.totals(t)
	if a.Earned != 0 || a.Refundable != 8 || a.Available != 7 {
		t.Fatalf("invalid earnings %+v", a)
	}
}

func TestRequiredBalance(t *testing.T) {
	r := &pb.Registration{ContextTokens: protocol.MaxContextTokens, InputPrice: protocol.MaxPrice}
	if RequiredBalance(r) != 135168000000 {
		t.Fatal("incorrect maximum")
	}
	r.ContextTokens = 10
	r.InputPrice = 1
	r.OutputPrice = 100001
	if RequiredBalance(r) != 2 {
		t.Fatal("wrong ceiling or rate")
	}
}

func TestRecoveryExpiryAndLock(t *testing.T) {
	f := setup(t)
	if db, err := Open(f.path); err == nil {
		db.Close()
		t.Fatal("second writer")
	}
	token, proof := f.issue(t, 10)
	q, r := f.request(t)
	check(t, f.s.Reserve(proof, f.reg, q, time.Unix(r.Finished, 0)))
	f.reopen(t)
	reject(t, f.s.Settle(r))
	if f.totals(t).Refundable != 10 {
		t.Fatal("lost abandoned reservation")
	}
	_, err := f.s.Redeem(token)
	check(t, err)
	_, err = f.s.Issue(f.reg.Provider, f.reg.Model, math.MaxUint64, time.Now().Add(time.Hour))
	reject(t, err)
	_, err = f.s.Issue(f.reg.Provider, f.reg.Model, 1, time.Now().Add(-time.Second))
	reject(t, err)
	short, err := f.s.Issue(f.reg.Provider, f.reg.Model, 1, time.Now().Add(10*time.Second))
	check(t, err)
	expired, _ := SpendSecret(short)
	q, _ = f.request(t)
	reject(t, f.s.Reserve(expired, f.reg, q, time.Now().Add(20*time.Second)))
	other, _, err := ed25519.GenerateKey(rand.Reader)
	check(t, err)
	_, err = f.s.Issue(enc.EncodeToString(other), f.reg.Model, 1, time.Now().Add(time.Hour))
	reject(t, err)
	check(t, f.s.Close())
	check(t, os.Chmod(f.path, 0644))
	_, err = Open(f.path)
	reject(t, err)
	check(t, os.Chmod(f.path, 0600))
	check(t, os.Symlink(f.path, f.path+".link"))
	_, err = Open(f.path + ".link")
	reject(t, err)
}

type fakeTransport func(*http.Request) (*http.Response, error)

func (f fakeTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestOutboxCrashRetryAndStrictAck(t *testing.T) {
	f := setup(t)
	_, proof := f.issue(t, 10)
	q, r := f.request(t)
	check(t, f.s.Reserve(proof, f.reg, q, time.Unix(r.Finished, 0)))
	check(t, f.s.Settle(r))
	const endpoint = "https://fixture.invalid/post"
	secret := strings.Repeat("s", 32)
	count := 0
	var first string
	rt := fakeTransport(func(req *http.Request) (*http.Response, error) {
		count++
		data, err := io.ReadAll(req.Body)
		check(t, err)
		req.Body.Close()
		var notice Notification
		check(t, json.Unmarshal(data, &notice))
		key := req.Header.Get("Idempotency-Key")
		if count == 1 {
			first = key
		}
		if key == "" || key != first || notice.ID != key || notice.Amount != 2 || notice.Provider != f.reg.Provider {
			t.Fatal("incorrect payout")
		}
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(key + "\n"))
		mac.Write(data)
		if req.Header.Get("X-Weightlink-Signature") != hex.EncodeToString(mac.Sum(nil)) {
			t.Fatal("missing MAC")
		}
		status := 200
		ack := "{\"id\":\"" + key + "\"}"
		switch count {
		case 1:
			ack = "{\"id\":\"wrong\"}"
		case 2:
			ack += "{}"
		case 3:
			status = 302
		}
		return &http.Response{StatusCode: status, Header: http.Header{"Location": []string{"https://other.invalid/"}}, Body: io.NopCloser(strings.NewReader(ack))}, nil
	})
	for _, bad := range []string{"http://nonlocal.invalid/pay", "https://user@fixture.invalid/pay", "https://fixture.invalid/pay?secret"} {
		reject(t, f.s.payout(context.Background(), bad, secret, rt))
	}
	for range 3 {
		reject(t, f.s.payout(t.Context(), endpoint, secret, rt))
		f.reopen(t)
		if f.totals(t).Outstanding != 2 {
			t.Fatal("missing pending payout")
		}
	}
	check(t, f.s.payout(t.Context(), endpoint, secret, rt))
	f.reopen(t)
	check(t, f.s.payout(t.Context(), endpoint, secret, rt))
	if a := f.totals(t); a.Paid != 2 || a.Outstanding != 0 || a.Earned != 2 || count != 4 {
		t.Fatalf("failed ACK or duplicate delivery %+v", a)
	}
}

func TestAbandonedHoldAndSettleRefundRace(t *testing.T) {
	f := setup(t)
	token, proof := f.issue(t, 10)
	f.reg.Expires = time.Now().Unix() + 70
	check(t, protocol.SignRegistration(f.reg, f.k))
	q, r := f.request(t)
	check(t, f.s.Reserve(proof, f.reg, q, time.Now().Add(-245*time.Second)))
	reject(t, f.s.Settle(r))
	if a := f.totals(t); a.Reserved != 0 || a.Refundable != 10 {
		t.Fatal("expired hold retained")
	}
	replacement, err := f.s.Redeem(token)
	check(t, err)
	proof, err = SpendSecret(replacement)
	check(t, err)
	q, r = f.request(t)
	check(t, f.s.Reserve(proof, f.reg, q, time.Unix(r.Finished, 0)))
	success := make(chan bool, 2)
	go func() { success <- f.s.Settle(r) == nil }()
	go func() { success <- f.s.Refund(q.Id) == nil }()
	if <-success == <-success {
		t.Fatal("settle and refund did not serialize")
	}
	a := f.totals(t)
	if a.Earned+a.Refundable != 10 || a.Reserved != 0 {
		t.Fatal("bad balance after race")
	}
}
