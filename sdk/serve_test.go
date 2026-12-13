package sdk

import (
	"context"
	"encoding/base64"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	pb "weightlink/gen/weightlink/v2"
	"weightlink/protocol"
	"weightlink/wire"
)

// Exercise the stream state machine and timers without opening any sockets.
type memoryLink struct {
	ctx     context.Context
	in, out chan *pb.Frame
}

func (l *memoryLink) Send(f *pb.Frame) error {
	select {
	case l.out <- f:
		return nil
	case <-l.ctx.Done():
		return l.ctx.Err()
	}
}
func (l *memoryLink) Receive() (*pb.Frame, error) {
	select {
	case f := <-l.in:
		return f, nil
	case <-l.ctx.Done():
		return nil, l.ctx.Err()
	}
}
func (*memoryLink) CloseRequest() error  { return nil }
func (*memoryLink) CloseResponse() error { return nil }
func (l *memoryLink) read(t *testing.T) *pb.Frame {
	t.Helper()
	select {
	case f := <-l.out:
		return f
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for provider")
		return nil
	}
}

func openStream(t *testing.T, p *Provider) (*memoryLink, *pb.Registration) {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	l := &memoryLink{in: make(chan *pb.Frame, 4), out: make(chan *pb.Frame, 4)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.serveOnce(ctx, func(ctx context.Context) link { l.ctx = ctx; return l })
	}()
	t.Cleanup(func() { stop(); <-done })
	if l.read(t) != nil {
		t.Fatal("expected headers only")
	}
	nonce := base64.RawURLEncoding.EncodeToString(make([]byte, 16))
	l.in <- &pb.Frame{Body: &pb.Frame_Challenge{Challenge: &pb.Challenge{Nonce: nonce}}}
	return l, l.ready(t, nonce)
}

func (l *memoryLink) ready(t *testing.T, nonce string) *pb.Registration {
	t.Helper()
	join := l.read(t).GetJoin()
	if err := protocol.VerifyJoin(join, nonce, time.Now()); err != nil {
		t.Fatal(err)
	}
	l.in <- &pb.Frame{Body: &pb.Frame_Ready{Ready: &pb.Ready{Sequence: join.Registration.Sequence}}}
	return join.Registration
}

func TestRenewalAndHeartbeat(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := provider(t, exampleConfig())
		l, first := openStream(t, p)
		time.Sleep(20 * time.Second)
		l.in <- &pb.Frame{Body: &pb.Frame_Ping{Ping: &pb.Heartbeat{Nonce: "ping"}}}
		if l.read(t).GetPong().GetNonce() != "ping" {
			t.Fatal("missed heartbeat")
		}
		time.Sleep(refresh - 20*time.Second)
		second := l.ready(t, base64.RawURLEncoding.EncodeToString(make([]byte, 16)))
		if second.Sequence <= first.Sequence || second.Expires <= first.Expires || first.EncryptionKey != second.EncryptionKey {
			t.Fatal("non-monotonic registration or changed session")
		}
		// A client that looked up the provider before renewal can still use
		// that exact signed registration until its original expiry.
		for _, r := range []*pb.Registration{first, second} {
			q, reader := query(t, r)
			l.in <- &pb.Frame{Body: &pb.Frame_Query{Query: q}}
			for {
				chunk := l.read(t).GetChunk()
				_, a, err := reader.Read(chunk)
				if err != nil {
					t.Fatal(err)
				}
				if a != nil {
					break
				}
			}
		}
	})
}

func TestSharedCapacityAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := exampleConfig()
		started := make(chan struct{}, 1)
		canceled := make(chan struct{}, 1)
		c.Backend = backendFunc(func(ctx context.Context, _ string, _ wire.Chat, _ func(string) error) (wire.Answer, error) {
			started <- struct{}{}
			<-ctx.Done()
			canceled <- struct{}{}
			return wire.Answer{}, ctx.Err()
		})
		p := provider(t, c)
		a, r := openStream(t, p)
		b, s := openStream(t, p)
		q, _ := query(t, r)
		a.in <- &pb.Frame{Body: &pb.Frame_Query{Query: q}}
		<-started
		other, _ := query(t, s)
		b.in <- &pb.Frame{Body: &pb.Frame_Query{Query: other}}
		if f := b.read(t).GetFailure(); f.GetId() != other.Id || f.Code != "rate-limit" {
			t.Fatal("second relay exceeded shared capacity")
		}
		a.in <- &pb.Frame{Body: &pb.Frame_Cancel{Cancel: &pb.Cancel{Id: q.Id}}}
		<-canceled
		synctest.Wait()
		if len(p.slots) != 0 || len(a.out) != 0 {
			t.Fatal("cancellation leaked a slot or sent stale data")
		}
		b.in <- &pb.Frame{Body: &pb.Frame_Query{Query: q}}
		if f := b.read(t).GetFailure(); f.GetId() != q.Id || f.Code != "replay" {
			t.Fatal("replay across relays allowed")
		}
	})
}

func TestNoRawBackendError(t *testing.T) {
	c := exampleConfig()
	c.Backend = backendFunc(func(context.Context, string, wire.Chat, func(string) error) (wire.Answer, error) {
		return wire.Answer{}, errors.New("private model diagnostics")
	})
	p := provider(t, c)
	l, r := openStream(t, p)
	q, _ := query(t, r)
	l.in <- &pb.Frame{Body: &pb.Frame_Query{Query: q}}
	if f := l.read(t).GetFailure(); f.GetId() != q.Id || f.Code != "backend" {
		t.Fatal("unexpected backend error")
	}
}

// A blocked relay write must not prevent cancellation of a running backend.
// Fill the memory link, then leave the first encrypted delta in Send.
func TestCancelDuringBlockedWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := exampleConfig()
		started := make(chan struct{})
		exited := make(chan struct{})
		c.Backend = backendFunc(func(ctx context.Context, _ string, _ wire.Chat, emit func(string) error) (wire.Answer, error) {
			defer close(exited)
			if err := emit("first"); err != nil {
				return wire.Answer{}, err
			}
			close(started)
			<-ctx.Done()
			return wire.Answer{}, ctx.Err()
		})
		p := provider(t, c)
		l, r := openStream(t, p)
		for range cap(l.out) {
			l.out <- nil
		}
		q, _ := query(t, r)
		l.in <- &pb.Frame{Body: &pb.Frame_Query{Query: q}}
		<-started
		synctest.Wait()
		l.in <- &pb.Frame{Body: &pb.Frame_Cancel{Cancel: &pb.Cancel{Id: q.Id}}}
		synctest.Wait()
		select {
		case <-exited:
		default:
			t.Fatal("blocked Send prevented cancellation")
		}
		if len(p.slots) != 0 || l.ctx.Err() != nil {
			t.Fatal("provider retained canceled work or lost the whole session")
		}
		l.in <- &pb.Frame{Body: &pb.Frame_Ping{Ping: &pb.Heartbeat{Nonce: "alive"}}}
		for range cap(l.out) {
			l.read(t)
		}
		if l.read(t).GetChunk().GetId() != q.Id || l.read(t).GetPong().GetNonce() != "alive" {
			t.Fatal("lost in-flight write or pending heartbeat")
		}
	})
}
