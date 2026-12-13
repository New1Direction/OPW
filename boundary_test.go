package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"testing"
	"testing/synctest"

	"google.golang.org/protobuf/proto"

	pb "weightlink/gen/weightlink/v2"
	"weightlink/gen/weightlink/v2/pbconnect"
	"weightlink/protocol"
	"weightlink/sdk"
	"weightlink/transport"
	"weightlink/wire"
)

const (
	promptMark = "PRIVATE_PROMPT_99ff14f2d296"
	answerMark = "PRIVATE_ANSWER_42cab979f0be"
	errorMark  = "PRIVATE_BACKEND_ERROR_97d11027"
)

type boundaryBackend struct{}

func (boundaryBackend) Complete(_ context.Context, _ string, c wire.Chat, emit func(string) error) (wire.Answer, error) {
	if len(c.Messages) != 1 || c.Messages[0].Content != promptMark {
		return wire.Answer{}, errors.New("unexpected decrypted message")
	}
	if c.MaxTokens == 9 {
		return wire.Answer{}, errors.New(errorMark + " " + promptMark)
	}
	if err := emit(answerMark); err != nil {
		return wire.Answer{}, err
	}
	return wire.Answer{Content: answerMark, FinishReason: "stop", Usage: &wire.Usage{Prompt: 6, Completion: 4}}, nil
}

// All dials terminate at this in-memory listener, including the SDK's
// bidirectional stream. HTTP/2 and Connect use their normal codecs.
type boundaryListener struct {
	accepted chan net.Conn
	done     chan struct{}
	once     sync.Once
}

func (l *boundaryListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.accepted:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}
func (l *boundaryListener) Close() error { l.once.Do(func() { close(l.done) }); return nil }
func (*boundaryListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }
func (l *boundaryListener) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	a, b := net.Pipe()
	select {
	case l.accepted <- b:
		return a, nil
	case <-l.done:
	case <-ctx.Done():
	}
	a.Close()
	b.Close()
	return nil, net.ErrClosed
}

type boundaryWriter struct {
	http.ResponseWriter
	body bytes.Buffer
}

func (w *boundaryWriter) Flush()                      { w.ResponseWriter.(http.Flusher).Flush() }
func (w *boundaryWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *boundaryWriter) Write(p []byte) (int, error) {
	w.body.Write(p)
	return w.ResponseWriter.Write(p)
}

// Inspect clear Connect envelopes at the relay, after HTTP/2 framing.
// A raw wire search alone could incorrectly report success due to gzip.
func boundaryPackets(t *testing.T, b []byte) [][]byte {
	t.Helper()
	var packets [][]byte
	for len(b) > 0 {
		if len(b) < 5 {
			t.Fatal("truncated Connect envelope")
		}
		flags, n := b[0], int(binary.BigEndian.Uint32(b[1:]))
		if n > len(b)-5 || flags & ^byte(3) != 0 {
			t.Fatal("invalid Connect frame")
		}
		payload := b[5 : 5+n]
		b = b[5+n:]
		if flags&1 != 0 {
			r, err := gzip.NewReader(bytes.NewReader(payload))
			if err != nil {
				t.Fatal(err)
			}
			payload, err = io.ReadAll(r)
			if err != nil {
				t.Fatal(err)
			}
			r.Close()
		}
		noCanary(t, payload)
		if flags&2 == 0 {
			packets = append(packets, payload)
		}
	}
	return packets
}
func noCanary(t *testing.T, b []byte) {
	t.Helper()
	for _, s := range []string{promptMark, answerMark, errorMark} {
		if bytes.Contains(b, []byte(s)) || bytes.Contains(b, []byte(base64.RawStdEncoding.EncodeToString([]byte(s)))) {
			t.Fatal("private canary crossed relay boundary")
		}
	}
}

func TestRelayConfidentiality(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		type exchange struct {
			path             string
			headers, in, out []byte
		}
		captured := make(chan exchange, 3)
		relay := transport.New(nil)
		observe := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == pbconnect.NetworkServiceListProcedure {
				relay.ServeHTTP(w, r)
				return
			}
			var in, headers bytes.Buffer
			headers.WriteString(r.URL.String())
			r.Header.Write(&headers)
			r.Body = struct {
				io.Reader
				io.Closer
			}{io.TeeReader(r.Body, &in), r.Body}
			dst := &boundaryWriter{ResponseWriter: w}
			relay.ServeHTTP(dst, r)
			w.Header().Write(&headers)
			captured <- exchange{r.URL.Path, headers.Bytes(), in.Bytes(), dst.body.Bytes()}
		})
		listener := &boundaryListener{accepted: make(chan net.Conn), done: make(chan struct{})}
		dest, err := target("http://127.0.0.1")
		if err != nil {
			t.Fatal(err)
		}
		defer dest.client.CloseIdleConnections()
		dest.client.Transport.(*http.Transport).DialContext = listener.dial
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go serve(ctx, listener, observe, "", "")
		provider, err := sdk.New(sdk.Config{Registration: &pb.Registration{Name: "Boundary", Model: "test", ContextTokens: 1024, Concurrency: 1, WeightsSha256: simWeights(), Simulation: true}, Backend: boundaryBackend{}})
		if err != nil {
			t.Fatal(err)
		}
		go provider.Serve(ctx, dest.origin, dest.client)
		synctest.Wait()
		p := &peer{relays: []*relayTarget{dest}, pins: []string{provider.Registration().Provider}, allowSim: true}
		routes, err := p.directory(ctx)
		if err != nil || len(routes) != 1 {
			t.Fatalf("expected one pinned provider: %v", err)
		}
		chat := wire.Chat{Messages: []wire.Message{{Role: "user", Content: promptMark}}, MaxTokens: 8}
		var delta string
		answer, record, err := p.ask(ctx, routes[0], chat, func(s string) error { delta += s; return nil })
		if err != nil || delta != answerMark || answer.Content != answerMark || record == nil || protocol.VerifyReceipt(record.Receipt) != nil {
			t.Fatalf("signed round trip failed: %v", err)
		}
		chat.MaxTokens = 9
		if _, failed, err := p.ask(ctx, routes[0], chat, nil); err == nil || failed != nil {
			t.Fatal("backend failure produced an accepted completion")
		} else {
			noCanary(t, []byte(err.Error()))
		}
		cancel()
		synctest.Wait()
		// Positive controls require seeing both directions on both RPCs.
		// The client and operator must exchange the identical signed final.
		var queries, forwards, failures, signatures int
		for len(captured) > 0 {
			ex := <-captured
			noCanary(t, ex.headers)
			in, out := boundaryPackets(t, ex.in), boundaryPackets(t, ex.out)
			if ex.path == pbconnect.NetworkServiceGenerateProcedure {
				for _, b := range in {
					var q pb.Query
					if proto.Unmarshal(b, &q) != nil || protocol.ValidateQuery(&q) != nil {
						t.Fatal("expected a sealed client query")
					}
					queries++
				}
				for _, b := range out {
					var c pb.Chunk
					if proto.Unmarshal(b, &c) != nil {
						t.Fatal("expected a client chunk")
					}
					if proto.Equal(c.Receipt, record.Receipt) {
						signatures++
					}
				}
			} else if ex.path == pbconnect.NetworkServiceServeProcedure {
				for _, b := range out {
					var f pb.Frame
					if proto.Unmarshal(b, &f) != nil {
						t.Fatal("invalid relay frame")
					}
					if f.GetQuery() != nil {
						forwards++
					}
				}
				for _, b := range in {
					var f pb.Frame
					if proto.Unmarshal(b, &f) != nil {
						t.Fatal("invalid provider frame")
					}
					if proto.Equal(f.GetChunk().GetReceipt(), record.Receipt) {
						signatures++
					}
					if f.GetFailure().GetCode() == "backend" {
						failures++
					}
				}
			}
		}
		if queries != 2 || forwards != 2 || failures != 1 || signatures != 2 {
			t.Fatalf("incomplete capture: requests %d forwarded %d failures %d signatures %d", queries, forwards, failures, signatures)
		}
	})
}
