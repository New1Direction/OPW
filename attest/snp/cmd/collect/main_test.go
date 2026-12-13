package main

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/google/go-sev-guest/verify/testdata"
)

func fixture(t *testing.T) ([]byte, string, [32]byte) {
	t.Helper()
	var fields = map[string]string{"model": "synthetic/collector"}
	for _, field := range []string{"authority", "image_sha256", "weights_sha256", "challenge"} {
		pub, _, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		fields[field] = b64(pub)
	}
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	sk, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	fields["provider"] = b64(pub)
	fields["encryption_key"] = b64(sk.PublicKey().Bytes())
	// Independently serialize the provider's v2 field order.
	pack := func(parts ...string) []byte {
		var buf bytes.Buffer
		for _, part := range parts {
			if err := binary.Write(&buf, binary.BigEndian, uint32(len(part))); err != nil {
				t.Fatal(err)
			}
			buf.WriteString(part)
		}
		return buf.Bytes()
	}
	msg := pack("weightlink/2/key-binding", fields["challenge"], fields["authority"], fields["provider"], fields["encryption_key"], fields["model"], fields["image_sha256"], fields["weights_sha256"])
	fields["signature"] = b64(ed25519.Sign(priv, msg))
	h := sha256.Sum256(pack("weightlink/2/attestation-input", b64(msg), fields["signature"]))
	fields["commitment_sha256"] = b64(h[:])
	b, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return b, fields["challenge"], h
}

func TestBinding(t *testing.T) {
	doc, nonce, hash := fixture(t)
	data, e := requestData(doc, nonce)
	if e != nil || !bytes.Equal(data[:32], hash[:]) || !bytes.Equal(data[32:], make([]byte, 32)) {
		t.Fatal("wrong report data", e)
	}
	var b map[string]string
	if e = json.Unmarshal(doc, &b); e != nil {
		t.Fatal(e)
	}
	for k, v := range b {
		b[k] = b64(make([]byte, 32))
		bad, _ := json.Marshal(b)
		if _, e := requestData(bad, nonce); e == nil {
			t.Fatalf("accepted modified %s", k)
		}
		b[k] = v
	}
	if _, e := requestData(doc, b["provider"]); e == nil {
		t.Fatal("accepted a stale challenge")
	}
	for _, bad := range [][]byte{
		append([]byte(`{"model":"duplicate",`), doc[1:]...),
		append(bytes.Clone(doc), doc...), bytes.Replace(doc, []byte(`"provider"`), []byte(`"Provider"`), 1), make([]byte, maxBinding+1),
	} {
		if _, e := requestData(bad, nonce); e == nil {
			t.Fatal("invalid JSON binding accepted")
		}
	}
}

func TestDeviceResponseChecks(t *testing.T) {
	// Structural tests only. Editing the public fixture invalidates its
	// signature. The independent verifier authenticates the original bytes.
	b := bytes.Clone(testdata.AttestationBytes)
	var data [64]byte
	copy(data[:], b[0x50:0x90])
	if validateReply(b, data) == nil {
		t.Fatal("debug policy accepted")
	}
	b[0x0a] &^= 0x08
	if err := validateReply(b, data); err != nil {
		t.Fatal(err)
	}
	if validateReply(b[:len(b)-1], data) == nil {
		t.Fatal("truncated report accepted")
	}
	for _, i := range []int{0, 31, 32, 63} {
		data[i] ^= 1
		if validateReply(b, data) == nil {
			t.Fatal("wrong report data accepted")
		}
		data[i] ^= 1
	}
}

func TestPrivateExclusiveReport(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report")
	if err := save(path, []byte("original")); err != nil {
		t.Fatal(err)
	}
	if save(path, []byte("overwrite")) == nil {
		t.Fatal("replaced existing report")
	}
	info, e := os.Stat(path)
	if e != nil || info.Mode().Perm()&0077 != 0 {
		t.Fatal("public report")
	}
}

func TestUnsupportedPlatformFailsClosed(t *testing.T) {
	if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" {
		t.Skip("offline tests never access hardware")
	}
	doc, nonce, _ := fixture(t)
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "binding"), filepath.Join(dir, "report")
	if e := os.WriteFile(src, doc, 0600); e != nil {
		t.Fatal(e)
	}
	var out bytes.Buffer
	e := run([]string{"--binding", src, "--challenge", nonce, "--report", dst}, &out)
	if !errors.Is(e, unsupported) || out.Len() != 0 {
		t.Fatal("unexpected output on unsupported platform", e)
	}
	if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("report written without device")
	}
}
