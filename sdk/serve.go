package sdk

import (
	"context"
	"errors"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	pb "weightlink/gen/weightlink/v2"
	"weightlink/gen/weightlink/v2/pbconnect"
	"weightlink/protocol"
)

// Serve maintains a single HTTP/2 provider connection until ctx is canceled.
// It reconnects with backoff after a broken link, never retrying a query.
// Use one concurrent call per distinct relay. The supplied HTTP client must
// support HTTP/2 and allow long-lived streams. HTTP is only for loopback.
func (p *Provider) Serve(ctx context.Context, relayURL string, client *http.Client) error {
	u, err := url.Parse(relayURL)
	if err != nil || client == nil || u.Hostname() == "" || u.User != nil ||
		strings.ContainsAny(relayURL, "?#") || strings.HasSuffix(u.Host, ":") ||
		(u.Path != "" && u.Path != "/") || u.RawPath != "" ||
		(u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()))) {
		return errors.New("expected HTTP/2 client and HTTPS relay origin, or HTTP on loopback")
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return errors.New("invalid relay port")
		}
	}
	if u.Scheme == "http" && u.Hostname() == "localhost" {
		u.Host = strings.Replace(u.Host, "localhost", "127.0.0.1", 1)
	}
	c := *client
	c.Jar = nil
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	rpc := pbconnect.NewNetworkServiceClient(&c, u.String(), connect.WithReadMaxBytes(1<<20), connect.WithSendMaxBytes(1<<20))
	backoff := 250 * time.Millisecond
	for ctx.Err() == nil {
		started := time.Now()
		r, err := p.registration(0, time.Now())
		if err != nil {
			return err
		}
		if p.allowed(r) {
			p.serveOnce(ctx, func(ctx context.Context) link { return rpc.Serve(ctx) })
		}
		if time.Since(started) > 30*time.Second {
			backoff = 250 * time.Millisecond
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff + rand.N(backoff/2)):
		}
		backoff = min(backoff*2, 8*time.Second)
	}
	return ctx.Err()
}

type link interface {
	Send(*pb.Frame) error
	Receive() (*pb.Frame, error)
	CloseRequest() error
	CloseResponse() error
}

type task struct {
	id      string
	cancel  context.CancelFunc
	discard chan struct{} // explicit relay cancellation, distinct from deadline
}

type event struct {
	task    *task
	chunk   *pb.Chunk
	failure string
	done    bool
}

// The unbuffered handoff bounds pending ciphertext even with a slow relay.
// Calls to the backend run independently. A single sender owns all writes.
func (p *Provider) runTask(session, ctx context.Context, t *task, q *pb.Query, out chan<- event) {
	chunk, failure := p.execute(ctx, q, func(chunk *pb.Chunk) error {
		select {
		case out <- event{task: t, chunk: chunk}:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	select {
	case out <- event{task: t, chunk: chunk, failure: failure, done: true}:
	case <-t.discard:
		<-p.slots
	case <-session.Done():
		<-p.slots
	}
}

func fail(id, code string) *pb.Frame {
	return &pb.Frame{Body: &pb.Frame_Failure{Failure: &pb.Failure{Id: id, Code: code}}}
}

// serveOnce owns the active task map. It drops stale results after a
// cancellation and cancels every task when the underlying stream goes away.
func (p *Provider) serveOnce(parent context.Context, open func(context.Context) link) {
	ctx, stop := context.WithCancel(parent)
	stream := open(ctx)
	var receiver, sender sync.WaitGroup
	defer stream.CloseResponse()
	defer receiver.Wait() // Receive and CloseResponse must not overlap.
	defer stream.CloseRequest()
	defer sender.Wait() // Send and CloseRequest must not overlap either.
	defer stop()
	write := func(f *pb.Frame) bool {
		timer := time.AfterFunc(12*time.Second, stop)
		err := stream.Send(f)
		timer.Stop()
		return err == nil && ctx.Err() == nil
	}
	// Flush the request headers so the relay can send its challenge first.
	if !write(nil) {
		return
	}
	// Drain incoming queries and cancellations even while HTTP/2 flow
	// control blocks an outgoing chunk. If both endpoints stop receiving
	// during a write, a full send window on each side stalls the whole pool.
	out := make(chan *pb.Frame, 1)
	sent := make(chan struct{})
	sender.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case f := <-out:
				if !write(f) {
					stop()
					return
				}
				select {
				case sent <- struct{}{}:
				case <-ctx.Done():
					return
				}
			}
		}
	})
	writing := false
	var controls []*pb.Frame
	send := func(f *pb.Frame) bool {
		if !writing {
			writing = true
			out <- f
			return true
		}
		// While writing, task events are disabled. This queue holds
		// only small pongs, registrations and capacity errors.
		if len(controls) >= protocol.MaxConcurrency+8 {
			return false
		}
		controls = append(controls, f)
		return true
	}
	in := make(chan *pb.Frame)
	receiver.Go(func() {
		defer close(in)
		for {
			f, err := stream.Receive()
			if err != nil || f == nil {
				return
			}
			select {
			case in <- f:
			case <-ctx.Done():
				return
			}
		}
	})
	events := make(chan event)
	active := make(map[string]*task)
	var nonce string
	var ready, pending uint64
	deadline := time.NewTimer(12 * time.Second)
	defer deadline.Stop()
	renew := time.NewTicker(refresh)
	defer renew.Stop()
	join := func() bool {
		r, err := p.registration(ready, time.Now())
		if err != nil || !p.allowed(r) {
			return false
		}
		proof := protocol.SignJoin(r, nonce, p.key)
		if proof == "" {
			return false
		}
		pending = r.Sequence
		deadline.Reset(12 * time.Second)
		return send(&pb.Frame{Body: &pb.Frame_Join{Join: &pb.Join{Registration: r, Proof: proof}}})
	}
	for {
		next := events
		if writing {
			next = nil
		}
		select {
		case <-sent:
			writing = false
			if len(controls) > 0 {
				send(controls[0])
				controls[0] = nil
				controls = controls[1:]
			}
		case <-ctx.Done():
			return
		case <-deadline.C:
			return
		case <-renew.C:
			if ready == 0 || pending != 0 || !join() {
				return
			}
		case f, ok := <-in:
			if !ok || len(f.ProtoReflect().GetUnknown()) != 0 {
				return
			}
			if nonce == "" {
				nonce = f.GetChallenge().GetNonce()
				if nonce == "" || !join() {
					return
				}
				continue
			}
			if ack := f.GetReady(); ack != nil {
				if pending == 0 || pending != ack.Sequence {
					return
				}
				if ready == 0 && p.onLink != nil {
					p.onLink(true)
					defer p.onLink(false)
				}
				ready, pending = pending, 0
				deadline.Reset(35 * time.Second)
				continue
			}
			if ready == 0 {
				return
			}
			if pending == 0 {
				deadline.Reset(35 * time.Second)
			}
			switch {
			case f.GetPing() != nil:
				ping := f.GetPing()
				if len(ping.Nonce) > 128 || len(ping.ProtoReflect().GetUnknown()) != 0 ||
					!send(&pb.Frame{Body: &pb.Frame_Pong{Pong: ping}}) {
					return
				}
			case f.GetCancel() != nil:
				if t := active[f.GetCancel().Id]; t != nil {
					delete(active, t.id)
					close(t.discard)
					t.cancel()
				}
			case f.GetQuery() != nil:
				q := f.GetQuery()
				if protocol.ValidateQuery(q) != nil || active[q.Id] != nil {
					return
				}
				select {
				case p.slots <- struct{}{}:
					jobCtx, cancel := context.WithTimeout(ctx, 210*time.Second)
					t := &task{id: q.Id, cancel: cancel, discard: make(chan struct{})}
					active[q.Id] = t
					p.running.Go(func() { p.runTask(ctx, jobCtx, t, q, events) })
				default:
					if !send(fail(q.Id, "rate-limit")) {
						return
					}
				}
			default:
				return
			}
		case e := <-next:
			if e.done {
				<-p.slots
			}
			t := e.task
			if active[t.id] != t {
				continue
			}
			if e.done {
				delete(active, t.id)
				t.cancel()
			}
			if e.failure == "disconnect" {
				return
			}
			if e.failure != "" {
				if !send(fail(t.id, e.failure)) {
					return
				}
			} else if !send(&pb.Frame{Body: &pb.Frame_Chunk{Chunk: e.chunk}}) {
				return
			}
		}
	}
}
