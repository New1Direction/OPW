package sdk

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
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

func exampleConfig() Config {
	h := sha256.Sum256([]byte("synthetic fixture"))
	return Config{Registration: &pb.Registration{Name: "Test", Model: "test/model", WeightsSha256: base64.RawURLEncoding.EncodeToString(h[:]), ContextTokens: 8192, Concurrency: 1}, Backend: Sim{}}
}

func provider(t *testing.T, c Config) *Provider {
	t.Helper()
	p, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func query(t *testing.T, r *pb.Registration) (*pb.Query, *protocol.Reader) {
	t.Helper()
	q, reader, err := protocol.Seal(r, wire.Chat{Messages: []wire.Message{{Role: "user", Content: "synthetic check"}}, MaxTokens: 64})
	if err != nil {
		t.Fatal(err)
	}
	return q, reader
}

type backendFunc func(context.Context, string, wire.Chat, func(string) error) (wire.Answer, error)

func (fn backendFunc) Complete(ctx context.Context, m string, c wire.Chat, emit func(string) error) (wire.Answer, error) {
	return fn(ctx, m, c, emit)
}

func TestSessionAndConfiguration(t *testing.T) {
	c := exampleConfig()
	_, key, _ := ed25519.GenerateKey(nil)
	c.Key = key
	first, second := provider(t, c), provider(t, c)
	a, b := first.Registration(), second.Registration()
	if !a.Simulation || a.Provider != b.Provider || a.EncryptionKey == b.EncryptionKey || protocol.VerifyRegistration(a, time.Now()) != nil {
		t.Fatal("identity or per-session key error")
	}
	a.Model = "tampered"
	c.Registration.Name = "modified"
	clear(key)
	if r := first.Registration(); r.Name != "Test" || r.Model != "test/model" {
		t.Fatal("mutable descriptor leaked")
	}
	r, err := first.registration(a.Sequence, time.Now())
	if err != nil || protocol.VerifyRegistration(r, time.Now()) != nil {
		t.Fatal("mutable signing key leaked")
	}
	for _, address := range []string{"http://example.test", "https://user@host", "http://127.0.0.1:0", "https://host/query?x=1"} {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := first.Serve(ctx, address, http.DefaultClient); err == nil || errors.Is(err, context.Canceled) {
			t.Errorf("invalid address accepted %q", address)
		}
	}
	c = exampleConfig()
	c.Fault = "not-a-fault"
	if _, err := New(c); err == nil {
		t.Fatal("invalid fault accepted")
	}
	c.Backend = backendFunc(Sim{}.Complete)
	c.Fault = "stall"
	c.Registration.Simulation = true
	if _, err := New(c); err == nil {
		t.Fatal("fault injection allowed for a non-Sim backend")
	}
}

func TestReplayAfterAuthentication(t *testing.T) {
	p := provider(t, exampleConfig())
	q, _ := query(t, p.Registration())
	bad := proto.CloneOf(q)
	bad.Ciphertext[0] ^= 1
	sink := func(*pb.Chunk) error { return nil }
	if _, code := p.execute(t.Context(), bad, sink); code != "invalid" {
		t.Fatal(code)
	}
	var ok, replays atomic.Int32
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			_, code := p.execute(t.Context(), q, sink)
			switch code {
			case "":
				ok.Add(1)
			case "replay":
				replays.Add(1)
			}
		})
	}
	wg.Wait()
	if ok.Load() != 1 || replays.Load() != 11 {
		t.Fatal("non-atomic replay reservation")
	}
}

func TestDeltaBoundariesAndAuthorization(t *testing.T) {
	content := strings.Repeat("界", 12000)
	for _, stage := range []string{"approved", "before", "during", "after"} {
		t.Run(stage, func(t *testing.T) {
			c := exampleConfig()
			allowed := stage != "before"
			c.Allow = func(r *pb.Registration) bool { r.Model = "modified"; return allowed }
			c.Backend = backendFunc(func(ctx context.Context, model string, chat wire.Chat, emit func(string) error) (wire.Answer, error) {
				if stage == "before" || model != "test/model" {
					t.Fatal("unexpected inference")
				}
				if err := emit(content); err != nil {
					return wire.Answer{}, err
				}
				if stage == "after" {
					allowed = false
				}
				return wire.Answer{Content: content, Usage: &wire.Usage{Prompt: 4, Completion: 5}, FinishReason: "stop"}, nil
			})
			p := provider(t, c)
			q, reader := query(t, p.Registration())
			var got strings.Builder
			last, code := p.execute(t.Context(), q, func(chunk *pb.Chunk) error {
				delta, _, err := reader.Read(chunk)
				if err != nil || len(delta) > 16<<10 {
					t.Fatalf("delta %d: %v", len(delta), err)
				}
				got.WriteString(delta)
				if stage == "during" {
					allowed = false
				}
				return nil
			})
			if stage != "approved" {
				if code != "denied" || last != nil {
					t.Fatal("unauthorized receipt")
				}
				return
			}
			if code != "" || got.String() != content || last.Receipt.Simulation {
				t.Fatal("invalid response")
			}
			if _, final, err := reader.Read(last); err != nil || final.Content != content {
				t.Fatal("incomplete final answer")
			}
		})
	}
}

func TestSimulationFaults(t *testing.T) {
	for _, name := range []string{"", "stall", "wrong-model", "bad-signature", "replay", "inflated", "disconnect", "rate-limit"} {
		t.Run(name, func(t *testing.T) {
			c := exampleConfig()
			c.Fault = name
			p := provider(t, c)
			q, reader := query(t, p.Registration())
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if name == "stall" {
				cancel()
			}
			var chunks []*pb.Chunk
			last, code := p.execute(ctx, q, func(chunk *pb.Chunk) error { chunks = append(chunks, chunk); return nil })
			switch name {
			case "stall", "disconnect", "rate-limit":
				want := name
				if name == "stall" {
					want = "deadline"
				}
				if code != want || last != nil || len(chunks) != 0 {
					t.Fatal("wrong failure", code)
				}
				return
			}
			if code != "" || last == nil || !last.GetReceipt().GetSimulation() {
				t.Fatal("simulation flag missing", code)
			}
			for _, chunk := range chunks {
				if _, _, err := reader.Read(chunk); err != nil {
					if name == "replay" {
						return
					}
					t.Fatal(err)
				}
			}
			_, a, err := reader.Read(last)
			if name == "" {
				if err != nil || !strings.Contains(a.Content, "Simulated") || a.Usage.Prompt != 48 || len(chunks) != 3 {
					t.Fatal("unexpected simulated answer")
				}
			} else if err == nil {
				t.Fatal("injected fault accepted")
			}
		})
	}
}
