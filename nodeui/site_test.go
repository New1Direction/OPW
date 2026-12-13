package nodeui

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
)

const origin = "http://127.0.0.1:8986"

func request(s *Site, method, path, body string) *http.Request {
	r := httptest.NewRequest(method, origin+path, strings.NewReader(body))
	r.RemoteAddr = "127.0.0.1:54321"
	r.Header.Set("Origin", origin)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Weightlink-Node", s.Token())
	return r
}
func runRequest(s *Site, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}
func TestAccess(t *testing.T) {
	s := New(nil)
	if s.Token() == New(nil).Token() {
		t.Fatal("shared token")
	}
	for _, p := range []string{"/", "/style.css", "/app.js", "/mark.svg"} {
		r := request(s, "GET", p, "")
		r.Header.Del("X-Weightlink-Node")
		w := runRequest(s, r)
		if w.Code != 200 || w.Body.Len() == 0 || strings.Contains(w.Body.String(), s.Token()) || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
			t.Fatal("unsafe asset", p)
		}
	}
	for _, bad := range []func(*http.Request){
		func(r *http.Request) { r.Host = "invalid.example:8986" },
		func(r *http.Request) { r.RemoteAddr = "192.0.2.10:54321" },
		func(r *http.Request) { r.Header.Del("Origin") },
		func(r *http.Request) { r.Header.Set("Origin", "http://127.0.0.1:4777") },
		func(r *http.Request) { r.Header.Add("Origin", origin) },
		func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		func(r *http.Request) { r.Header.Del("X-Weightlink-Node") },
		func(r *http.Request) { r.Header.Add("X-Weightlink-Node", s.Token()) },
		func(r *http.Request) { r.URL.RawQuery = "token=" + s.Token() },
	} {
		r := request(s, "POST", "/stop", "{}")
		bad(r)
		if runRequest(s, r).Code != 403 {
			t.Fatal("unsafe request passed")
		}
	}
	r := request(s, "GET", "/state", "")
	r.Header.Del("X-Weightlink-Node")
	if runRequest(s, r).Code != 403 {
		t.Fatal("state without token")
	}
}
func TestLaunchLifecycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var callbacks []func(Event)
		s := New(func(ctx context.Context, c Config, emit func(Event)) error {
			if c.Mode != "simulation" {
				return errors.New("unexpected mode")
			}
			callbacks = append(callbacks, emit)
			emit(Event{Status: "Ready", Provider: "test-provider"})
			emit(Event{Served: 1, Active: 1, Attempts: 2, Earned: 51})
			<-ctx.Done()
			return ctx.Err()
		})
		defer s.Close()
		post := func(path, body string, status int) {
			t.Helper()
			w := runRequest(s, request(s, "POST", path, body))
			if w.Code != status {
				t.Fatalf("%s: got %d, wanted %d", path, w.Code, status)
			}
			synctest.Wait()
		}
		state := func() Event {
			t.Helper()
			var e Event
			if json.Unmarshal(runRequest(s, request(s, "GET", "/state", "")).Body.Bytes(), &e) != nil {
				t.Fatal("invalid state")
			}
			return e
		}
		if state().Status != "Idle" || len(callbacks) != 0 {
			t.Fatal("automatic sharing")
		}
		for _, bad := range []string{`{"mode":"standard"}`, `{"mode":"simulation","relays":["https://somewhere"]}`, `{"mode":"simulation","mode":"simulation"}`, `{"mode":"simulation","Consent":true}`, `{"mode":"simulation","model":null}`, `{"mode":"simulation"}{}`, strings.Repeat(" ", 17000)} {
			post("/start", bad, 400)
		}
		const sim = `{"mode":"simulation"}`
		post("/start", sim, 200)
		post("/start", sim, 409)
		if x := state(); x.Provider != "test-provider" || x.Served != 1 || x.Earned != 51 || x.Status != "Ready" {
			t.Fatal("lost monitoring data")
		}
		post("/stop", "{}", 200)
		if x := state(); x.Active != 0 || x.Status != "Stopped" {
			t.Fatal("stop did not cancel")
		}
		post("/start", sim, 200)
		callbacks[0](Event{Status: "stale"})
		if state().Status == "stale" {
			t.Fatal("late event crossed sessions")
		}
		s.Close()
		synctest.Wait()
		post("/start", sim, 409)
	})
}
func TestSharing(t *testing.T) {
	base := Config{Mode: "standard", Name: "Operator", Engine: "http://127.0.0.1:8000/v1", Model: "local", Manifest: "/private/file", Workers: 1, Context: 8192, MaxAttempts: 10, Consent: true, Relays: []string{"https://relay.example", "wss://relay.example", "http://127.0.0.1:8989"}}
	if err := base.validate(); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Config){
		func(c *Config) { c.Consent = false }, func(c *Config) { c.MaxAttempts = 0 }, func(c *Config) { c.Context = 0 }, func(c *Config) { c.Workers = 129 }, func(c *Config) { c.Mode = "confidential" },
		func(c *Config) { c.InputPrice = 500 }, func(c *Config) { c.OutputPrice = 8; c.Credits = "public.db" }, func(c *Config) { c.Manifest = "relative" },
		func(c *Config) { c.Policy = "/private/required.json" }, func(c *Config) { c.Relays = []string{"http://remote.example"} }, func(c *Config) { c.Relays = []string{"https://example", "https://example/"} },
		func(c *Config) { c.Relays = []string{"wss://a:b@example"} }, func(c *Config) { c.Relays = []string{"https://example/path"} },
	} {
		v := base
		change(&v)
		if v.validate() == nil {
			t.Errorf("accepted bad config %+v", v)
		}
	}
	base.Mode = "confidential"
	base.Credits = "/private/credits.db"
	base.InputPrice = 500
	base.Policy = "/private/policy.json"
	base.Socket = "/private/node.sock"
	if base.validate() == nil {
		t.Fatal("protected pricing without recoverable identity")
	}
	base.Credits = ""
	base.InputPrice = 0
	if err := base.validate(); err != nil {
		t.Fatal(err)
	}
}

type mock func(*http.Request) (*http.Response, error)

func (m mock) RoundTrip(r *http.Request) (*http.Response, error) { return m(r) }
func TestDiscoveryOffline(t *testing.T) {
	calls := 0
	tr := mock(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "GET" || r.URL.String() != "http://127.0.0.1:11434/v1/models" {
			t.Fatal("unexpected probe")
		}
		body := `{"data":[{"id":"local"},{"id":"x:cloud"},{"id":"y-cloud"},{"id":"local"}]}`
		status := 200
		if calls == 2 {
			status = 302
		}
		return &http.Response{StatusCode: status, Header: http.Header{"Location": []string{"http://remote.example/"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	for _, bad := range []string{"https://example", "http://127.0.0.1:8000/v1?x", "http://user@127.0.0.1:8000/v1", "http://127.0.0.1:0/v1", "http://127.0.0.1:8000/v1/../admin"} {
		requestModels(t.Context(), bad, tr)
	}
	for _, want := range []bool{true, false} {
		v := requestModels(t.Context(), "http://127.0.0.1:11434/v1", tr)
		if v.Available != want || want && (len(v.Models) != 1 || v.Models[0] != "local") {
			t.Fatal("model list", v)
		}
	}
	if calls != 2 {
		t.Fatal("followed a redirect or probed an invalid host")
	}
	if g := macGPUs(`{"SPDisplaysDataType":[{"sppci_model":"Apple M3"}]}`, true); len(g) != 1 || g[0].Memory != "Unified memory" {
		t.Fatal("Apple GPU")
	}
	h := hardware{Cores: 12, RAM: 65536, GPUs: nvidia("GPU A, 81920, 62000\nGPU B, 20480, 11000")}
	if len(h.GPUs) != 2 || h.suggested() != 2 {
		t.Fatal("expected two workers")
	}
	h.GPUs = h.GPUs[1:]
	if h.suggested() != 1 {
		t.Fatal("oversubscribed device")
	}
}

func TestTerminalStatusAndShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := New(func(ctx context.Context, c Config, send func(Event)) error {
			send(Event{Status: "Failed", Message: "Check the selected manifest."})
			send(Event{Status: "Reconnecting", Message: "Transient cleanup event."})
			return errors.New("private backend detail")
		})
		if !s.launch(Config{Mode: "simulation"}) {
			t.Fatal("launch failed")
		}
		synctest.Wait()
		w := runRequest(s, request(s, "GET", "/state", ""))
		if !strings.Contains(w.Body.String(), "Check the selected manifest.") || strings.Contains(w.Body.String(), "private backend detail") {
			t.Fatal("unexpected failure feedback")
		}
		s.Close()
		var released bool
		s = New(func(ctx context.Context, _ Config, _ func(Event)) error { <-ctx.Done(); released = true; return nil })
		if !s.launch(Config{Mode: "simulation"}) {
			t.Fatal("second launch failed")
		}
		s.Close()
		if !released {
			t.Fatal("close returned before backend cleanup")
		}
	})
}
