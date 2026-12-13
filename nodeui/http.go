package nodeui

import (
	"bytes"
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

//go:embed index.html style.css app.js mark.svg
var files embed.FS

func local(r *http.Request) bool {
	host, port, e := net.SplitHostPort(r.Host)
	caller, _, ec := net.SplitHostPort(r.RemoteAddr)
	n, ep := strconv.ParseUint(port, 10, 16)
	if e != nil || ec != nil || ep != nil || n == 0 || !net.ParseIP(caller).IsLoopback() || (host != "localhost" && !net.ParseIP(host).IsLoopback()) {
		return false
	}
	if a, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr); ok && (!a.IP.IsLoopback() || a.Port != int(n)) {
		return false
	}
	origin := r.Header.Values("Origin")
	if len(origin) > 1 || len(origin) == 1 && origin[0] != "http://"+r.Host {
		return false
	}
	site := r.Header.Get("Sec-Fetch-Site")
	return (site == "" || site == "same-origin" || site == "none") && (r.Method != http.MethodPost || len(origin) == 1)
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func (s *Site) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; frame-ancestors 'none'; form-action 'none'; base-uri 'none'")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	if !local(r) || r.URL.RawQuery != "" || r.URL.RawPath != "" {
		http.Error(w, "Loopback access only.", 403)
		return
	}
	ctrl := http.NewResponseController(w)
	_ = ctrl.SetReadDeadline(time.Now().Add(6 * time.Second))
	_ = ctrl.SetWriteDeadline(time.Now().Add(14 * time.Second))
	if r.Method == "GET" {
		switch r.URL.Path {
		case "/", "/app.js", "/style.css", "/mark.svg":
			file := r.URL.Path[1:]
			if file == "" {
				file = "index.html"
			}
			data, _ := files.ReadFile(file)
			h.Set("Content-Type", mime.TypeByExtension(filepath.Ext(file)))
			w.Write(data)
			return
		}
	}
	tokens := r.Header.Values("X-Weightlink-Node")
	if len(tokens) != 1 || subtle.ConstantTimeCompare([]byte(tokens[0]), []byte(s.token)) != 1 {
		http.Error(w, "Open the link printed by the node process.", 403)
		return
	}
	if r.Method == "POST" {
		if r.Header.Get("Content-Type") != "application/json" {
			http.Error(w, "Send JSON.", 415)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	}
	switch r.Method + " " + r.URL.Path {
	case "GET /state":
		s.mu.Lock()
		v := struct {
			Event
			Mode    string
			Running bool
		}{Event: s.event, Mode: s.mode, Running: s.cancel != nil}
		s.mu.Unlock()
		reply(w, v)
	case "POST /detect":
		var req struct {
			Engine string `json:"engine"`
		}
		if !decode(r, &req) || req.Engine != "" && !validEngine(req.Engine) {
			http.Error(w, "Use a loopback engine URL such as http://127.0.0.1:8000/v1.", 400)
			return
		}
		select {
		case s.probe <- struct{}{}:
			defer func() { <-s.probe }()
		default:
			http.Error(w, "Detection already running.", 429)
			return
		}
		reply(w, discover(r.Context(), req.Engine))
	case "POST /start":
		var c Config
		if !decode(r, &c) {
			http.Error(w, "Invalid settings.", 400)
			return
		}
		if err := c.validate(); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		if c.Mode == "standard" && c.Manifest == "" {
			if _, err := InstalledDigest(r.Context(), c.Engine, c.Model); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
		}
		if !s.launch(c) {
			http.Error(w, "Stop the current session first.", 409)
			return
		}
		reply(w, true)
	case "POST /stop":
		if !decode(r, &struct{}{}) {
			http.Error(w, "Invalid stop request.", 400)
			return
		}
		s.mu.Lock()
		if s.cancel != nil {
			s.event.Status = "Stopping"
			s.cancel()
		}
		s.mu.Unlock()
		reply(w, true)
	default:
		http.NotFound(w, r)
	}
}

// Strict flat configuration object. Reject duplicate fields, case aliases,
// null values and trailing data instead of silently merging consent flags.
func decode(r *http.Request, dst any) bool {
	b, err := io.ReadAll(r.Body)
	if err != nil || !utf8.Valid(b) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(b))
	v := reflect.ValueOf(dst).Elem()
	fields := make(map[string]any)
	for i := range v.NumField() {
		fields[v.Type().Field(i).Tag.Get("json")] = v.Field(i).Addr().Interface()
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return false
	}
	for d.More() {
		tok, err := d.Token()
		k, ok := tok.(string)
		var value json.RawMessage
		if err != nil || !ok || fields[k] == nil || d.Decode(&value) != nil || string(value) == "null" || json.Unmarshal(value, fields[k]) != nil {
			return false
		}
		delete(fields, k)
	}
	tok, err := d.Token()
	return err == nil && tok == json.Delim('}') && d.Decode(new(any)) == io.EOF
}

func validEngine(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Hostname() != "127.0.0.1" || u.Scheme != "http" || u.User != nil || s != "http://"+u.Host+"/v1" {
		return false
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	return err == nil && port > 0
}
func relayOrigin(s string) string {
	u, e := url.Parse(s)
	if e != nil || u.Hostname() == "" || u.User != nil || strings.HasSuffix(u.Host, ":") || strings.ContainsAny(s, "?#%") || u.Path != "" && u.Path != "/" {
		return ""
	}
	if p := u.Port(); p != "" {
		if n, e := strconv.ParseUint(p, 10, 16); e != nil || n == 0 {
			return ""
		}
	}
	if u.Scheme != "https" && u.Scheme != "wss" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback())) {
		return ""
	}
	return strings.ToLower(u.Scheme + "://" + u.Host)
}
func text(s string, limit int) bool {
	return s != "" && len(s) <= limit && strings.TrimSpace(s) == s && strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}
func path(s string) bool {
	return text(s, 4096) && filepath.IsAbs(s) && filepath.Clean(s) == s && s != "/"
}
func (c Config) validate() error {
	if c.Mode == "simulation" {
		if !reflect.DeepEqual(c, Config{Mode: "simulation"}) {
			return errors.New("The simulation accepts no engine, price or relay settings.")
		}
		return nil
	}
	if !c.Consent || c.Mode != "standard" && c.Mode != "confidential" {
		return errors.New("Confirm the sharing terms before starting a real node.")
	}
	if !validEngine(c.Engine) || !text(c.Name, 96) || !localModel(c.Model) || (c.Mode == "confidential" || c.Manifest != "") && !path(c.Manifest) {
		return errors.New("Check the engine, provider name, model and absolute manifest path.")
	}
	if len(c.Relays) < 1 || len(c.Relays) > 8 {
		return errors.New("Enter one to eight relay origins.")
	}
	seen := map[string]bool{}
	for _, r := range c.Relays {
		k := relayOrigin(r)
		if k == "" || seen[k] {
			return errors.New("Use distinct HTTPS or WSS relay origins or HTTP on loopback, one per line.")
		}
		seen[k] = true
	}
	if c.Workers < 1 || c.Workers > 128 || c.Context < 2 || c.Context > 1<<24 || c.MaxAttempts < 1 || c.MaxAttempts > 1_000_000_000 {
		return errors.New("Check your worker limit, context and attempt budget.")
	}
	if max(c.InputPrice, c.OutputPrice) > 1_000_000_000_000 {
		return errors.New("Rate exceeds the protocol limit.")
	}
	if c.InputPrice+c.OutputPrice == 0 && c.Credits != "" {
		return errors.New("Leave the credits path empty for free access.")
	}
	if c.InputPrice+c.OutputPrice > 0 && (!path(c.Credits) || !strings.HasSuffix(c.Credits, ".db")) {
		return errors.New("Enter an absolute private .db path to record credits.")
	}
	if c.Mode == "confidential" {
		if c.Credits != "" || c.InputPrice != 0 || c.OutputPrice != 0 {
			return errors.New("Confidential sessions require free access until sealed ledger identities are supported.")
		}
		if !path(c.Policy) || !path(c.Socket) {
			return errors.New("Confidential mode requires both policy and binding socket paths.")
		}
	} else if c.Policy != "" || c.Socket != "" {
		return errors.New("Choose confidential mode to require a policy.")
	}
	seen = map[string]bool{}
	for _, p := range []string{c.Manifest, c.Credits, c.Policy, c.Socket} {
		if p != "" && seen[p] {
			return errors.New("Choose distinct paths for each file.")
		}
		seen[p] = true
	}
	return nil
}

func (s *Site) launch(c Config) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.cancel != nil || s.start == nil {
		return false
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.generation++
	id := s.generation
	s.mode = c.Mode
	s.cancel = cancel
	s.event = Event{Status: "Starting", Model: c.Model}
	s.sessions.Go(func() {
		err := s.start(ctx, c, func(e Event) {
			s.mu.Lock()
			defer s.mu.Unlock()
			if id != s.generation || ctx.Err() != nil {
				return
			}
			x := &s.event
			// Worker shutdown emits link-down notifications even after a
			// terminal failure or budget stop. Preserve the original reason.
			if x.Status != "Failed" && x.Status != "Stopped" {
				if e.Status != "" {
					x.Status = e.Status
				}
				if e.Message != "" {
					x.Message = e.Message
				}
			}
			if e.Provider != "" {
				x.Provider = e.Provider
			}
			if e.Session != "" {
				x.Session = e.Session
			}
			if e.Model != "" {
				x.Model = e.Model
			}
			if e.SetMetrics || e.Active != 0 || e.Connected != 0 || e.Served|e.Errors|e.Attempts|e.PromptTokens|e.CompletionTokens|e.Earned|e.Outstanding|e.Paid != 0 {
				e.Status, e.Message, e.Provider, e.Session, e.Model = x.Status, x.Message, x.Provider, x.Session, x.Model
				*x = e
			}
		})
		s.mu.Lock()
		defer s.mu.Unlock()
		if err != nil && ctx.Err() == nil {
			if s.event.Status != "Failed" || s.event.Message == "" {
				s.event.Message = "Could not start or maintain the session. Check settings and retry."
			}
			s.event.Status = "Failed"
		} else if s.event.Status != "Stopped" {
			s.event.Status = "Stopped"
			s.event.Message = "Session stopped. Counters show the latest reported totals."
		}
		s.event.Active = 0
		s.event.Connected = 0
		s.cancel = nil
		cancel()
	})
	return true
}
