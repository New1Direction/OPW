package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"

	pb "weightlink/gen/weightlink/v2"
	"weightlink/protocol"
	"weightlink/wire"
)

// An endorsement is a short-lived decision from a separately operated verifier.
// Weightlink does not parse hardware quotes. A provider's own word is insufficient.
type endorsement struct {
	Provider      string `json:"provider"`
	EncryptionKey string `json:"encryption_key"`
	Model         string `json:"model"`
	Image         string `json:"image_sha256"`
	Weights       string `json:"weights_sha256"`
	Evidence      string `json:"evidence_sha256"`
	From          int64  `json:"from"`
	Until         int64  `json:"until"`
	Signature     string `json:"signature"`
}

func (e endorsement) message() []byte {
	return wire.Frame("weightlink/2/cpu-gpu-approval", e.Provider, e.EncryptionKey, e.Model, e.Image, e.Weights, e.Evidence, strconv.FormatInt(e.From, 10), strconv.FormatInt(e.Until, 10))
}

type policy struct {
	Authority string `json:"authority"`
	Image     string `json:"image_sha256"`
	Weights   string `json:"weights_sha256"`
	Grants    string `json:"grants_file"`
}

func readBounded(path string, dst any) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 1<<20 {
		return errors.New("invalid trust file")
	}
	b, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil || len(b) > 1<<20 || decodeStrict(b, dst) != nil {
		return errors.New("invalid policy, binding or verifier grants")
	}
	return nil
}

func raw(s string, n int) []byte {
	enc := base64.RawURLEncoding.Strict()
	if len(s) != enc.EncodedLen(n) {
		return nil
	}
	b, err := enc.DecodeString(s)
	if err != nil || len(b) != n {
		return nil
	}
	return b
}

func loadPolicy(path string) (*policy, error) {
	if path == "" {
		return nil, nil
	}
	var p policy
	if err := readBounded(path, &p); err != nil {
		return nil, fmt.Errorf("read policy: %w", err)
	}
	if !protocol.ValidSigningKey(p.Authority) || raw(p.Image, 32) == nil || raw(p.Weights, 32) == nil || p.Grants == "" {
		return nil, errors.New("pin a valid verifier public key and workload digests in policy")
	}
	return &p, nil
}

func (p *policy) accepts(e endorsement, id, key, model string, t int64) bool {
	if p == nil || !protocol.ValidSigningKey(p.Authority) || !protocol.ValidSigningKey(id) || p.Authority == id || e.Provider != id || e.EncryptionKey != key || e.Model != model ||
		e.Image != p.Image || e.Weights != p.Weights || e.From < 1 || e.From > t || e.Until <= t || e.Until-e.From > 600 ||
		raw(e.Evidence, 32) == nil || raw(id, 32) == nil || raw(key, 32) == nil || !wire.ValidModel(model) {
		return false
	}
	pk := raw(p.Authority, 32)
	return pk != nil && ed25519.Verify(pk, e.message(), raw(e.Signature, 64))
}

// Read grants on each use to honor revocation and short leases. A renewal
// may appear first, so keep searching for one grant covering both instants.
func (p *policy) covering(o *pb.Registration, now time.Time, finished int64) *endorsement {
	if p == nil || o == nil || o.Simulation || o.WeightsSha256 != p.Weights {
		return nil
	}
	var grants []endorsement
	if readBounded(p.Grants, &grants) != nil || len(grants) > 512 {
		return nil
	}
	for _, e := range grants {
		if e.From <= finished && finished < e.Until && p.accepts(e, o.Provider, o.EncryptionKey, o.Model, now.Unix()) {
			return &e
		}
	}
	return nil
}
func (p *policy) allows(o *pb.Registration, now time.Time) bool {
	return p == nil || p.covering(o, now, now.Unix()) != nil
}
