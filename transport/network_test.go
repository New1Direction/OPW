package transport

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	pb "weightlink/gen/weightlink/v2"
	"weightlink/gen/weightlink/v2/pbconnect"
	"weightlink/protocol"
	"weightlink/sdk"
	"weightlink/wire"
)

// Real HTTP/2 and ConnectRPC over net.Pipe, with no sockets or model calls.
type memoryListener struct {
	connections chan net.Conn
	stop        chan struct{}
	once        sync.Once
}

func (l *memoryListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.connections:
		return c, nil
	case <-l.stop:
		return nil, net.ErrClosed
	}
}
func (l *memoryListener) Close() error   { l.once.Do(func() { close(l.stop) }); return nil }
func (l *memoryListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }
func (l *memoryListener) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	client, server := net.Pipe()
	select {
	case l.connections <- server:
		return client, nil
	case <-l.stop:
	case <-ctx.Done():
	}
	client.Close()
	server.Close()
	return nil, net.ErrClosed
}

type fixture struct {
	ctx       context.Context
	client    pbconnect.NetworkServiceClient
	stream    *connect.BidiStreamForClient[pb.Frame, pb.Frame]
	r         *pb.Registration
	key       ed25519.PrivateKey
	sk        *ecdh.PrivateKey
	challenge string
}

func memoryHTTP(t *testing.T, n *network) *http.Client {
	t.Helper()
	l := &memoryListener{connections: make(chan net.Conn), stop: make(chan struct{})}
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	server := &http.Server{Handler: n.handler(), Protocols: protocols}
	go server.Serve(l)
	transport := &http.Transport{Protocols: protocols, DialContext: l.dial}
	t.Cleanup(func() { server.Close(); transport.CloseIdleConnections() })
	return &http.Client{Transport: transport}
}

func setup(t *testing.T, n *network) *fixture {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	client := pbconnect.NewNetworkServiceClient(memoryHTTP(t, n), "http://relay.invalid")
	t.Cleanup(cancel)
	_, k, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	sk, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	r := &pb.Registration{Name: "fixture", Model: "demo", Concurrency: 2, ContextTokens: 4096, Simulation: true,
		WeightsSha256: base64.RawURLEncoding.EncodeToString(make([]byte, 32)), Sequence: 1,
		EncryptionKey: base64.RawURLEncoding.EncodeToString(sk.PublicKey().Bytes()), Expires: time.Now().Unix() + 120}
	if err := protocol.SignRegistration(r, k); err != nil {
		t.Fatal(err)
	}
	f := &fixture{ctx: ctx, client: client, key: k, sk: sk, r: r}
	f.stream, f.challenge = f.open(t)
	return f
}

func (f *fixture) open(t *testing.T) (*connect.BidiStreamForClient[pb.Frame, pb.Frame], string) {
	t.Helper()
	stream := f.client.Serve(f.ctx)
	if err := stream.Send(nil); err != nil {
		t.Fatal(err)
	}
	msg, err := stream.Receive()
	if err != nil {
		t.Fatal(err)
	}
	nonce := msg.GetChallenge().GetNonce()
	data, err := base64.RawURLEncoding.Strict().DecodeString(nonce)
	if err != nil || len(data) != 16 {
		t.Fatal("invalid challenge")
	}
	return stream, nonce
}
func (f *fixture) join(t *testing.T, r *pb.Registration) {
	t.Helper()
	if err := f.stream.Send(joinFrame(r, f.key, f.challenge)); err != nil {
		t.Fatal(err)
	}
	msg, err := f.stream.Receive()
	if err != nil || msg.GetReady().GetSequence() != r.Sequence {
		t.Fatalf("no ready: %v %v", msg, err)
	}
}
func joinFrame(r *pb.Registration, k ed25519.PrivateKey, nonce string) *pb.Frame {
	return &pb.Frame{Body: &pb.Frame_Join{Join: &pb.Join{Registration: r, Proof: protocol.SignJoin(r, nonce, k)}}}
}
func (f *fixture) list(t *testing.T) []*pb.Listing {
	t.Helper()
	out, err := f.client.List(f.ctx, connect.NewRequest(&pb.ListRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	return out.Msg.Listings
}
func (f *fixture) seal(t *testing.T) (*pb.Query, *protocol.Reader) {
	t.Helper()
	q, reader, err := protocol.Seal(f.r, wire.Chat{Messages: []wire.Message{{Role: "user", Content: "private"}}, MaxTokens: 64})
	if err != nil {
		t.Fatal(err)
	}
	return q, reader
}
func (f *fixture) recv(t *testing.T) *pb.Frame {
	t.Helper()
	msg, err := f.stream.Receive()
	if err != nil {
		t.Fatal(err)
	}
	return msg
}
func (f *fixture) writer(t *testing.T, q *pb.Query) *protocol.Writer {
	t.Helper()
	got := f.recv(t).GetQuery()
	if !proto.Equal(got, q) {
		t.Fatalf("expected dispatched query %s", q.Id)
	}
	_, writer, err := protocol.Open(f.r, got, f.sk, f.key)
	if err != nil {
		t.Fatal(err)
	}
	return writer
}
func final(t *testing.T, writer *protocol.Writer, text string) *pb.Chunk {
	t.Helper()
	chunk, err := writer.Finish(wire.Answer{Content: text, FinishReason: "stop", Usage: &wire.Usage{Prompt: 3, Completion: 1}})
	if err != nil {
		t.Fatal(err)
	}
	return chunk
}
func (f *fixture) send(t *testing.T, c *pb.Chunk) {
	t.Helper()
	if err := f.stream.Send(&pb.Frame{Body: &pb.Frame_Chunk{Chunk: c}}); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) generate(ctx context.Context, q *pb.Query) <-chan result {
	out := make(chan result, 8)
	go func() {
		defer close(out)
		stream, err := f.client.Generate(ctx, connect.NewRequest(q))
		if err == nil {
			defer stream.Close()
			for stream.Receive() {
				out <- result{chunk: stream.Msg()}
			}
			err = stream.Err()
		}
		if err != nil {
			out <- result{err: err}
		}
	}()
	return out
}
func expectError(t *testing.T, ch <-chan result, code connect.Code) {
	t.Helper()
	item := <-ch
	if item.err == nil || connect.CodeOf(item.err) != code {
		t.Fatalf("want %v, got %+v", code, item)
	}
}

func TestStreamingMultiplexAndRenewal(t *testing.T) {
	f := setup(t, newNetwork(nil))
	f.join(t, f.r)
	next := proto.CloneOf(f.r)
	next.Sequence++
	if err := protocol.SignRegistration(next, f.key); err != nil {
		t.Fatal(err)
	}
	f.join(t, next)
	list := f.list(t)
	if len(list) != 1 || list[0].Available != 2 || !proto.Equal(list[0].Registration, next) {
		t.Fatal("unexpected directory")
	}
	// Still-valid prior registrations remain usable during a refresh race.
	q1, reader := f.seal(t)
	a := f.generate(f.ctx, q1)
	first := f.writer(t, q1)
	q2, _ := f.seal(t)
	b := f.generate(f.ctx, q2)
	second := f.writer(t, q2)
	if list = f.list(t); len(list) != 1 || list[0].Available != 0 {
		t.Fatal("missing saturated provider")
	}
	q3, _ := f.seal(t)
	expectError(t, f.generate(f.ctx, q3), connect.CodeResourceExhausted)
	expectError(t, f.generate(f.ctx, q1), connect.CodeAlreadyExists)
	delta, err := first.Push("hello")
	if err != nil {
		t.Fatal(err)
	}
	f.send(t, delta)
	got := <-a
	text, answer, err := reader.Read(got.chunk)
	if err != nil || answer != nil || text != "hello" {
		t.Fatalf("missing live delta %v %v", err, got.err)
	}
	f.send(t, final(t, second, "second"))
	if v := <-b; !v.chunk.GetFinal() || v.chunk.Id != q2.Id {
		t.Fatalf("crossed answers %v", v.err)
	}
	if _, more := <-b; more {
		t.Fatal("expected end of second call")
	}
	f.send(t, final(t, first, "hello"))
	_, answer, err = reader.Read((<-a).chunk)
	if err != nil || answer.Content != "hello" {
		t.Fatal("invalid committed answer", err)
	}
	if _, more := <-a; more {
		t.Fatal("expected end of first call")
	}
	expectError(t, f.generate(f.ctx, q1), connect.CodeAlreadyExists)
	if list = f.list(t); len(list) != 1 || list[0].Available != 2 {
		t.Fatal("capacity not restored")
	}
}

func TestHandshakeAndReplay(t *testing.T) {
	f := setup(t, newNetwork(nil))
	f.join(t, f.r)
	for _, replay := range []bool{true, false} {
		other, ch := f.open(t)
		if ch == f.challenge {
			t.Fatal("nonce reused")
		}
		want := connect.CodeAlreadyExists
		if replay {
			ch = f.challenge
			want = connect.CodeUnauthenticated
		}
		if err := other.Send(joinFrame(f.r, f.key, ch)); err != nil {
			t.Fatal(err)
		}
		if _, err := other.Receive(); connect.CodeOf(err) != want {
			t.Fatalf("expected %v, got %v", want, err)
		}
	}
	if len(f.list(t)) != 1 {
		t.Fatal("duplicate connection evicted valid session")
	}
	if err := f.stream.Send(joinFrame(f.r, f.key, f.challenge)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.stream.Receive(); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("repeated sequence: %v", err)
	}
}

func TestAdmissionRechecked(t *testing.T) {
	var blocked atomic.Bool
	f := setup(t, newNetwork(func(*pb.Registration) bool { return !blocked.Load() }))
	f.join(t, f.r)
	q, _ := f.seal(t)
	ch := f.generate(f.ctx, q)
	writer := f.writer(t, q)
	blocked.Store(true)
	if len(f.list(t)) != 0 {
		t.Fatal("revoked provider visible")
	}
	f.send(t, final(t, writer, "answer"))
	expectError(t, ch, connect.CodePermissionDenied)
	denied, _ := f.seal(t)
	expectError(t, f.generate(f.ctx, denied), connect.CodePermissionDenied)
}

func TestInvalidReceiptAndCancellation(t *testing.T) {
	f := setup(t, newNetwork(nil))
	f.join(t, f.r)
	q, _ := f.seal(t)
	ch := f.generate(f.ctx, q)
	last := final(t, f.writer(t, q), "partial")
	last.Receipt.PromptTokens++
	f.send(t, last)
	expectError(t, ch, connect.CodeDataLoss)
	if f.recv(t).GetCancel().GetId() != q.Id {
		t.Fatal("missing cancel after bad receipt")
	}
	ctx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	other, _ := f.seal(t)
	interrupted := f.generate(ctx, other)
	f.writer(t, other)
	cancel()
	expectError(t, interrupted, connect.CodeCanceled)
	if f.recv(t).GetCancel().GetId() != other.Id {
		t.Fatal("missing cancel on caller disconnect")
	}
	if f.list(t)[0].Available != 2 {
		t.Fatal("cancellation did not restore capacity")
	}
}

func TestMissedHeartbeat(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNetwork(nil)
		n.heartbeat = time.Second
		f := setup(t, n)
		f.join(t, f.r)
		ping := f.recv(t).GetPing()
		if ping.GetNonce() == "" {
			t.Fatal("missing ping")
		}
		if err := f.stream.Send(&pb.Frame{Body: &pb.Frame_Pong{Pong: ping}}); err != nil {
			t.Fatal(err)
		}
		if next := f.recv(t).GetPing(); next.GetNonce() == "" || next.Nonce == ping.Nonce {
			t.Fatal("bad heartbeat renewal")
		}
		if _, err := f.stream.Receive(); connect.CodeOf(err) != connect.CodeDeadlineExceeded {
			t.Fatalf("missed heartbeat: %v", err)
		}
		if len(f.list(t)) != 0 {
			t.Fatal("timed-out provider retained")
		}
	})
}

func TestTimeoutsAndCapacityRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNetwork(nil)
		n.handshake = time.Second
		n.generation = time.Second
		f := setup(t, n)
		if _, err := f.stream.Receive(); connect.CodeOf(err) != connect.CodeDeadlineExceeded {
			t.Fatalf("join timeout: %v", err)
		}
		f.stream, f.challenge = f.open(t)
		f.join(t, f.r)
		q, _ := f.seal(t)
		waiting := f.generate(f.ctx, q)
		f.writer(t, q)
		expectError(t, waiting, connect.CodeDeadlineExceeded)
		if f.recv(t).GetCancel().GetId() != q.Id {
			t.Fatal("generation timeout did not cancel provider work")
		}
		if f.list(t)[0].Available != 2 {
			t.Fatal("slot retained after timeout")
		}
		next, _ := f.seal(t)
		result := f.generate(f.ctx, next)
		f.writer(t, next)
		if err := f.stream.Send(&pb.Frame{Body: &pb.Frame_Failure{Failure: &pb.Failure{Id: next.Id, Code: "rate-limit"}}}); err != nil {
			t.Fatal(err)
		}
		expectError(t, result, connect.CodeResourceExhausted)
	})
}

func TestSDKWithHTTP2(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const origin = "http://127.0.0.1"
		client := memoryHTTP(t, newNetwork(nil))
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
		defer cancel()
		srv, err := sdk.New(sdk.Config{Registration: &pb.Registration{Name: "fixture", Model: "demo", Concurrency: 2,
			ContextTokens: 4096, WeightsSha256: base64.RawURLEncoding.EncodeToString(make([]byte, 32))}, Backend: sdk.Sim{}})
		if err != nil {
			t.Fatal(err)
		}
		start := srv.Registration()
		f := &fixture{ctx: ctx, client: pbconnect.NewNetworkServiceClient(client, origin)}
		provider, stop := context.WithCancel(ctx)
		defer stop()
		done := make(chan error, 1)
		go func() { done <- srv.Serve(provider, origin, client) }()
		synctest.Wait()
		if listings := f.list(t); len(listings) != 1 || !proto.Equal(listings[0].Registration, start) {
			t.Fatal("SDK join failed")
		}
		// Cross the original lease boundary, including several pings and
		// two or more independently signed renewals, without a wall-clock wait.
		time.Sleep(125 * time.Second)
		listings := f.list(t)
		if len(listings) != 1 || listings[0].Registration.Sequence <= start.Sequence || listings[0].Available != 2 {
			t.Fatal("renewal failed")
		}
		f.r = listings[0].Registration
		q, reader := f.seal(t)
		var body string
		var answer *wire.Answer
		for v := range f.generate(ctx, q) {
			if v.err != nil || answer != nil {
				t.Fatalf("unexpected stream status %v", v.err)
			}
			delta, complete, err := reader.Read(v.chunk)
			if err != nil {
				t.Fatal(err)
			}
			body += delta
			if v.chunk.Final {
				if !v.chunk.GetReceipt().GetSimulation() {
					t.Fatal("missing simulation flag")
				}
				answer = complete
			}
		}
		if answer == nil || body == "" || answer.Content != body || answer.Usage == nil {
			t.Fatal("incomplete SDK result")
		}
		stop()
		<-done
		synctest.Wait()
		if len(f.list(t)) != 0 {
			t.Fatal("disconnected SDK still listed")
		}
	})
}

func TestLeaseExpiryWhileBusy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := setup(t, newNetwork(nil))
		f.r.Expires = time.Now().Unix() + 1
		if err := protocol.SignRegistration(f.r, f.key); err != nil {
			t.Fatal(err)
		}
		f.join(t, f.r)
		q, _ := f.seal(t)
		call := f.generate(f.ctx, q)
		f.writer(t, q)
		if _, err := f.stream.Receive(); connect.CodeOf(err) != connect.CodeDeadlineExceeded {
			t.Fatalf("lease expiry: %v", err)
		}
		expectError(t, call, connect.CodeUnavailable)
		if len(f.list(t)) != 0 {
			t.Fatal("expired listing retained")
		}
		f.stream, f.challenge = f.open(t)
		renewed := proto.CloneOf(f.r)
		renewed.Sequence++
		renewed.Expires = time.Now().Unix() + 120
		if err := protocol.SignRegistration(renewed, f.key); err != nil {
			t.Fatal(err)
		}
		f.join(t, renewed)
		expectError(t, f.generate(f.ctx, q), connect.CodeFailedPrecondition)
	})
}

func TestSlowConsumerCannotBlockDispatcher(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		j := &job{replies: make(chan result, 3)}
		done := make(chan struct{})
		go func() {
			defer close(done)
			for i := range 100 {
				j.emit(&pb.Chunk{Index: uint32(i)}, nil)
			}
		}()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("dispatcher blocked")
		}
		if len(j.replies) != 3 || (<-j.replies).chunk.Index != 0 || (<-j.replies).chunk.Index != 1 {
			t.Fatal("bounded queue lost order")
		}
		expectError(t, j.replies, connect.CodeResourceExhausted)
	})
}
