package main

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"

	pb "weightlink/gen/weightlink/v2"
	"weightlink/protocol"
	"weightlink/wire"
)

// A binding is input for an independent hardware attester. It is deliberately
// not an endorsement. A normal software worker can also produce a binding.
type binding struct {
	Challenge     string `json:"challenge"`
	Authority     string `json:"authority"`
	Provider      string `json:"provider"`
	EncryptionKey string `json:"encryption_key"`
	Model         string `json:"model"`
	Image         string `json:"image_sha256"`
	Weights       string `json:"weights_sha256"`
	Signature     string `json:"signature"`
	Commitment    string `json:"commitment_sha256"`
}

func (b binding) message() []byte {
	return wire.Frame(wire.Version+"/key-binding", b.Challenge, b.Authority,
		b.Provider, b.EncryptionKey, b.Model, b.Image, b.Weights)
}

func (b binding) digest() string {
	h := sha256.Sum256(wire.Frame(wire.Version+"/attestation-input", base64.RawURLEncoding.EncodeToString(b.message()), b.Signature))
	return base64.RawURLEncoding.EncodeToString(h[:])
}

// The caller supplies only a fresh nonce. Keys, model name and both policy
// pins are always taken from this process, never from an incoming request.
func makeBinding(nonce string, p *policy, o *pb.Registration, key ed25519.PrivateKey) (binding, error) {
	if raw(nonce, 32) == nil || p == nil || o == nil || o.Simulation || o.WeightsSha256 != p.Weights || len(key) != ed25519.PrivateKeySize || p.Authority == o.Provider {
		return binding{}, errors.New("invalid challenge or policy")
	}
	b := binding{Challenge: nonce, Authority: p.Authority, Provider: o.Provider,
		EncryptionKey: o.EncryptionKey, Model: o.Model, Image: p.Image, Weights: p.Weights}
	b.Signature = base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, b.message()))
	b.Commitment = b.digest()
	return b, b.check(nonce, p)
}

func (b binding) check(nonce string, p *policy) error {
	pk := raw(b.Provider, 32)
	if p == nil || !protocol.ValidSigningKey(b.Provider) || !protocol.ValidSigningKey(b.Authority) || b.Authority != p.Authority || b.Image != p.Image || b.Weights != p.Weights ||
		raw(nonce, 32) == nil || b.Challenge != nonce || pk == nil || b.Provider == b.Authority ||
		raw(b.EncryptionKey, 32) == nil || !wire.ValidModel(b.Model) ||
		!ed25519.Verify(pk, b.message(), raw(b.Signature, 64)) || b.Commitment != b.digest() {
		return errors.New("invalid binding for this nonce or policy")
	}
	return nil
}

// Private same-user Unix socket. One fixed-size challenge and one JSON line
// per connection. Sequential and bounded to avoid spawning arbitrary workers.
func answerBinding(c net.Conn, p *policy, o *pb.Registration, key ed25519.PrivateKey) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	var input [44]byte
	if _, err := io.ReadFull(c, input[:]); err != nil || input[43] != '\n' {
		return
	}
	b, err := makeBinding(string(input[:43]), p, o, key)
	if err == nil {
		json.NewEncoder(c).Encode(b)
	}
}

func privateSocketPath(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return errors.New("use an absolute socket path")
	}
	d, err := os.Lstat(filepath.Dir(path))
	if err != nil || !d.IsDir() || !owned(d) || d.Mode().Perm()&0077 != 0 {
		return errors.New("binding socket requires a private parent directory (0700)")
	}
	return nil
}

func listenBinding(path string, p *policy, o *pb.Registration, key ed25519.PrivateKey) (net.Listener, error) {
	if err := privateSocketPath(path); err != nil {
		return nil, err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(path, 0600); err != nil {
		l.Close()
		return nil, err
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			answerBinding(c, p, o, key)
		}
	}()
	return l, nil
}

func fetchBinding(c net.Conn, nonce string, p *policy) (binding, error) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(c, nonce+"\n"); err != nil {
		return binding{}, err
	}
	buf, err := bufio.NewReaderSize(c, 4096).ReadSlice('\n')
	if err != nil {
		return binding{}, errors.New("missing or oversized binding")
	}
	var b binding
	dec := json.NewDecoder(bytes.NewReader(buf))
	dec.DisallowUnknownFields()
	if dec.Decode(&b) != nil || dec.Decode(new(any)) != io.EOF {
		return binding{}, errors.New("invalid binding response")
	}
	return b, b.check(nonce, p)
}

func bindingCommand(args []string) error {
	f := flag.NewFlagSet("weightlink binding", flag.ContinueOnError)
	socket := f.String("socket", "", "private provider socket inside the guest")
	challenge := f.String("challenge", "", "fresh 32-byte external verifier nonce, unpadded base64url")
	path := f.String("policy", "", "independently pinned verifier and workload policy")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || *path == "" || raw(*challenge, 32) == nil {
		return errors.New("provide --socket, --policy and a fresh --challenge")
	}
	p, err := loadPolicy(*path)
	if err != nil {
		return err
	}
	if err = privateSocketPath(*socket); err != nil {
		return err
	}
	c, err := net.DialTimeout("unix", *socket, 3*time.Second)
	if err != nil {
		return err
	}
	b, err := fetchBinding(c, *challenge, p)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(b)
}

// expectedData is the Weightlink profile for a CPU quote's 64-byte REPORT_DATA.
// The verifier supplies the fresh challenge and local workload policy. Quoted
// data must be compared in full, including the all-zero trailing bytes.
func expectedData(b binding, challenge string, p *policy) ([]byte, error) {
	if err := b.check(challenge, p); err != nil {
		return nil, err
	}
	out := make([]byte, 64)
	copy(out, raw(b.Commitment, 32))
	return out, nil
}

func verifyBindingCommand(args []string) error {
	f := flag.NewFlagSet("verify-binding", flag.ContinueOnError)
	file := f.String("binding", "", "signed challenge response JSON from the guest")
	path := f.String("policy", "", "independent verifier-side policy")
	challenge := f.String("challenge", "", "fresh verifier-issued nonce, unpadded base64url")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || *file == "" || *path == "" || raw(*challenge, 32) == nil {
		return errors.New("supply --binding --policy and an independent --challenge")
	}
	p, err := loadPolicy(*path)
	if err != nil {
		return err
	}
	var b binding
	if err = readBounded(*file, &b); err != nil {
		return err
	}
	data, err := expectedData(b, *challenge, p)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{
		"expected_report_data": base64.RawURLEncoding.EncodeToString(data),
		"commitment_sha256":    b.Commitment, "provider": b.Provider, "encryption_key": b.EncryptionKey, "model": b.Model,
		"binding_signature_verified": true, "hardware_verified": false,
	})
}
