package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"weightlink/gen/weightlink/v2/pbconnect"
)

func TestAuditBindingData(t *testing.T) {
	p, r, k, nonce := bindingTestInputs(t)
	b, e := makeBinding(nonce, p, r, k)
	if e != nil {
		t.Fatal(e)
	}
	data, e := expectedData(b, nonce, p)
	if e != nil || len(data) != 64 || !bytes.Equal(data[:32], raw(b.Commitment, 32)) || !bytes.Equal(data[32:], make([]byte, 32)) {
		t.Fatal("wrong report_data")
	}
	if _, e = expectedData(b, sampleHash(), p); e == nil {
		t.Fatal("stale challenge")
	}
	altered := b
	altered.EncryptionKey = sampleHash()
	altered.Commitment = altered.digest()
	if _, e = expectedData(altered, nonce, p); e == nil {
		t.Fatal("session switch")
	}
	r.Simulation = true
	if _, e = makeBinding(nonce, p, r, k); e == nil {
		t.Fatal("simulation was bindable")
	}
	r.Simulation = false
	r.WeightsSha256 = sampleHash()
	if _, e = makeBinding(nonce, p, r, k); e == nil {
		t.Fatal("weights switched")
	}
}
func TestAuditStrictRecords(t *testing.T) {
	p, _, _, _ := bindingTestInputs(t)
	file := filepath.Join(t.TempDir(), "p.json")
	put := func(data []byte) {
		t.Helper()
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := json.Marshal(p)
	for _, prefix := range []string{`{"authority":"ignored",`, `{"Authority":"ignored",`, `{"image_sha256":null,`, `{"unknown":0,`} {
		put(append([]byte(prefix), b[1:]...))
		if _, e := loadPolicy(file); e == nil {
			t.Fatal("ambiguous policy")
		}
	}
	p.Authority = raw64(make([]byte, 32))
	b, _ = json.Marshal(p)
	put(b)
	if _, e := loadPolicy(file); e == nil {
		t.Fatal("weak authority")
	}
	record, _, _ := auditFixture(t, false)
	b, _ = json.Marshal(record)
	for _, prefix := range []string{`{"receipt":{},`, `{"RECEIPT":{},`, `{"endorsement":null,`} {
		v, e := summarize(bytes.NewReader(append([]byte(prefix), b[1:]...)), time.Now().Add(time.Minute), nil)
		if e != nil || v.Invalid != 1 || v.Signed.Calls != 0 {
			t.Fatal("ambiguous ledger row")
		}
	}
}
func TestAuditAdmission(t *testing.T) {
	_, r, _, _ := bindingTestInputs(t)
	for _, args := range [][]string{
		{"ask", "--model", "m", "--provider", r.Provider},
		{"ask", "--model", "m", "--allow-unattested"},
		{"provide", "--model", "m", "--weights-sha256", sampleHash()},
		{"provide", "--test-engine", "--model", "m", "--max-attempts", "0"},
	} {
		err := run(context.Background(), args)
		if err == nil || !strings.Contains(err.Error(), "--") {
			t.Fatal(args, err)
		}
	}
	p := &peer{allowSim: true, onlySim: true}
	if p.eligible(r) {
		t.Fatal("local relay admitted a real provider in simulation-only mode")
	}
	r.Simulation = true
	if !p.eligible(r) {
		t.Fatal("simulation was denied")
	}
}
func TestAuditClientInstance(t *testing.T) {
	site := (&peer{}).site(false, false)
	request := func(handler http.Handler, method, path, id string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://127.0.0.1:8988"+path, nil)
		req.RemoteAddr = "127.0.0.1:1234"
		if id != "" {
			req.Header.Set("X-Weightlink-Instance", id)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	var cfg struct{ Instance string }
	if json.Unmarshal(request(site, "GET", "/config.json", "").Body.Bytes(), &cfg) != nil || raw(cfg.Instance, 16) == nil {
		t.Fatal("missing client instance")
	}
	other := (&peer{}).site(false, false)
	for _, path := range []string{pbconnect.NetworkServiceGenerateProcedure, pbconnect.NetworkServiceListProcedure} {
		if request(other, "POST", path, cfg.Instance).Code != 409 || request(site, "POST", path, "").Code != 409 || request(site, "POST", path, cfg.Instance).Code == 409 {
			t.Fatal("failed instance boundary")
		}
	}
}
