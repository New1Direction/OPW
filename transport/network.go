// Package transport implements an in-memory Weightlink v2 rendezvous over
// ConnectRPC. One HTTP/2 stream carries a provider's whole worker pool.
package transport

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sort"
	"sync"
	"time"

	"connectrpc.com/connect"

	pb "weightlink/gen/weightlink/v2"
	"weightlink/gen/weightlink/v2/pbconnect"
)

const (
	maxProviders = 128
	maxJobs      = 128
	maxPacket    = 1 << 20
	maxHistory   = 16
	maxSeen      = 32768
	listDecoders = 16
	listWaiters  = 64
	writeTimeout = 12 * time.Second
)

type network struct {
	mu                               sync.Mutex
	providers                        map[string]*session
	jobs                             map[string]*job
	seen                             map[string]int64
	sweep                            int64
	allow                            func(*pb.Registration) bool
	handshake, heartbeat, generation time.Duration
}

// New returns the generated NetworkService handler at its original RPC paths.
// Configure HTTP/2 on the enclosing server. allow is an optional read-only,
// concurrency-safe policy check. No network I/O or policy checks hold mu.
func New(allow func(*pb.Registration) bool) http.Handler {
	return newNetwork(allow).handler()
}

func newNetwork(allow func(*pb.Registration) bool) *network {
	if allow == nil {
		allow = func(*pb.Registration) bool { return true }
	}
	return &network{
		providers: make(map[string]*session), jobs: make(map[string]*job),
		seen: make(map[string]int64), allow: allow,
		handshake: 10 * time.Second, heartbeat: 10 * time.Second, generation: 4 * time.Minute,
	}
}

func failure(code connect.Code, msg string) error {
	return connect.NewError(code, errors.New(msg))
}

// The HTTP layer bounds concurrent decoders before protobuf unmarshalling.
// Keep list, provider and inference capacity independent. A request-body close
// lets Serve interrupt a blocked Receive before returning to Connect.
type streamIO struct {
	control *http.ResponseController
	body    io.Closer
}
type streamKey struct{}

func (n *network) handler() http.Handler {
	_, svc := pbconnect.NewNetworkServiceHandler(n, connect.WithReadMaxBytes(maxPacket), connect.WithSendMaxBytes(maxPacket))
	reject := connect.NewErrorWriter()
	slots := map[string]chan struct{}{
		pbconnect.NetworkServiceServeProcedure:    make(chan struct{}, maxProviders+16),
		pbconnect.NetworkServiceGenerateProcedure: make(chan struct{}, maxJobs+16),
		pbconnect.NetworkServiceListProcedure:     make(chan struct{}, listDecoders),
	}
	// A burst of clients can all list immediately before starting inference.
	// Wait briefly without adding any simultaneous protobuf decoders.
	waiting := make(chan struct{}, listWaiters)
	admit := func(r *http.Request, bucket chan struct{}) bool {
		select {
		case bucket <- struct{}{}:
			return true
		default:
		}
		if r.URL.Path != pbconnect.NetworkServiceListProcedure {
			return false
		}
		select {
		case waiting <- struct{}{}:
			defer func() { <-waiting }()
		default:
			return false
		}
		select {
		case bucket <- struct{}{}:
			return true
		case <-r.Context().Done():
		case <-time.After(time.Second):
		}
		return false
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn := streamIO{http.NewResponseController(w), r.Body}
		// List and early rejection must release stalled sockets promptly.
		deadline := time.Now().Add(writeTimeout)
		_ = conn.control.SetReadDeadline(deadline)
		_ = conn.control.SetWriteDeadline(deadline)
		bucket := slots[r.URL.Path]
		if bucket == nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if !admit(r, bucket) {
			_ = reject.Write(w, r, failure(connect.CodeResourceExhausted, "relay at capacity"))
			return
		}
		defer func() { <-bucket }()
		if r.URL.Path == pbconnect.NetworkServiceServeProcedure {
			// Provider reads are governed by the join deadline and ping/pong.
			_ = conn.control.SetReadDeadline(time.Time{})
		} else if r.URL.Path == pbconnect.NetworkServiceGenerateProcedure {
			_ = conn.control.SetWriteDeadline(time.Now().Add(n.generation + writeTimeout))
		}
		svc.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), streamKey{}, conn)))
	})
}

func (n *network) List(ctx context.Context, _ *connect.Request[pb.ListRequest]) (*connect.Response[pb.ListResponse], error) {
	n.mu.Lock()
	now := time.Now().Unix()
	candidates := make([]*pb.Registration, 0, len(n.providers))
	for _, s := range n.providers {
		if s.reg.Expires > now {
			candidates = append(candidates, s.reg)
		}
	}
	n.mu.Unlock()

	listings := make([]*pb.Listing, 0, len(candidates))
	for _, r := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !n.allow(r) {
			continue
		}
		// A disconnect or lease rollover may have occurred during a
		// policy lookup. Never return a retired session or its capacity.
		n.mu.Lock()
		if s := n.providers[r.Provider]; s != nil && s.reg == r && r.Expires > time.Now().Unix() {
			listings = append(listings, &pb.Listing{Registration: r, Available: r.Concurrency - s.active})
		}
		n.mu.Unlock()
	}
	sort.Slice(listings, func(i, j int) bool { return listings[i].Registration.Provider < listings[j].Registration.Provider })
	return connect.NewResponse(&pb.ListResponse{Listings: listings}), nil
}
