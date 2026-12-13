package transport

import (
	"context"
	"time"

	"connectrpc.com/connect"

	pb "weightlink/gen/weightlink/v2"
	"weightlink/protocol"
)

type job struct {
	owner      *session
	query      *pb.Query
	callerDone <-chan struct{}
	dispatched bool // the sole stream writer sets this under network.mu
	transcript *protocol.Transcript
	replies    chan result
	terminal   bool // accessed only by the owner stream's single dispatcher
}
type result struct {
	chunk *pb.Chunk
	err   error
}

// The stream writer is the sole producer. Reserve the last slot for an
// error so that a stalled client cannot hold up unrelated provider jobs.
func (j *job) emit(c *pb.Chunk, err error) {
	if j.terminal {
		return
	}
	if len(j.replies) >= cap(j.replies)-1 {
		c = nil
		err = failure(connect.CodeResourceExhausted, "client is not keeping up")
	}
	j.terminal = err != nil || c.GetFinal()
	j.replies <- result{c, err}
}

func (n *network) acquire(ctx context.Context, q *pb.Query) (*job, error) {
	if protocol.ValidateQuery(q) != nil {
		return nil, failure(connect.CodeInvalidArgument, "invalid encrypted query")
	}
	n.mu.Lock()
	s := n.providers[q.Provider]
	if s == nil {
		n.mu.Unlock()
		return nil, failure(connect.CodeUnavailable, "provider offline")
	}
	r := s.versions[q.RegistrationSignature]
	n.mu.Unlock()
	if r == nil || r.Model != q.Model || r.EncryptionKey != q.EncryptionKey {
		return nil, failure(connect.CodeFailedPrecondition, "registration no longer matches")
	}
	transcript, err := protocol.NewTranscript(q, r.Simulation)
	if err != nil {
		return nil, failure(connect.CodeInvalidArgument, "invalid query")
	}

	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now().Unix()
	if n.providers[q.Provider] != s || s.reg.Expires <= now || r.Expires <= now {
		return nil, failure(connect.CodeUnavailable, "provider session expired")
	}
	if n.sweep != now {
		for id, expiry := range n.seen {
			if expiry <= now {
				delete(n.seen, id)
			}
		}
		n.sweep = now
	}
	if n.jobs[q.Id] != nil || n.seen[q.Id] > now {
		return nil, failure(connect.CodeAlreadyExists, "duplicate query")
	}
	if s.active >= s.reg.Concurrency || len(n.jobs) >= maxJobs || len(n.seen) >= maxSeen {
		return nil, failure(connect.CodeResourceExhausted, "inference capacity exhausted")
	}
	// Reserve one cancel per active job and both a dispatch and a cancel
	// for this one. Otherwise a burst of aborted, queued requests can
	// prevent a live job's cancellation and disconnect the entire pool.
	if len(s.outbound)+int(s.active)+2 > cap(s.outbound) {
		return nil, failure(connect.CodeResourceExhausted, "provider queue full")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	j := &job{owner: s, query: q, callerDone: ctx.Done(), transcript: transcript, replies: make(chan result, 129)}
	// Only producers holding n.mu can add a command.
	s.outbound <- command{id: q.Id}
	n.jobs[q.Id] = j
	n.seen[q.Id] = r.Expires
	s.active++
	return j, nil
}

func (n *network) release(j *job, complete bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	s := j.owner
	delete(n.jobs, j.query.Id)
	s.active--
	if !complete && j.dispatched && n.providers[s.reg.Provider] == s {
		select {
		case s.outbound <- command{id: j.query.Id, cancel: true}:
		default:
			// Disconnect an unresponsive provider instead of building an
			// unbounded cancellation backlog.
			n.retireLocked(s)
		}
	}
}

func (n *network) lookup(s *session, id string) *job {
	n.mu.Lock()
	defer n.mu.Unlock()
	if j := n.jobs[id]; j != nil && j.owner == s {
		return j
	}
	return nil
}

func (n *network) permitted(j *job) bool {
	n.mu.Lock()
	r := j.owner.reg
	n.mu.Unlock()
	if !n.allow(r) {
		return false
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.providers[r.Provider] == j.owner && j.owner.reg.Expires > time.Now().Unix() && n.jobs[j.query.Id] == j
}

func (n *network) dispatch(s *session, id string) *pb.Query {
	j := n.lookup(s, id)
	if j == nil || j.terminal {
		return nil
	}
	if !n.permitted(j) {
		j.emit(nil, failure(connect.CodePermissionDenied, "provider no longer approved"))
		return nil
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.jobs[id] != j || j.dispatched || n.providers[s.reg.Provider] != s {
		return nil
	}
	select {
	case <-j.callerDone:
		return nil
	default:
	}
	if s.versions[j.query.RegistrationSignature].GetExpires() <= time.Now().Unix() {
		j.emit(nil, failure(connect.CodeFailedPrecondition, "registration expired before dispatch"))
		return nil
	}
	j.dispatched = true
	return j.query
}

func (n *network) deliver(s *session, c *pb.Chunk, f *pb.Failure) {
	id := c.GetId()
	if f != nil {
		id = f.Id
	}
	j := n.lookup(s, id)
	// Ignore late packets after a cancel or terminal response.
	if j == nil || !j.dispatched || j.terminal {
		return
	}
	if f != nil {
		code := map[string]connect.Code{
			"rate-limit": connect.CodeResourceExhausted, "replay": connect.CodeAlreadyExists,
			"invalid": connect.CodeInvalidArgument, "denied": connect.CodePermissionDenied,
			"backend": connect.CodeUnavailable, "deadline": connect.CodeDeadlineExceeded,
		}[f.Code]
		if code == 0 {
			code = connect.CodeUnknown
		}
		j.emit(nil, failure(code, "provider could not complete the query"))
		return
	}
	if err := j.transcript.Check(c, time.Now()); err != nil {
		j.emit(nil, failure(connect.CodeDataLoss, "invalid chunk sequence or receipt"))
		return
	}
	j.emit(c, nil)
}

func (n *network) Generate(ctx context.Context, req *connect.Request[pb.Query], stream *connect.ServerStream[pb.Chunk]) error {
	ctx, stop := context.WithTimeout(ctx, n.generation)
	defer stop()
	if err := ctx.Err(); err != nil {
		return err
	}
	j, err := n.acquire(ctx, req.Msg)
	if err != nil {
		return err
	}
	complete := false
	defer func() { n.release(j, complete) }()
	ctrl := ctx.Value(streamKey{}).(streamIO).control
	// Bound the Connect trailer write even after a stalled or failed stream.
	defer func() { _ = ctrl.SetWriteDeadline(time.Now().Add(writeTimeout)) }()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-j.owner.done:
			return failure(connect.CodeUnavailable, "provider disconnected")
		case item := <-j.replies:
			if item.err != nil {
				return item.err
			}
			c := item.chunk
			if c.Final && !n.permitted(j) {
				return failure(connect.CodePermissionDenied, "provider approval unavailable at completion")
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			deadline, _ := ctx.Deadline()
			if limit := time.Now().Add(writeTimeout); limit.Before(deadline) {
				deadline = limit
			}
			_ = ctrl.SetWriteDeadline(deadline)
			if err := stream.Send(c); err != nil {
				return err
			}
			if c.Final {
				complete = true
				return nil
			}
			_ = ctrl.SetWriteDeadline(time.Time{})
		}
	}
}
