// Package sdk serves an explicitly selected inference backend on one or more
// Weightlink relays. No prompts, keys, or application errors are logged here.
package sdk

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	pb "weightlink/gen/weightlink/v2"
	"weightlink/protocol"
	"weightlink/wire"
)

// Backend must honor cancellation, call emit serially, propagate its errors,
// and return actual usage and the complete answer including all emitted text.
// It may be called concurrently up to Registration.Concurrency times.
type Backend interface {
	Complete(ctx context.Context, model string, chat wire.Chat, emit func(string) error) (wire.Answer, error)
}

// Ledger atomically reserves a prepaid capability, refunds failures and
// durably commits a signed completion before it leaves the provider.
type Ledger interface {
	Reserve(string, *pb.Registration, *pb.Query, time.Time) error
	Settle(*pb.Receipt) error
	Refund(string) error
}

type Config struct {
	Ledger  Ledger
	OnLink  func(bool)
	OnStart func()
	OnEnd   func(*pb.Receipt)
	Guard   func() bool
	// Set the name, model, weights digest, context, capacity and prices.
	// The SDK sets the keys, sequence, expiry and signature.
	Registration *pb.Registration
	Key          ed25519.PrivateKey // nil creates a transient signing identity
	Backend      Backend
	Fault        string // test injection, accepted only with Sim
	// Optional, concurrency-safe local authorization, checked again during
	// each response. A rejected request is never sent to another backend.
	Allow func(*pb.Registration) bool
}

const (
	lease     = 120 * time.Second
	refresh   = 45 * time.Second
	maxReplay = 65536
)

// Provider owns one session key, replay cache and capacity pool across relays.
type Provider struct {
	ledger  Ledger
	onLink  func(bool)
	onStart func()
	onEnd   func(*pb.Receipt)
	guard   func() bool
	running sync.WaitGroup
	key     ed25519.PrivateKey
	session *ecdh.PrivateKey
	backend Backend
	fault   string
	allow   func(*pb.Registration) bool
	slots   chan struct{}

	mu       sync.Mutex
	latest   *pb.Registration
	versions map[string]*pb.Registration
	seen     map[string]int64
	swept    int64
}

func New(c Config) (*Provider, error) {
	if c.Registration == nil || c.Backend == nil {
		return nil, errors.New("registration and backend are required")
	}
	r := proto.CloneOf(c.Registration)
	key := slices.Clone(c.Key)
	if c.Key == nil {
		var err error
		_, key, err = ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
	}
	switch sim := c.Backend.(type) {
	case *Sim:
		if sim == nil {
			return nil, errors.New("missing simulator")
		}
		c.Backend = *sim
		r.Simulation = true
	case Sim:
		r.Simulation = true
	default:
		if c.Fault != "" {
			return nil, errors.New("fault injection requires sdk.Sim")
		}
	}
	switch c.Fault {
	case "", "stall", "wrong-model", "bad-signature", "replay", "inflated", "disconnect", "rate-limit":
	default:
		return nil, errors.New("unknown simulation fault")
	}
	if c.Ledger != nil && (r.Simulation || r.InputPrice == 0 && r.OutputPrice == 0) {
		return nil, errors.New("credits require an explicitly priced real provider")
	}
	if !r.Simulation && (r.InputPrice != 0 || r.OutputPrice != 0) && c.Ledger == nil {
		return nil, errors.New("paid providers require a durable credit store")
	}
	sk, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	r.EncryptionKey = base64.RawURLEncoding.EncodeToString(sk.PublicKey().Bytes())
	r.Sequence = uint64(now.UnixMilli())
	r.Expires = now.Add(lease).Unix()
	if err := protocol.SignRegistration(r, key); err != nil {
		return nil, err
	}
	return &Provider{ledger: c.Ledger, onLink: c.OnLink, onStart: c.OnStart, onEnd: c.OnEnd, guard: c.Guard, key: key, session: sk, backend: c.Backend, fault: c.Fault, allow: c.Allow,
		slots: make(chan struct{}, r.Concurrency), latest: r,
		versions: map[string]*pb.Registration{r.Signature: r}, seen: make(map[string]int64)}, nil
}

// Registration returns a copy of the latest signed descriptor. Relay
// connections from this provider share the same session and identity.
func (p *Provider) Registration() *pb.Registration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return proto.CloneOf(p.latest)
}

// Connections can refresh at different times. Reuse a newer registration
// from another stream and keep older signatures routable until expiry.
func (p *Provider) registration(after uint64, now time.Time) (*pb.Registration, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for sig, r := range p.versions {
		if r.Expires <= now.Unix() {
			delete(p.versions, sig)
		}
	}
	if p.latest.Sequence > after && p.latest.Expires > now.Add(lease-refresh).Unix() {
		return p.latest, nil
	}
	r := proto.CloneOf(p.latest)
	r.Sequence++
	r.Expires = now.Add(lease).Unix()
	if err := protocol.SignRegistration(r, p.key); err != nil {
		return nil, err
	}
	p.latest = r
	p.versions[r.Signature] = r
	return r, nil
}

func (p *Provider) allowed(r *pb.Registration) bool {
	return p.allow == nil || p.allow(proto.CloneOf(r))
}

// Reserve an ID only after authenticating the query. Never evict a live
// reservation to accommodate new arrivals, even across reconnects.
func (p *Provider) claim(id string, expires int64) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now().Unix()
	if expires <= now {
		return "invalid"
	}
	if p.swept != now {
		for k, until := range p.seen {
			if until <= now {
				delete(p.seen, k)
			}
		}
		p.swept = now
	}
	if _, ok := p.seen[id]; ok {
		return "replay"
	}
	if len(p.seen) >= maxReplay {
		return "rate-limit"
	}
	p.seen[id] = expires
	return ""
}

// execute only returns fixed protocol failure codes to the relay. A failed
// stream has no final receipt, so clients must discard any provisional data.
func (p *Provider) execute(ctx context.Context, q *pb.Query, send func(*pb.Chunk) error) (*pb.Chunk, string) {
	p.mu.Lock()
	r := p.versions[q.RegistrationSignature]
	p.mu.Unlock()
	if r == nil || r.Expires <= time.Now().Unix() {
		return nil, "invalid"
	}
	if !p.allowed(r) {
		return nil, "denied"
	}
	chat, writer, err := protocol.Open(r, q, p.session, p.key)
	if err != nil {
		return nil, "invalid"
	}
	if code := p.claim(q.Id, r.Expires); code != "" {
		return nil, code
	}
	switch p.fault {
	case "disconnect", "rate-limit":
		return nil, p.fault
	}
	if ctx.Err() != nil {
		return nil, "deadline"
	}
	if p.guard != nil && !p.guard() {
		return nil, "denied"
	}
	if p.ledger != nil {
		if p.ledger.Reserve(chat.Spend, r, q, time.Now()) != nil {
			return nil, "denied"
		}
		committed := false
		defer func() {
			if !committed {
				_ = p.ledger.Refund(q.Id)
			}
		}()
		return p.complete(ctx, q, r, writer, chat, send, &committed)
	}
	if chat.Spend != "" {
		return nil, "denied"
	}
	return p.complete(ctx, q, r, writer, chat, send, nil)
}

// Wait drains backend jobs after every Serve loop has returned.
func (p *Provider) Wait() { p.running.Wait() }

func (p *Provider) complete(ctx context.Context, q *pb.Query, r *pb.Registration, writer *protocol.Writer, chat wire.Chat, send func(*pb.Chunk) error, committed *bool) (*pb.Chunk, string) {
	chat.Spend = ""
	if p.onStart != nil {
		p.onStart()
	}
	var finished *pb.Receipt
	if p.onEnd != nil {
		defer func() { p.onEnd(finished) }()
	}
	failure := ""
	var paidText strings.Builder
	emit := func(s string) error {
		if failure != "" || !utf8.ValidString(s) || len(s) > wire.MaxAnswerBytes {
			if failure == "" {
				failure = "backend"
			}
			return errors.New("invalid delta")
		}
		// Split large prebuffered deltas only at UTF-8 boundaries.
		for len(s) > 0 {
			if ctx.Err() != nil {
				failure = "deadline"
				return ctx.Err()
			}
			if !p.allowed(r) {
				failure = "denied"
				return errors.New("approval withdrawn")
			}
			// Paid answers are final-only. Sending even one provisional
			// delta would allow a caller to read it and cancel for a refund.
			// Keep the same stream-to-answer consistency check locally.
			if p.ledger != nil {
				if len(s) > wire.MaxAnswerBytes-paidText.Len() {
					failure = "backend"
					return errors.New("answer exceeds size limit")
				}
				paidText.WriteString(s)
				return nil
			}
			n := min(len(s), 16<<10)
			for n < len(s) && !utf8.RuneStart(s[n]) {
				n--
			}
			chunk, err := writer.Push(s[:n])
			if err != nil {
				failure = "backend"
				return err
			}
			if err = send(chunk); err != nil {
				failure = "deadline"
				return err
			}
			if p.fault == "stall" && chunk.Index == 0 {
				<-ctx.Done()
				failure = "deadline"
				return ctx.Err()
			}
			if p.fault == "replay" && chunk.Index == 0 {
				if err = send(chunk); err != nil {
					failure = "deadline"
					return err
				}
			}
			s = s[n:]
		}
		return nil
	}
	answer, err := p.backend.Complete(ctx, r.Model, chat, emit)
	if ctx.Err() != nil {
		return nil, "deadline"
	}
	if failure != "" {
		return nil, failure
	}
	if err != nil || answer.Error != "" || answer.Usage == nil || answer.ValidateFor(chat) != nil {
		return nil, "backend"
	}
	if paidText.Len() > 0 && paidText.String() != answer.Content {
		return nil, "backend"
	}
	last, err := writer.Finish(answer)
	if err != nil || last.Receipt == nil {
		return nil, "backend"
	}
	if !p.allowed(r) {
		return nil, "denied"
	}
	if ctx.Err() != nil {
		return nil, "deadline"
	}
	if p.guard != nil && !p.guard() {
		return nil, "denied"
	}
	if p.ledger != nil {
		if p.ledger.Settle(last.Receipt) != nil {
			return nil, "backend"
		}
		*committed = true
	}
	finished = last.Receipt
	p.corrupt(last.Receipt)
	return last, ""
}
