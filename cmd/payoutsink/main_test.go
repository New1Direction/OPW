//go:build unix

package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

var testKey = []byte("test-only-local-signing-key-32-bytes")

func sample(n byte) string { return base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{n}, 32)) }
func body(amount uint64) []byte {
	b, _ := json.Marshal(notification{ID: sample(1), Provider: sample(2), Amount: amount})
	return b
}
func signed(id string, b []byte) *http.Request {
	r := httptest.NewRequest("POST", "http://127.0.0.1:9011"+route, bytes.NewReader(b))
	r.RemoteAddr = "127.0.0.1:55555"
	m := hmac.New(sha256.New, testKey)
	m.Write([]byte(id + "\n"))
	m.Write(b)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Idempotency-Key", id)
	r.Header.Set("X-Weightlink-Signature", hex.EncodeToString(m.Sum(nil)))
	return r
}
func request(s *sink, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func testPath(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "sink.db")
}

func TestConcurrentReplayRestartAndClosedJournal(t *testing.T) {
	path := testPath(t)
	db, err := openJournal(path, false)
	if err != nil {
		t.Fatal(err)
	}
	s := &sink{db, testKey}
	ack := `{"id":"` + sample(1) + `"}`
	send := func() {
		w := request(s, signed(sample(1), body(42)))
		if w.Code != 200 || w.Body.String() != ack {
			t.Errorf("bad ACK %d %q", w.Code, w.Body)
		}
	}
	var group sync.WaitGroup
	for range 20 {
		group.Go(send)
	}
	group.Wait()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if w := request(s, signed(sample(1), body(42))); w.Code != 503 {
		t.Fatal("ACK despite closed journal")
	}
	db, err = openJournal(path, false)
	if err != nil {
		t.Fatal(err)
	}
	s.db = db
	send()
	if w := request(s, signed(sample(1), body(43))); w.Code != 409 {
		t.Fatal("changed replay accepted")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = openJournal(path, true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	n, err := summary(db)
	if err != nil || n.Count != 1 || n.Amount != 42 || n.ExternalPayments {
		t.Fatalf("wrong totals %+v %v", n, err)
	}
}

func TestRefuseInvalidNotifications(t *testing.T) {
	db, err := openJournal(testPath(t), false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &sink{db, testKey}
	normal := body(42)
	for _, mutate := range []func(*http.Request){
		func(r *http.Request) { r.Header.Del("X-Weightlink-Signature") },
		func(r *http.Request) { r.Header.Set("X-Weightlink-Signature", strings.Repeat("0", 64)) },
		func(r *http.Request) { r.Header.Add("X-Weightlink-Signature", r.Header.Get("X-Weightlink-Signature")) },
		func(r *http.Request) { r.Header.Add("Idempotency-Key", sample(1)) },
		func(r *http.Request) { r.RemoteAddr = "192.0.2.1:1234" },
		func(r *http.Request) { r.Host = "example.invalid:9011" },
		func(r *http.Request) { r.Header.Set("Origin", "http://127.0.0.1:9011") },
		func(r *http.Request) { r.Method = "GET" },
	} {
		r := signed(sample(1), normal)
		mutate(r)
		if request(s, r).Code < 400 {
			t.Fatal("invalid request accepted")
		}
	}
	bad := bytes.Replace(normal, []byte(sample(2)), []byte("!"), 1)
	for _, r := range []*http.Request{
		signed(sample(3), normal), signed("bad", normal), signed(sample(1), bad),
		signed(sample(1), body(0)), signed(sample(1), append(normal, normal...)),
		signed(sample(1), bytes.Replace(normal, []byte("{"), []byte(`{"micro_usd":999,`), 1)),
		signed(sample(1), bytes.Repeat([]byte("a"), 513)),
	} {
		if request(s, r).Code < 400 {
			t.Fatal("noncanonical notification accepted")
		}
	}
	n, err := summary(db)
	if err != nil || n.Count != 0 {
		t.Fatal("rejected notifications persisted")
	}
}

func TestLocalAccess(t *testing.T) {
	for _, v := range []string{"localhost:9000", ":9011", "0.0.0.0:9011", "[::]:9011", "192.0.2.1:9000"} {
		if loopback(v) {
			t.Fatal("nonliteral or external listener", v)
		}
	}
	if !loopback("[::1]:9011") || !loopback("127.0.0.1:9011") {
		t.Fatal("local host rejected")
	}
	path := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(path, testKey, 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := loadSecret(path); err != nil || !bytes.Equal(got, testKey) {
		t.Fatal("cannot read private key")
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadSecret(path); err == nil {
		t.Fatal("public key file accepted")
	}
}
