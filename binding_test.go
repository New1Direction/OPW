package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"encoding/base64"
	pb "weightlink/gen/weightlink/v2"
)

func raw64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }
func sampleHash() string    { b := make([]byte, 32); rand.Read(b); return raw64(b) }
func bindingTestInputs(t *testing.T) (*policy, *pb.Registration, ed25519.PrivateKey, string) {
	t.Helper()
	key, err := loadKey("")
	if err != nil {
		t.Fatal(err)
	}
	o := &pb.Registration{Provider: raw64(key.Public().(ed25519.PublicKey)), Model: "org/test", EncryptionKey: sampleHash(), WeightsSha256: sampleHash()}
	p := &policy{Authority: sampleHash(), Image: sampleHash(), Weights: o.WeightsSha256, Grants: filepath.Join(t.TempDir(), "grants.json")}
	nonce := make([]byte, 32)
	rand.Read(nonce)
	return p, o, key, raw64(nonce)
}

func TestProviderBinding(t *testing.T) {
	p, o, key, nonce := bindingTestInputs(t)
	server, client := net.Pipe()
	go answerBinding(server, p, o, key)
	b, err := fetchBinding(client, nonce, p)
	if err != nil {
		t.Fatal(err)
	}
	if b.Provider != o.Provider || b.EncryptionKey != o.EncryptionKey || b.Model != o.Model || b.check(nonce, p) != nil {
		t.Fatal("binding does not identify the serving worker")
	}
	if _, err = makeBinding("not a nonce", p, o, key); err == nil {
		t.Fatal("accepted malformed nonce")
	}
	if b.check(p.Weights, p) == nil {
		t.Fatal("accepted a binding from an earlier challenge")
	}
	for name, edit := range map[string]func(*binding){
		"key":       func(v *binding) { v.Provider = p.Image },
		"session":   func(v *binding) { v.EncryptionKey = p.Image },
		"model":     func(v *binding) { v.Model = "another/model" },
		"signature": func(v *binding) { v.Signature = "invalid" },
		"authority": func(v *binding) { v.Authority = p.Weights },
		"image":     func(v *binding) { v.Image = p.Weights },
		"weights":   func(v *binding) { v.Weights = p.Image },
		"nonce":     func(v *binding) { v.Challenge = p.Image },
	} {
		bad := b
		edit(&bad)
		bad.Commitment = bad.digest()
		if bad.check(nonce, p) == nil {
			t.Errorf("accepted modified %s", name)
		}
	}
	bad := b
	bad.Commitment = p.Image
	if bad.check(nonce, p) == nil {
		t.Error("accepted wrong digest")
	}
	changed := *p
	changed.Weights = p.Image
	if b.check(nonce, &changed) == nil {
		t.Error("ignored verifier's policy")
	}
	// A binding is never a grant. No decision should exist before verification.
	encoded, _ := json.Marshal([]binding{b})
	if err := os.WriteFile(p.Grants, encoded, 0600); err != nil {
		t.Fatal(err)
	}
	if p.allows(o, time.Now()) {
		t.Fatal("a binding was used as approval")
	}
}

func TestBindingSetup(t *testing.T) {
	p, _, _, nonce := bindingTestInputs(t)
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "policy.json")
	data, _ := json.Marshal(p)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"provide", "--model", "test", "--binding-socket", filepath.Join(dir, "agent.sock")},
		{"provide", "--model", "test", "--policy", path, "--sim"},
		{"provide", "--model", "test", "--policy", path, "--test-engine"},
		{"provide", "--model", "test", "--policy", path, "--weights-sha256", p.Weights, "--key", "reused.seed"},
		{"provide", "--sim", "--test-engine"},
		{"client", "--api"},
		{"ask", "--model", "test"},
		{"binding", "--challenge", nonce, "--socket", "relative"},
		{"client", "--ledger", "without-api"},
		{"provide", "--model", "test", "--policy", ""},
		{"provide", "--model", "test", "--binding-socket", ""},
		{"client", "--provider", "  "},
		{"ask", "--ledger", ""},
	} {
		if err := run(context.Background(), args); err == nil {
			t.Fatal("accepted unsafe settings", args)
		}
	}
	if privateSocketPath(filepath.Join(dir, "key.sock")) != nil {
		t.Fatal("private socket refused")
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if privateSocketPath(filepath.Join(dir, "key.sock")) == nil || privateSocketPath("relative.sock") == nil {
		t.Fatal("accepted exposed socket")
	}
}

// Opt in on hosts where local Unix sockets are available.
func TestBindingUnixSocket(t *testing.T) {
	if os.Getenv("WEIGHTLINK_TEST_SOCKET") != "1" {
		t.Skip("set WEIGHTLINK_TEST_SOCKET=1 for Unix socket integration")
	}
	p, o, key, nonce := bindingTestInputs(t)
	dir, err := os.MkdirTemp("", "wl-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(dir)
	path := filepath.Join(dir, "wl.sock")
	l, err := listenBinding(path, p, o, key)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	info, err := os.Lstat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("expected private socket", err)
	}
	for _, n := range []string{nonce, p.Image} {
		c, err := net.DialTimeout("unix", path, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		b, err := fetchBinding(c, n, p)
		if err != nil || b.EncryptionKey != o.EncryptionKey {
			t.Fatal("wrong binding", err)
		}
	}
}
