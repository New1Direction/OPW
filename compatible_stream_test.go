package main

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	pb "weightlink/gen/weightlink/v2"
	"weightlink/gen/weightlink/v2/pbconnect"
	"weightlink/protocol"
	"weightlink/wire"
)

// Use real Connect responses over a single in-memory connection. The fixture
// can withhold the final receipt until the API flushes the first text delta.
type streamListener struct {
	conn chan net.Conn
	done chan struct{}
}

func (l *streamListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conn:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}
func (l *streamListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }
func (l *streamListener) Close() error   { close(l.done); return nil }

type sseFixture struct {
	pbconnect.UnimplementedNetworkServiceHandler
	r         *pb.Registration
	key       ed25519.PrivateKey
	session   *ecdh.PrivateKey
	mode      string
	first     chan struct{}
	cancelled chan struct{}
}

func (f *sseFixture) List(context.Context, *connect.Request[pb.ListRequest]) (*connect.Response[pb.ListResponse], error) {
	return connect.NewResponse(&pb.ListResponse{Listings: []*pb.Listing{{Registration: f.r, Available: 1}}}), nil
}

func (f *sseFixture) Generate(ctx context.Context, req *connect.Request[pb.Query], out *connect.ServerStream[pb.Chunk]) error {
	_, w, err := protocol.Open(f.r, req.Msg, f.session, f.key)
	if err != nil {
		return err
	}
	if f.mode != "terminal" {
		for i, text := range []string{"First ", "世界"} {
			chunk, err := w.Push(text)
			if err != nil {
				return err
			}
			if f.mode == "bad-aead" {
				chunk.Ciphertext[0] ^= 1
			}
			if err := out.Send(chunk); err != nil {
				return err
			}
			if i == 0 && f.mode == "live" {
				select {
				case <-f.first:
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(3 * time.Second):
					return errors.New("first delta was buffered")
				}
			}
			if f.mode == "disconnect" {
				<-ctx.Done()
				close(f.cancelled)
				return ctx.Err()
			}
		}
	}
	chunk, err := w.Finish(wire.Answer{Content: "First 世界", Usage: &wire.Usage{Prompt: 10, Completion: 2}, FinishReason: "stop"})
	if err != nil {
		return err
	}
	if strings.HasPrefix(f.mode, "bad-signature") {
		chunk.Receipt.Signature = raw64(make([]byte, 64))
	}
	return out.Send(chunk)
}

func newSSEFixture(t *testing.T, mode string) (*peer, *sseFixture) {
	t.Helper()
	r, key := newPeerRegistration(t)
	sk, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	r.EncryptionKey = raw64(sk.PublicKey().Bytes())
	if err = protocol.SignRegistration(r, key); err != nil {
		t.Fatal(err)
	}
	f := &sseFixture{r: r, key: key, session: sk, mode: mode, first: make(chan struct{}), cancelled: make(chan struct{})}
	_, handler := pbconnect.NewNetworkServiceHandler(f)
	l := &streamListener{make(chan net.Conn), make(chan struct{})}
	server := &http.Server{Handler: handler}
	go server.Serve(l)
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		c, s := net.Pipe()
		select {
		case l.conn <- s:
			return c, nil
		case <-ctx.Done():
			c.Close()
			s.Close()
			return nil, ctx.Err()
		}
	}}
	t.Cleanup(func() { transport.CloseIdleConnections(); server.Close() })
	rpc := pbconnect.NewNetworkServiceClient(&http.Client{Transport: transport}, "http://fixture.invalid")
	p := &peer{maxIn: 5, maxOut: 10, pins: []string{r.Provider}, relays: []*relayTarget{{origin: "test", rpc: rpc}}}
	if strings.HasSuffix(mode, "policy") {
		pub, sign, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		p.trust = &policy{Authority: raw64(pub), Image: sampleHash(), Weights: r.WeightsSha256, Grants: filepath.Join(t.TempDir(), "grants.json")}
		g := endorsement{Provider: r.Provider, EncryptionKey: r.EncryptionKey, Model: r.Model, Image: p.trust.Image, Weights: p.trust.Weights, Evidence: sampleHash(), From: time.Now().Unix() - 5, Until: r.Expires}
		g.Signature = raw64(ed25519.Sign(sign, g.message()))
		b, _ := json.Marshal([]endorsement{g})
		if err = os.WriteFile(p.trust.Grants, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return p, f
}

type streamRecorder struct {
	*httptest.ResponseRecorder
	f *sseFixture
}

func (w *streamRecorder) FlushError() error {
	w.Flush()
	if strings.Contains(w.Body.String(), `"content":"First "`) {
		select {
		case <-w.f.first:
		default:
			close(w.f.first)
		}
		if w.f.mode == "disconnect" {
			return errors.New("client disconnected")
		}
	}
	return nil
}

func TestCompatibleStream(t *testing.T) {
	for _, mode := range []string{"live", "terminal", "receipt", "tools", "history", "policy", "bad-aead", "bad-signature", "bad-signature-receipt", "bad-signature-tools", "bad-signature-policy", "disconnect"} {
		t.Run(mode, func(t *testing.T) {
			p, f := newSSEFixture(t, mode)
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			extra := ""
			history := ""
			if strings.HasSuffix(mode, "tools") {
				extra = `,"tools":[{"type":"function","function":{"name":"lookup"}}]`
			}
			if mode == "history" {
				history = `,{"role":"assistant","tool_calls":[{"id":"id","type":"function","function":{"name":"lookup","arguments":"{}"}}]},{"role":"tool","tool_call_id":"id","content":"ok"}`
			}
			body := `{"model":"fixture","messages":[{"role":"user","content":"Hi"}` + history + `],"max_tokens":32,"stream":true,"stream_options":{"include_usage":true}` + extra + `}`
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
			req.RemoteAddr = "127.0.0.1:12345"
			req.Header.Set("Content-Type", "application/json")
			if strings.HasSuffix(mode, "receipt") {
				req.Header.Set(includeReceiptHeader, "true")
			}
			w := &streamRecorder{httptest.NewRecorder(), f}
			compatible(p).ServeHTTP(w, req)
			resp := w.Result()
			defer resp.Body.Close()
			data := w.Body.String()
			got := resp.Header.Get("X-Weightlink-Stream")
			if mode == "bad-aead" || strings.HasPrefix(mode, "bad-signature-") {
				if w.Code != 502 || got != "" || w.Flushed || strings.Contains(data, "First") {
					t.Fatalf("unverified output: %d %s", w.Code, data)
				}
				return
			}
			want := "verified"
			if mode == "live" || mode == "bad-signature" || mode == "disconnect" {
				want = "provisional"
			}
			if got != want || !w.Flushed || w.Code != 200 || (resp.Header.Get(receiptHeader) != "") != (mode == "receipt") {
				t.Fatalf("status=%d stream=%q: %s", w.Code, got, data)
			}
			if mode == "bad-signature" || mode == "disconnect" {
				if !strings.Contains(data, "First ") || strings.Contains(data, "[DONE]") || strings.Contains(data, "prompt_tokens") || strings.Contains(data, `"finish_reason":"stop"`) ||
					strings.Contains(data, `"code":"verification_failed"`) != (mode == "bad-signature") {
					t.Fatal(data)
				}
				if mode == "disconnect" {
					select {
					case <-f.cancelled:
					case <-time.After(time.Second):
						t.Fatal("upstream not cancelled")
					}
				}
				return
			}
			if !strings.HasSuffix(data, "data: [DONE]\n\n") || strings.Count(data, "First ") != 1 || strings.Count(data, "世界") != 1 || strings.Count(data, `"finish_reason":"stop"`) != 1 ||
				strings.Count(data, `"total_tokens":12`) != 1 || strings.Contains(data, `"error"`) {
				t.Fatalf("incorrect completion: %s", data)
			}
		})
	}
}
