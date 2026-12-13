package transport

import (
	"context"
	"encoding/base64"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"

	pb "weightlink/gen/weightlink/v2"
	"weightlink/gen/weightlink/v2/pbconnect"
	"weightlink/protocol"
	"weightlink/sdk"
	"weightlink/wire"
)

func TestBoundedDirectoryBurst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var pause atomic.Bool
		var concurrent atomic.Int32
		gate := make(chan struct{})
		n := newNetwork(func(*pb.Registration) bool {
			if pause.Load() {
				concurrent.Add(1)
				defer concurrent.Add(-1)
				<-gate
			}
			return true
		})
		f := setup(t, n)
		f.join(t, f.r)
		pause.Store(true)
		const total = listWaiters + listDecoders
		done := make(chan error, total)
		for range total {
			go func() {
				_, err := f.client.List(f.ctx, connect.NewRequest(&pb.ListRequest{}))
				done <- err
			}()
		}
		synctest.Wait()
		if concurrent.Load() != listDecoders || len(done) != 0 {
			close(gate)
			t.Fatalf("active %d, rejected %d", concurrent.Load(), len(done))
		}
		_, err := f.client.List(f.ctx, connect.NewRequest(&pb.ListRequest{}))
		close(gate)
		if connect.CodeOf(err) != connect.CodeResourceExhausted {
			t.Fatalf("overflow accepted: %v", err)
		}
		for range total {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
	})
}

// Exercise a full shard across two clients, with ten virtual seconds of
// streaming per call and a heartbeat coinciding with the final response.
type timedSimulation struct{ active atomic.Int32 }

func (s *timedSimulation) Complete(ctx context.Context, _ string, _ wire.Chat, emit func(string) error) (wire.Answer, error) {
	s.active.Add(1)
	defer s.active.Add(-1)
	for range 5 {
		if err := emit("x"); err != nil {
			return wire.Answer{}, err
		}
		select {
		case <-ctx.Done():
			return wire.Answer{}, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return wire.Answer{Content: "xxxxx", FinishReason: "stop", Usage: &wire.Usage{Prompt: 3, Completion: 5}}, nil
}

func TestShardAbortDisconnectAndRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const origin = "http://127.0.0.1"
		const size = 64
		n := newNetwork(nil)
		client := memoryHTTP(t, n)
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		backend := new(timedSimulation)
		provider, err := sdk.New(sdk.Config{Registration: &pb.Registration{Name: "fixture", Model: "demo", Concurrency: size,
			ContextTokens: 4096, Simulation: true, WeightsSha256: base64.RawURLEncoding.EncodeToString(make([]byte, 32))}, Backend: backend})
		if err != nil {
			t.Fatal(err)
		}
		start := func() context.CancelFunc {
			serving, stop := context.WithCancel(ctx)
			go provider.Serve(serving, origin, client)
			synctest.Wait()
			return stop
		}
		stop := start()
		first := &fixture{ctx: ctx, client: pbconnect.NewNetworkServiceClient(client, origin), r: provider.Registration()}
		second := &fixture{ctx: ctx, client: pbconnect.NewNetworkServiceClient(client, origin), r: first.r}
		type call struct {
			stream <-chan result
			reader *protocol.Reader
			abort  context.CancelFunc
		}
		check := func(active int) {
			t.Helper()
			synctest.Wait()
			rows := first.list(t)
			if len(rows) != 1 || int(rows[0].Available) != size-active || int(backend.active.Load()) != active {
				t.Fatalf("wanted %d active, directory %+v, backend %d", active, rows, backend.active.Load())
			}
		}
		burst := func() []call {
			t.Helper()
			batch := make([]call, size)
			for i := range batch {
				f := []*fixture{first, second}[i%2]
				q, r := f.seal(t)
				job, abort := context.WithCancel(ctx)
				batch[i] = call{f.generate(job, q), r, abort}
			}
			check(size)
			for _, v := range batch {
				one := <-v.stream
				if d, _, err := v.reader.Read(one.chunk); err != nil || d != "x" {
					t.Fatalf("missing initial delta: %v, %v", one.err, err)
				}
			}
			return batch
		}
		batch := burst()
		for _, v := range batch[:16] {
			v.abort()
		}
		check(size - 16)
		for _, v := range batch[:16] {
			expectError(t, v.stream, connect.CodeCanceled)
		}
		stop()
		synctest.Wait()
		for _, v := range batch[16:] {
			expectError(t, v.stream, connect.CodeUnavailable)
			v.abort()
		}
		if backend.active.Load() != 0 || len(first.list(t)) != 0 {
			t.Fatal("provider loss left running work or stale listing")
		}
		stop = start()
		defer stop()
		batch = burst()
		time.Sleep(11 * time.Second)
		check(0)
		for _, v := range batch {
			deltas, commits := 1, 0
			for item := range v.stream {
				if item.err != nil {
					t.Fatal(item.err)
				}
				d, a, err := v.reader.Read(item.chunk)
				if err != nil {
					t.Fatal(err)
				}
				if d == "x" {
					deltas++
				}
				if a != nil && a.Content == "xxxxx" && item.chunk.GetReceipt().GetSimulation() {
					commits++
				}
			}
			v.abort()
			if deltas != 5 || commits != 1 {
				t.Fatalf("incomplete response: %d deltas, %d commits", deltas, commits)
			}
		}
	})
}

func TestAbortedDispatchReservesLiveCancellation(t *testing.T) {
	n := newNetwork(nil)
	p, err := sdk.New(sdk.Config{Registration: &pb.Registration{Name: "fixture", Model: "demo", Concurrency: 2, ContextTokens: 4096, WeightsSha256: base64.RawURLEncoding.EncodeToString(make([]byte, 32))}, Backend: sdk.Sim{}})
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{r: p.Registration()}
	s := &session{reg: f.r, versions: map[string]*pb.Registration{f.r.Signature: f.r}, outbound: make(chan command, 4), done: make(chan struct{})}
	n.providers[f.r.Provider] = s
	start := func(ctx context.Context) *job {
		t.Helper()
		q, _ := f.seal(t)
		j, err := n.acquire(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	live := start(t.Context())
	if n.dispatch(s, (<-s.outbound).id) == nil {
		t.Fatal("missing active job")
	}
	ctx, abort := context.WithCancel(t.Context())
	canceled := start(ctx)
	abort()
	if n.dispatch(s, (<-s.outbound).id) != nil {
		t.Fatal("sent canceled work")
	}
	n.release(canceled, false)
	// The provider stops reading. Aborts leave stale dispatch IDs in the
	// queue until the writer resumes. Keep room for the live job's cancel.
	for range 2 {
		n.release(start(t.Context()), false)
	}
	q, _ := f.seal(t)
	if _, err := n.acquire(t.Context(), q); connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Fatalf("missing backpressure: %v", err)
	}
	n.release(live, false)
	if n.providers[s.reg.Provider] != s || s.active != 0 {
		t.Fatal("evicted healthy session")
	}
	for range 2 {
		if n.dispatch(s, (<-s.outbound).id) != nil {
			t.Fatal("stale dispatch")
		}
	}
	if cmd := <-s.outbound; !cmd.cancel || cmd.id != live.query.Id {
		t.Fatal("lost cancel")
	}
}
