package transport

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"time"

	"connectrpc.com/connect"

	pb "weightlink/gen/weightlink/v2"
	"weightlink/protocol"
)

// All registration and capacity changes are serialized by network.mu.
// Outbound frames have exactly one writer, the Serve goroutine.
type session struct {
	reg      *pb.Registration
	versions map[string]*pb.Registration
	active   uint32
	outbound chan command
	done     chan struct{}
}

// Queue only IDs. A canceled job can release its query immediately, even
// while the provider is slow to drain a burst of dispatches and cancels.
type command struct {
	id     string
	cancel bool
}

func nonce() string {
	var b [16]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// An update extends the lease of the same workload and terms. Changing a
// public key, model, price or capacity requires a new session.
func sameSession(a, b *pb.Registration) bool {
	return a.Provider == b.Provider && a.EncryptionKey == b.EncryptionKey &&
		a.Name == b.Name && a.Model == b.Model && a.WeightsSha256 == b.WeightsSha256 &&
		a.InputPrice == b.InputPrice && a.OutputPrice == b.OutputPrice &&
		a.Simulation == b.Simulation && a.ContextTokens == b.ContextTokens && a.Concurrency == b.Concurrency
}

func (n *network) retireLocked(s *session) {
	if s.reg != nil && n.providers[s.reg.Provider] == s {
		delete(n.providers, s.reg.Provider)
		close(s.done)
	}
}

func (n *network) join(s *session, j *pb.Join, challenge string) error {
	if protocol.VerifyJoin(j, challenge, time.Now()) != nil {
		return failure(connect.CodeUnauthenticated, "invalid provider proof")
	}
	r := j.Registration
	if !n.allow(r) {
		return failure(connect.CodePermissionDenied, "registration denied")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now().Unix()
	if r.Expires <= now {
		return failure(connect.CodeUnauthenticated, "registration expired")
	}
	if s.reg == nil {
		if old := n.providers[r.Provider]; old != nil {
			if old.reg.Expires > now {
				return failure(connect.CodeAlreadyExists, "provider already connected")
			}
			n.retireLocked(old)
		}
		if len(n.providers) >= maxProviders {
			return failure(connect.CodeResourceExhausted, "provider directory full")
		}
	} else if s.reg.Expires <= now || n.providers[r.Provider] != s || r.Sequence <= s.reg.Sequence || !sameSession(r, s.reg) {
		return failure(connect.CodeFailedPrecondition, "invalid registration renewal")
	}
	// A client can race a renewal after listing. Keep a bounded history of
	// still-valid signatures under the same connection and immutable terms.
	for sig, prev := range s.versions {
		if prev.Expires <= now {
			delete(s.versions, sig)
		}
	}
	if len(s.versions) >= maxHistory {
		return failure(connect.CodeResourceExhausted, "registration refresh too frequent")
	}
	s.reg = r
	s.versions[r.Signature] = r
	n.providers[r.Provider] = s
	return nil
}

type incoming struct {
	frame *pb.Frame
	err   error
}

func (n *network) Serve(ctx context.Context, stream *connect.BidiStream[pb.Frame, pb.Frame]) error {
	conn := ctx.Value(streamKey{}).(streamIO)
	send := func(f *pb.Frame) error {
		_ = conn.control.SetWriteDeadline(time.Now().Add(writeTimeout))
		err := stream.Send(f)
		_ = conn.control.SetWriteDeadline(time.Time{})
		return err
	}
	challenge := nonce()
	if err := send(&pb.Frame{Body: &pb.Frame_Challenge{Challenge: &pb.Challenge{Nonce: challenge}}}); err != nil {
		return err
	}
	s := &session{
		versions: make(map[string]*pb.Registration),
		outbound: make(chan command, 2*protocol.MaxConcurrency),
		done:     make(chan struct{}),
	}
	ctx, stop := context.WithCancel(ctx)
	in := make(chan incoming)
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		for {
			frame, err := stream.Receive()
			select {
			case in <- incoming{frame, err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	defer func() {
		n.mu.Lock()
		n.retireLocked(s)
		n.mu.Unlock()
		stop()
		_ = conn.body.Close()
		<-drained
		_ = conn.control.SetWriteDeadline(time.Now().Add(writeTimeout))
	}()
	expiry := time.NewTimer(n.handshake)
	defer expiry.Stop()
	heartbeat := time.NewTicker(n.heartbeat)
	defer heartbeat.Stop()
	var ping string
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.done:
			return failure(connect.CodeUnavailable, "provider session closed")
		case <-expiry.C:
			return failure(connect.CodeDeadlineExceeded, "registration timed out")
		case <-heartbeat.C:
			if s.reg == nil {
				continue
			}
			if ping != "" {
				return failure(connect.CodeDeadlineExceeded, "provider heartbeat timed out")
			}
			ping = nonce()
			if err := send(&pb.Frame{Body: &pb.Frame_Ping{Ping: &pb.Heartbeat{Nonce: ping}}}); err != nil {
				return err
			}
		case cmd := <-s.outbound:
			var f *pb.Frame
			if cmd.cancel {
				f = &pb.Frame{Body: &pb.Frame_Cancel{Cancel: &pb.Cancel{Id: cmd.id}}}
			} else {
				query := n.dispatch(s, cmd.id)
				if query == nil {
					continue
				}
				f = &pb.Frame{Body: &pb.Frame_Query{Query: query}}
			}
			if err := send(f); err != nil {
				return err
			}
		case packet := <-in:
			if errors.Is(packet.err, io.EOF) {
				return nil
			}
			if packet.err != nil {
				return packet.err
			}
			f := packet.frame
			if f == nil || len(f.ProtoReflect().GetUnknown()) != 0 {
				return failure(connect.CodeInvalidArgument, "invalid frame")
			}
			if s.reg == nil && f.GetJoin() == nil {
				return failure(connect.CodeUnauthenticated, "join required")
			}
			switch {
			case f.GetJoin() != nil:
				if err := n.join(s, f.GetJoin(), challenge); err != nil {
					return err
				}
				expiry.Reset(time.Until(time.Unix(s.reg.Expires, 0)))
				if err := send(&pb.Frame{Body: &pb.Frame_Ready{Ready: &pb.Ready{Sequence: s.reg.Sequence}}}); err != nil {
					return err
				}
			case f.GetPong() != nil:
				if ping == "" || f.GetPong().Nonce != ping {
					return failure(connect.CodeInvalidArgument, "invalid heartbeat")
				}
				ping = ""
			case f.GetChunk() != nil:
				n.deliver(s, f.GetChunk(), nil)
			case f.GetFailure() != nil:
				n.deliver(s, nil, f.GetFailure())
			default:
				return failure(connect.CodeInvalidArgument, "unexpected provider frame")
			}
		}
	}
}
