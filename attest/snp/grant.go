package main

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/google/go-sev-guest/kds"
	spb "github.com/google/go-sev-guest/proto/sevsnp"
)

const lifetime = 120

var (
	errPolicy  = errors.New("invalid or expired verifier policy")
	errBinding = errors.New("invalid challenge, pin or provider binding")
	errState   = errors.New("missing, expired, consumed or invalid private challenge state")
	errCRL     = errors.New("invalid, expired or revoked AMD certificate chain")
)

func enc(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }
func rawURL(s string) ([]byte, error) {
	b, err := base64.RawURLEncoding.Strict().DecodeString(s)
	if err != nil || enc(b) != s {
		return nil, errJSON
	}
	return b, nil
}
func digest(b []byte) string { v := sha256.Sum256(b); return enc(v[:]) }
func nonzero(s string, n int) bool {
	b, e := pin(s, n)
	return e == nil && !bytes.Equal(b, make([]byte, n))
}

type verifierPolicy struct {
	Authority   string     `json:"authority"`
	Image       string     `json:"image_sha256"`
	Weights     string     `json:"weights_sha256"`
	Model       string     `json:"model"`
	Measurement string     `json:"snp_measurement"`
	Chip        string     `json:"chip_id_sha256"`
	Minimum     string     `json:"minimum_tcb"`
	CRL         string     `json:"amd_crl_sha256"`
	JWK         signingJWK `json:"nras_signing_jwk"`
	GPUs        []gpuPin   `json:"gpus"`
	Until       int64      `json:"valid_until"`
}

func (p verifierPolicy) minimum() (kds.TCBParts, error) {
	n, err := strconv.ParseUint(p.Minimum, 16, 64)
	t := kds.DecomposeTCBVersion(kds.TCBVersion(n))
	_, invalid := kds.ComposeTCBParts(t)
	if err != nil || invalid != nil || fmt.Sprintf("%016x", n) != p.Minimum || t.SnpSpl == 0 || t.UcodeSpl == 0 || t.BlSpl == 0 {
		return t, errPolicy
	}
	return t, nil
}

func (p verifierPolicy) valid(now int64) error {
	_, err := p.minimum()
	_, bad := p.JWK.key()
	if err != nil || bad != nil || !ValidSigningKey(p.Authority) || !ValidModel(p.Model) || !nonzero(p.Measurement, 48) || !nonzero(p.Image, 32) || !nonzero(p.Weights, 32) || !nonzero(p.Chip, 32) || !nonzero(p.CRL, 32) || p.Until <= now || len(p.GPUs) < 1 || len(p.GPUs) > 16 {
		return errPolicy
	}
	seen := map[string]bool{}
	for _, gpu := range p.GPUs {
		if seen[gpu.UEID] || !ValidModel(gpu.UEID) || !ValidModel(gpu.Model) || !ValidModel(gpu.Driver) || !ValidModel(gpu.VBIOS) {
			return errPolicy
		}
		seen[gpu.UEID] = true
	}
	return nil
}

type signedBinding struct {
	Challenge  string `json:"challenge"`
	Authority  string `json:"authority"`
	Provider   string `json:"provider"`
	Encryption string `json:"encryption_key"`
	Model      string `json:"model"`
	Image      string `json:"image_sha256"`
	Weights    string `json:"weights_sha256"`
	Signature  string `json:"signature"`
	Commitment string `json:"commitment_sha256"`
}

func (b signedBinding) message() []byte {
	return Frame("weightlink/2/key-binding", b.Challenge, b.Authority, b.Provider, b.Encryption, b.Model, b.Image, b.Weights)
}
func (b signedBinding) expected() string {
	return digest(Frame("weightlink/2/attestation-input", enc(b.message()), b.Signature))
}
func (b signedBinding) check(p verifierPolicy) ([]byte, error) {
	pub, _ := pin(b.Provider, 32)
	sig, _ := pin(b.Signature, 64)
	if !ValidSigningKey(b.Provider) || b.Provider == p.Authority || b.Authority != p.Authority || b.Model != p.Model || b.Image != p.Image || b.Weights != p.Weights || !nonzero(b.Challenge, 32) || !ed25519.Verify(pub, b.message(), sig) || b.Commitment != b.expected() {
		return nil, errBinding
	}
	ek, _ := pin(b.Encryption, 32)
	x, err := ecdh.X25519().NewPublicKey(ek)
	if err != nil || ek[31]&128 != 0 {
		return nil, errBinding
	}
	test, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	if _, err = test.ECDH(x); err != nil {
		return nil, errBinding
	}
	return pin(b.Commitment, 32)
}

// This profile requires a full, independently pinned ARK-issued product CRL.
// The product CRL covers the ASK. VCEK supersession also requires TCB floors.
func checkCRL(raw []byte, ark, ask *x509.Certificate, now time.Time) (int64, error) {
	crl, err := x509.ParseRevocationList(raw)
	if err != nil || !bytes.Equal(crl.Raw, raw) || !bytes.Equal(crl.RawIssuer, ark.RawSubject) || crl.CheckSignatureFrom(ark) != nil || crl.ThisUpdate.After(now) || !now.Before(crl.NextUpdate) {
		return 0, errCRL
	}
	for _, ext := range crl.Extensions {
		if ext.Critical || ext.Id.String() == "2.5.29.27" || ext.Id.String() == "2.5.29.28" {
			return 0, errCRL
		}
	}
	for _, r := range crl.RevokedCertificateEntries {
		if r.SerialNumber.Cmp(ask.SerialNumber) == 0 || r.SerialNumber.Cmp(ark.SerialNumber) == 0 {
			return 0, errCRL
		}
	}
	return crl.NextUpdate.Unix(), nil
}

func platform(a *spb.Attestation, crl []byte, p verifierPolicy, now time.Time) (int64, error) {
	minimum, err := p.minimum()
	r := a.Report
	if err != nil || digest(r.ChipId) != p.Chip || digest(crl) != p.CRL {
		return 0, errPolicy
	}
	for _, t := range []uint64{r.LaunchTcb, r.ReportedTcb, r.CurrentTcb, r.CommittedTcb} {
		if !kds.TCBPartsLE(minimum, kds.DecomposeTCBVersion(kds.TCBVersion(t))) {
			return 0, errors.New("SNP TCB below required baseline")
		}
	}
	chain := a.CertificateChain
	ark, e1 := x509.ParseCertificate(chain.ArkCert)
	ask, e2 := x509.ParseCertificate(chain.AskCert)
	vcek, e3 := x509.ParseCertificate(chain.VcekCert)
	if e1 != nil || e2 != nil || e3 != nil {
		return 0, errCRL
	}
	end, err := checkCRL(crl, ark, ask, now)
	if err != nil {
		return 0, err
	}
	return min(end, vcek.NotAfter.Unix(), ask.NotAfter.Unix(), ark.NotAfter.Unix()), nil
}

type challengeState struct {
	Challenge string `json:"challenge"`
	Policy    string `json:"policy_sha256"`
	Issued    int64  `json:"issued"`
}

func private(path string, dir bool) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.Mode().Perm()&0077 == 0 && (dir && fi.IsDir() || !dir && fi.Mode().IsRegular())
}

func newChallenge(state, policyHash string, now int64) (string, error) {
	if !private(state, true) {
		return "", errState
	}
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	n := enc(random[:])
	f, err := os.OpenFile(filepath.Join(state, n), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", errState
	}
	err = json.NewEncoder(f).Encode(challengeState{n, policyHash, now})
	if err == nil {
		err = f.Sync()
	}
	if f.Close() != nil || err != nil {
		return "", errState
	}
	return n, nil
}

func outstanding(state, challenge, policyHash string, now int64) (challengeState, error) {
	var s challengeState
	if !private(state, true) || !nonzero(challenge, 32) {
		return s, errState
	}
	path := filepath.Join(state, challenge)
	if !private(path, false) {
		return s, errState
	}
	raw, err := readFile(path, 1024)
	if err != nil || decode(raw, &s) != nil || s.Challenge != challenge || s.Policy != policyHash || s.Issued > now || s.Issued <= now-lifetime {
		return s, errState
	}
	return s, nil
}

// Reserve the nonce with an exclusive create before deleting the original.
// Keep the marker for at least the entire nonce lifetime, including across
// crashes. A concurrent verifier that has already read the nonce must lose.
func consume(state, challenge string) error {
	if !nonzero(challenge, 32) || !private(state, true) {
		return errState
	}
	dir, err := os.Open(state)
	if err != nil {
		return errState
	}
	defer dir.Close()
	path := filepath.Join(state, challenge)
	if !private(path, false) {
		return errState
	}
	marker, err := os.OpenFile(path+".spent", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return errState
	}
	if marker.Close() != nil || dir.Sync() != nil || os.Remove(path) != nil || dir.Sync() != nil {
		return errState
	}
	return nil
}

type grant struct {
	Provider   string `json:"provider"`
	Encryption string `json:"encryption_key"`
	Model      string `json:"model"`
	Image      string `json:"image_sha256"`
	Weights    string `json:"weights_sha256"`
	Evidence   string `json:"evidence_sha256"`
	From       int64  `json:"from"`
	Until      int64  `json:"until"`
	Signature  string `json:"signature"`
}

func signGrant(b signedBinding, evidence string, from, until int64, key ed25519.PrivateKey) (grant, error) {
	if from <= 0 || until <= from || until-from > lifetime || enc(key.Public().(ed25519.PublicKey)) != b.Authority {
		return grant{}, errors.New("expired evidence or unexpected authority")
	}
	g := grant{b.Provider, b.Encryption, b.Model, b.Image, b.Weights, evidence, from, until, ""}
	msg := Frame("weightlink/2/cpu-gpu-approval", g.Provider, g.Encryption, g.Model, g.Image, g.Weights, g.Evidence, strconv.FormatInt(from, 10), strconv.FormatInt(until, 10))
	g.Signature = enc(ed25519.Sign(key, msg))
	return g, nil
}

func joint(args []string, w io.Writer) error {
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	state := f.String("state", "", "private verifier nonce directory")
	policyPath := f.String("policy", "", "local verifier policy")
	var seed, bind, report, chain, crl, eat string
	if args[0] == "issue" {
		f.StringVar(&seed, "seed", "", "private raw Ed25519 authority seed file")
		f.StringVar(&bind, "binding", "", "signed provider binding JSON")
		f.StringVar(&report, "report", "", "raw SNP report")
		f.StringVar(&chain, "chain", "", "VCEK, ASK, ARK PEM chain")
		f.StringVar(&crl, "crl", "", "current full AMD product CRL in DER")
		f.StringVar(&eat, "eat", "", "NRAS 3.0 detached GPU EAT JSON")
	}
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if f.NArg() != 0 || !private(*state, true) {
		return errState
	}
	policyData, err := readFile(*policyPath, 64<<10)
	now := time.Now()
	var p verifierPolicy
	if err != nil || decode(policyData, &p) != nil || p.valid(now.Unix()) != nil {
		return errPolicy
	}
	ph := digest(policyData)
	if args[0] == "challenge" {
		n, err := newChallenge(*state, ph, now.Unix())
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(w, n)
		return err
	}
	bindingData, err := readFile(bind, 8192)
	var b signedBinding
	if err != nil || decode(bindingData, &b) != nil {
		return errBinding
	}
	commitment, err := b.check(p)
	if err != nil {
		return err
	}
	s, err := outstanding(*state, b.Challenge, ph, now.Unix())
	if err != nil {
		return err
	}
	rep, e1 := readFile(report, 1184)
	bundle, e2 := readFile(chain, maxChain)
	list, e3 := readFile(crl, 2<<20)
	token, e4 := readFile(eat, 1<<20)
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil {
		return errors.New("missing or oversized joint evidence")
	}
	a, err := authenticate(rep, bundle, now)
	if err != nil {
		return err
	}
	measurement, _ := pin(p.Measurement, 48)
	if err = checkPolicy(a, commitment, measurement); err != nil {
		return err
	}
	cpuUntil, err := platform(a, list, p, now)
	if err != nil {
		return err
	}
	gpuUntil, err := verifyEAT(token, commitment, p, s.Issued, now.Unix())
	if err != nil {
		return err
	}
	if !private(seed, false) {
		return errors.New("expected private verifier seed")
	}
	secret, err := readFile(seed, 32)
	if err != nil || len(secret) != 32 || bytes.Equal(secret, make([]byte, 32)) {
		return errors.New("invalid verifier seed")
	}
	defer clear(secret)
	key := ed25519.NewKeyFromSeed(secret)
	defer clear(key)
	if enc(key.Public().(ed25519.PublicKey)) != p.Authority {
		return errPolicy
	}
	evidence := digest(Frame("weightlink/2/snp-nras-evidence", ph, digest(bindingData), digest(rep), digest(bundle), digest(list), digest(token)))
	if err = consume(*state, b.Challenge); err != nil {
		return err
	}
	at := time.Now().Unix()
	if at < now.Unix() || at >= s.Issued+lifetime {
		return errState
	}
	g, err := signGrant(b, evidence, at, min(at+lifetime, p.Until, cpuUntil, gpuUntil), key)
	if err != nil {
		return err
	}
	return json.NewEncoder(w).Encode([]grant{g})
}
