package main

import (
	"connectrpc.com/connect"
	"context"
	"crypto/rand"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/http"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
	"weightlink/gen/weightlink/v2/pbconnect"
)

//go:embed web/index.html web/style.css web/mark.svg web/dist/app.js
var assets embed.FS

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}
func (p *peer) approval(w http.ResponseWriter, r *http.Request) {
	args := r.URL.Query()
	for name, v := range args {
		if len(v) != 1 || !(name == "provider" || name == "model" || name == "encryption_key" || name == "finished") {
			http.Error(w, "invalid lookup", 400)
			return
		}
	}
	p.mu.Lock()
	rt := p.known[args.Get("provider")]
	p.mu.Unlock()
	if p.trust == nil || rt == nil || rt.Model != args.Get("model") || rt.EncryptionKey != args.Get("encryption_key") {
		http.Error(w, "unavailable", 403)
		return
	}
	now := time.Now()
	t := now.Unix()
	if args.Has("finished") {
		var err error
		t, err = strconv.ParseInt(args.Get("finished"), 10, 64)
		if err != nil || t < now.Unix()-60 || t > now.Unix()+30 {
			http.Error(w, "invalid completion time", 400)
			return
		}
	}
	g := p.trust.covering(rt.Registration, now, t)
	if g == nil {
		http.Error(w, "unavailable", 403)
		return
	}
	writeJSON(w, g)
}

func (p *peer) site(api, lab bool) http.Handler {
	mux := http.NewServeMux()
	path, h := pbconnect.NewNetworkServiceHandler(p, connect.WithReadMaxBytes(1<<20), connect.WithSendMaxBytes(4<<20))
	var instanceBytes [16]byte
	rand.Read(instanceBytes[:])
	instance := base64.RawURLEncoding.EncodeToString(instanceBytes[:])
	// Bind a browser tab to one running gateway, even after port reuse.
	// This is not a secret and grants no user identity or billing rights.
	bound := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Weightlink-Instance") != instance {
				http.Error(w, "client restarted; reload this tab", http.StatusConflict)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
	mux.Handle(path, bound(h))
	if api {
		mux.Handle("/v1/", compatible(p))
	}
	mux.Handle("GET /v2/approval", bound(http.HandlerFunc(p.approval)))
	cfg := map[string]any{"instance": instance, "mode": "client", "pin": "", "version": 2, "lab": lab, "relays": len(p.relays), "api": api}
	if lab {
		cfg["mode"] = "local"
	}
	if len(p.pins) == 1 {
		cfg["pin"] = p.pins[0]
	}
	if t := p.trust; t != nil {
		cfg["policy"] = map[string]string{"authority": t.Authority, "weights_sha256": t.Weights, "image_sha256": t.Image}
	}
	mux.HandleFunc("GET /config.json", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, cfg) })
	for _, file := range []string{"index.html", "style.css", "mark.svg", "dist/app.js"} {
		data, err := assets.ReadFile("web/" + file)
		if err != nil {
			panic(err)
		}
		url := "/" + strings.TrimPrefix(file, "dist/")
		if file == "index.html" {
			url = "/{$}"
		}
		mux.HandleFunc("GET "+url, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", mime.TypeByExtension(file[strings.LastIndexByte(file, '.'):]))
			w.Write(data)
		})
	}
	busy := make(chan struct{}, 80)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("Content-Security-Policy", "default-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'; connect-src 'self'; style-src 'self'")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		host, _, e := net.SplitHostPort(r.Host)
		caller, _, ec := net.SplitHostPort(r.RemoteAddr)
		origin := r.Header.Get("Origin")
		if e != nil || ec != nil || !localHost(host) || !net.ParseIP(caller).IsLoopback() || (origin != "" && origin != "http://"+r.Host) {
			http.Error(w, "loopback only", 403)
			return
		}
		select {
		case busy <- struct{}{}:
			defer func() { <-busy }()
		default:
			http.Error(w, "busy", 429)
			return
		}
		ctrl := http.NewResponseController(w)
		ctrl.SetReadDeadline(time.Now().Add(12 * time.Second))
		ctrl.SetWriteDeadline(time.Now().Add(265 * time.Second))
		mux.ServeHTTP(w, r)
	})
}

func listen(addr string, public bool) (net.Listener, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil || (!public && !localHost(host)) {
		return nil, errors.New("use a loopback address, or TLS certificate and key for an external relay")
	}
	if host == "localhost" {
		addr = strings.Replace(addr, host, "127.0.0.1", 1)
	}
	return net.Listen("tcp", addr)
}
func serve(ctx context.Context, l net.Listener, h http.Handler, cert, key string) error {
	defer l.Close()
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetHTTP2(true)
	protocols.SetUnencryptedHTTP2(cert == "")
	srv := &http.Server{Handler: h, Protocols: protocols, ReadHeaderTimeout: 8 * time.Second, MaxHeaderBytes: 16 << 10, IdleTimeout: 75 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	stop := context.AfterFunc(ctx, func() { srv.Close() })
	defer stop()
	var err error
	if cert != "" {
		err = srv.ServeTLS(l, cert, key)
	} else {
		err = srv.Serve(l)
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
func showUI(ctx context.Context, p *peer, addr string, open, api, lab bool) error {
	l, err := listen(addr, false)
	if err != nil {
		return err
	}
	base := "http://" + l.Addr().String()
	fmt.Printf("Weightlink v2 · installed client\n%s/\n", base)
	if api {
		fmt.Printf("Agent API  %s/v1\n", base)
	}
	if open && runtime.GOOS == "darwin" {
		go exec.Command("/usr/bin/open", base+"/").Run()
	}
	return serve(ctx, l, p.site(api, lab), "", "")
}
