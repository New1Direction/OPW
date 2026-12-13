// Package protocol implements the Weightlink v2 signed descriptor, HPKE
// request and authenticated streaming response protocol.
package protocol

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"math"
	"strconv"
	"time"

	pb "weightlink/gen/weightlink/v2"
	"weightlink/wire"
)

const (
	Version          = "weightlink/2"
	MaxPrice         = 1_000_000_000_000
	MaxSequence      = math.MaxInt64
	MaxConcurrency   = 128
	MaxContextTokens = 1 << 24
	MaxQueryBytes    = 320 << 10 // plaintext
	MaxFinalBytes    = 608 << 10 // plaintext
	MaxDeltas        = 8192
)

var b64 = base64.RawURLEncoding.Strict()

func raw(s string, n int) []byte {
	if len(s) != b64.EncodedLen(n) {
		return nil
	}
	b, err := b64.DecodeString(s)
	if err != nil || len(b) != n {
		return nil
	}
	return b
}

func decimal[T uint32 | uint64 | int64](n T) string { return strconv.FormatInt(int64(n), 10) }
func bit(v bool) string {
	if v {
		return "1"
	}
	return "0"
}

func digest(fields ...string) string {
	h := sha256.Sum256(wire.Frame(fields...))
	return b64.EncodeToString(h[:])
}

func validKey(k ed25519.PrivateKey) bool {
	return len(k) == ed25519.PrivateKeySize && k.Equal(ed25519.NewKeyFromSeed(k.Seed()))
}

func public(k ed25519.PrivateKey) string { return b64.EncodeToString(k.Public().(ed25519.PublicKey)) }
func signature(k ed25519.PrivateKey, body []byte) string {
	return b64.EncodeToString(ed25519.Sign(k, body))
}

// ValidSigningKey screens a public identity or policy pin before verification.
// Reject noncanonical y coordinates and every point killed by the cofactor.
// This is a prefilter. ed25519.Verify still validates the point and signature.
func ValidSigningKey(id string) bool {
	y := raw(id, ed25519.PublicKeySize)
	if y == nil {
		return false
	}
	y[31] &= 0x7f // The high bit is the sign of x. Either sign is weak.
	// y >= p-1 (p = 2^255-19) includes the order-two point and all
	// noncanonical encodings. Compare in little-endian field order.
	if y[31] == 0x7f && y[0] >= 0xec {
		large := true
		for _, b := range y[1:31] {
			large = large && b == 0xff
		}
		if large {
			return false
		}
	}
	switch b64.EncodeToString(y) {
	case "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", // y = 0
		"AQAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", // y = 1
		"JuiVj8KyJ7BFw_SJ8u-Y8NXfrAXTxjM5sTgCiG1T_AU", // order eight
		"xxdqcD1N2E-6PAt2DRBnDyogU_osOczGTsf9d5KsA3o":
		return false
	}
	return true
}

func authentic(id, sig string, body []byte) bool {
	return ValidSigningKey(id) && ed25519.Verify(raw(id, 32), body, raw(sig, 64))
}

func validFields(r *pb.Registration) bool {
	return r != nil && len(r.ProtoReflect().GetUnknown()) == 0 &&
		len(r.Name) <= 96 && wire.ValidModel(r.Name) && wire.ValidModel(r.Model) &&
		raw(r.EncryptionKey, 32) != nil && raw(r.WeightsSha256, 32) != nil &&
		r.ContextTokens >= 1 && r.ContextTokens <= MaxContextTokens &&
		r.Concurrency >= 1 && r.Concurrency <= MaxConcurrency &&
		r.InputPrice <= MaxPrice && r.OutputPrice <= MaxPrice && r.Sequence >= 1 && r.Sequence <= MaxSequence &&
		r.Expires > 0
}

func registrationBytes(r *pb.Registration) []byte {
	return wire.Frame(Version+"/register", r.Provider, r.Name, r.EncryptionKey, r.Model, r.WeightsSha256,
		decimal(r.ContextTokens), decimal(r.Concurrency), decimal(r.InputPrice), decimal(r.OutputPrice),
		decimal(r.Sequence), decimal(r.Expires), bit(r.Simulation))
}

func SignRegistration(r *pb.Registration, k ed25519.PrivateKey) error {
	if !validKey(k) || !validFields(r) {
		return errors.New("invalid signing key or registration fields")
	}
	r.Provider = public(k)
	r.Signature = signature(k, registrationBytes(r))
	return nil
}

// VerifyRegistration authenticates a provider's claims. Pin its ID and any
// expected model digest independently before trusting an operator.
func VerifyRegistration(r *pb.Registration, now time.Time) error {
	if !validFields(r) || raw(r.Provider, 32) == nil ||
		r.Expires <= now.Unix() || r.Expires > now.Add(330*time.Second).Unix() {
		return errors.New("invalid or expired registration")
	}
	if !authentic(r.Provider, r.Signature, registrationBytes(r)) {
		return errors.New("invalid registration signature")
	}
	return nil
}

func SignJoin(r *pb.Registration, nonce string, k ed25519.PrivateKey) string {
	if r == nil || !validKey(k) || r.Provider != public(k) || raw(r.Signature, 64) == nil || raw(nonce, 16) == nil {
		return ""
	}
	return signature(k, wire.Frame(Version+"/join", r.Signature, nonce))
}

// The relay supplies a fresh single-use challenge on the provider connection.
func VerifyJoin(j *pb.Join, nonce string, now time.Time) error {
	if j == nil || len(j.ProtoReflect().GetUnknown()) != 0 || raw(nonce, 16) == nil {
		return errors.New("invalid join or challenge")
	}
	r := j.Registration
	if err := VerifyRegistration(r, now); err != nil {
		return err
	}
	if !authentic(r.Provider, j.Proof, wire.Frame(Version+"/join", r.Signature, nonce)) {
		return errors.New("invalid join proof")
	}
	return nil
}

// ValidateQuery checks the public envelope. Relays must separately match all
// routing fields and the registration signature to the current registration.
func ValidateQuery(q *pb.Query) error {
	if q == nil || len(q.ProtoReflect().GetUnknown()) != 0 || raw(q.Id, 16) == nil || raw(q.Provider, 32) == nil ||
		raw(q.EncryptionKey, 32) == nil || !wire.ValidModel(q.Model) || raw(q.RegistrationSignature, 64) == nil ||
		len(q.Encapsulated) != 32 || len(q.Ciphertext) <= 16 || len(q.Ciphertext) > MaxQueryBytes+16 {
		return errors.New("invalid query envelope")
	}
	return nil
}
