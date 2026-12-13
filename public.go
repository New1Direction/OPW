package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/coder/websocket"
	pb "weightlink/gen/weightlink/v2"
	"weightlink/gen/weightlink/v2/pbconnect"
	"weightlink/transport"
)

// Only the relay RPC server consumes these connections. No TCP destination
// can be selected by a caller, and no other local service is mounted.
type inbound struct {
	ctx    context.Context
	queue  chan net.Conn
	cancel context.CancelFunc
	addr   net.Addr
}

func (l *inbound) Accept() (net.Conn, error) {
	select {
	case conn := <-l.queue:
		return conn, nil
	case <-l.ctx.Done():
		return nil, net.ErrClosed
	}
}
func (l *inbound) Close() error   { l.cancel(); return nil }
func (l *inbound) Addr() net.Addr { return l.addr }

type boundSocket struct {
	net.Conn
	release func()
	once    sync.Once
}

func (b *boundSocket) Close() error { b.once.Do(b.release); return nil }

const socketPath = "/weightlink/v2/socket"
const wsProtocol = "weightlink.h2.v2"

func publicRelay(ctx context.Context, args []string) error {
	f := flag.NewFlagSet("public-relay", flag.ContinueOnError)
	listenAt := f.String("listen", "127.0.0.1:0", "loopback behind a WebSocket TLS terminator")
	ttl := f.Duration("lifetime", 0, "optional automatic shutdown")
	policyFile := f.String("policy", "", "optional independent grant policy")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || *ttl < 0 {
		return errors.New("invalid relay arguments")
	}
	p, e := loadPolicy(*policyFile)
	if e != nil {
		return e
	}
	if *ttl > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *ttl)
		defer cancel()
	}
	l, e := listen(*listenAt, false)
	if e != nil {
		return e
	}
	fmt.Println("Weightlink public relay", l.Addr())
	return serve(ctx, l, socketHandler(ctx, l.Addr(), p), "", "")
}

func socketHandler(parent context.Context, addr net.Addr, p *policy) http.Handler {
	ctx, cancel := context.WithCancel(parent)
	l := &inbound{ctx: ctx, cancel: cancel, addr: addr, queue: make(chan net.Conn)}
	slots := make(chan struct{}, 128)
	opts := new(http.Protocols)
	opts.SetUnencryptedHTTP2(true)
	inner := &http.Server{Handler: transport.New(func(r *pb.Registration) bool {
		return p.allows(r, time.Now())
	}), Protocols: opts, ReadHeaderTimeout: 6 * time.Second, IdleTimeout: 45 * time.Second, MaxHeaderBytes: 16 << 10, BaseContext: func(net.Listener) context.Context { return ctx }}
	context.AfterFunc(ctx, func() { inner.Close() })
	go func() { defer cancel(); _ = inner.Serve(l) }()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != "GET" || r.URL.RawQuery != "" || r.Header.Get("Origin") != "" {
			http.Error(w, "unsupported", 400)
			return
		}
		if r.URL.Path == "/healthz" {
			if ctx.Err() != nil {
				http.Error(w, "stopped", 503)
				return
			}
			writeJSON(w, map[string]any{"service": "weightlink", "protocol": wsProtocol, "policy_required": p != nil})
			return
		}
		if r.URL.Path != socketPath || r.Header.Get("Sec-WebSocket-Protocol") != wsProtocol {
			http.NotFound(w, r)
			return
		}
		select {
		case slots <- struct{}{}:
		default:
			http.Error(w, "relay full", 429)
			return
		}
		defer func() { <-slots }()
		conn, e := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{wsProtocol}})
		if e != nil {
			return
		}
		defer conn.CloseNow()
		ctx2, end := context.WithTimeout(ctx, 50*time.Minute)
		defer end()
		n := websocket.NetConn(ctx2, conn, websocket.MessageBinary)
		conn.SetReadLimit(2 << 20)
		b := &boundSocket{Conn: n, release: func() { end(); conn.CloseNow() }}
		select {
		case l.queue <- b:
		case <-ctx2.Done():
			return
		}
		<-ctx2.Done()
	})
}

// The HTTP/2 client does not get a fallback network route. Every connection,
// including reconnects, is carried inside a fresh TLS-protected WebSocket.
func (d *relayTarget) rpcOrigin() string {
	if strings.HasPrefix(d.origin, "wss://") {
		return "http://127.0.0.1"
	}
	return d.origin
}
func socketTarget(u *url.URL, outer *http.Client) *relayTarget {
	flags := new(http.Protocols)
	flags.SetUnencryptedHTTP2(true)
	tr := &http.Transport{Protocols: flags, IdleConnTimeout: 30 * time.Second, DisableCompression: true, MaxConnsPerHost: 4, MaxResponseHeaderBytes: 16384}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != "127.0.0.1:80" {
			return nil, errors.New("wrong relay route")
		}
		dial, done := context.WithTimeout(ctx, 12*time.Second)
		defer done()
		c, _, err := websocket.Dial(dial, u.String()+socketPath, &websocket.DialOptions{HTTPClient: outer, Subprotocols: []string{wsProtocol}})
		if err != nil {
			return nil, err
		}
		if c.Subprotocol() != wsProtocol {
			c.CloseNow()
			return nil, errors.New("incorrect subprotocol")
		}
		n := websocket.NetConn(context.Background(), c, websocket.MessageBinary)
		c.SetReadLimit(2 << 20)
		return &boundSocket{Conn: n, release: func() { c.CloseNow() }}, nil
	}
	d := &relayTarget{origin: u.String(), client: &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	d.rpc = pbconnect.NewNetworkServiceClient(d.client, d.rpcOrigin(), connect.WithReadMaxBytes(2<<20), connect.WithSendMaxBytes(1<<20))
	return d
}
