package main

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-sev-guest/abi"
	"github.com/google/go-sev-guest/kds"
	sevtest "github.com/google/go-sev-guest/testing"
	"github.com/google/go-sev-guest/validate"
	"github.com/google/go-sev-guest/verify/trust"
)

// All signing material in this file is synthetic and test-only.
func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	return b
}

func testGPU(t *testing.T) (*ecdsa.PrivateKey, verifierPolicy) {
	t.Helper()
	sk, e := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	return sk, verifierPolicy{
		JWK:  signingJWK{"fixture-key", "EC", "P-384", "ES384", enc(sk.X.FillBytes(make([]byte, 48))), enc(sk.Y.FillBytes(make([]byte, 48)))},
		GPUs: []gpuPin{{"fixture", "test GPU", "test driver", "test firmware"}},
	}
}

func testEAT(t *testing.T, key *ecdsa.PrivateKey, commitment []byte, now int64, mode string) []byte {
	t.Helper()
	jwt := func(c claims, device bool) string {
		h := claims{"alg": "ES384", "kid": "fixture-key"}
		if device && mode == "header" {
			h["jku"] = "https://fixture.invalid"
		}
		if mode == "algorithm" {
			h["alg"] = "none"
		}
		if mode == "kid" {
			h["kid"] = "unexpected"
		}
		stem := enc(mustJSON(t, h)) + "." + enc(mustJSON(t, c))
		hash := sha512.Sum384([]byte(stem))
		r, s, e := ecdsa.Sign(rand.Reader, key, hash[:])
		if e != nil {
			t.Fatal(e)
		}
		sig := append(r.FillBytes(make([]byte, 48)), s.FillBytes(make([]byte, 48))...)
		if device && mode == "leaf signature" || !device && mode == "top signature" {
			sig[0] ^= 1
		}
		return stem + "." + enc(sig)
	}
	common := func(id string) claims {
		return claims{
			"iss": "https://nras.attestation.nvidia.com", "eat_nonce": hex.EncodeToString(commitment), "jti": id, "iat": now, "nbf": now, "exp": now + 1800,
		}
	}
	gpu := common("gpu")
	gpu["ueid"] = "fixture"
	gpu["hwmodel"] = "test GPU"
	gpu["oemid"] = "5703"
	gpu["dbgstat"] = "disabled"
	gpu["secboot"] = true
	gpu["x-nvidia-gpu-driver-version"] = "test driver"
	gpu["x-nvidia-gpu-vbios-version"] = "test firmware"
	gpu["measres"] = "success"
	for _, c := range []string{"arch-check", "attestation-report-signature-verified", "attestation-report-parsed", "attestation-report-nonce-match", "attestation-report-cert-chain-fwid-match", "vbios-index-no-conflict"} {
		gpu["x-nvidia-gpu-"+c] = true
	}
	for _, part := range []string{"driver-rim", "vbios-rim", "attestation-report"} {
		prefix := "x-nvidia-gpu-" + part + "-"
		if part != "attestation-report" {
			for _, c := range []string{"fetched", "schema-validated", "signature-verified", "version-match", "measurements-available"} {
				gpu[prefix+c] = true
			}
		}
		gpu[prefix+"cert-chain"] = claims{"x-nvidia-cert-expiration-date": time.Unix(now+7200, 0).UTC().Format(time.RFC3339), "x-nvidia-cert-status": "valid", "x-nvidia-cert-ocsp-status": "good", "x-nvidia-cert-revocation-reason": nil}
	}
	top := common("overall")
	top["x-nvidia-overall-att-result"] = true
	top["sub"] = "NVIDIA-PLATFORM-ATTESTATION"
	top["x-nvidia-ver"] = "3.0"
	switch mode {
	case "gpu nonce":
		gpu["eat_nonce"] = "other"
	case "stale":
		gpu["iat"] = now - 300
	case "expired":
		top["exp"] = now
	case "future":
		gpu["nbf"] = now + 1
	case "overall":
		top["x-nvidia-overall-att-result"] = false
	case "issuer":
		gpu["iss"] = "https://untrusted.invalid"
	case "identity":
		gpu["ueid"] = "other"
	case "debug":
		gpu["dbgstat"] = "enabled"
	case "fail":
		gpu["measres"] = "fail"
	case "revoked":
		gpu["x-nvidia-gpu-driver-rim-cert-chain"].(claims)["x-nvidia-cert-ocsp-status"] = "revoked"
	case "missing":
		delete(gpu, "x-nvidia-gpu-attestation-report-nonce-match")
	}
	device := jwt(gpu, true)
	d := sha256.Sum256([]byte(device))
	if mode == "digest" {
		d[0] ^= 1
	}
	top["submods"] = claims{"GPU-0": []any{"DIGEST", []any{"SHA-256", hex.EncodeToString(d[:])}}}
	devices := claims{"GPU-0": device}
	if mode == "extra" {
		devices["GPU-1"] = device
	}
	return mustJSON(t, []any{[]string{"JWT", jwt(top, false)}, devices})
}

func TestDetachedEAT(t *testing.T) {
	key, p := testGPU(t)
	c := bytes.Repeat([]byte{42}, 32)
	now := time.Now().Unix()
	valid := testEAT(t, key, c, now, "")
	if end, e := verifyEAT(valid, c, p, now-1, now); e != nil || end != now+1800 {
		t.Fatalf("fixture: %d %v", end, e)
	}
	_, other := testGPU(t)
	if _, e := verifyEAT(valid, c, other, now-1, now); e == nil {
		t.Fatal("accepted unpinned key")
	}
	if _, e := verifyEAT(valid, make([]byte, 32), p, now-1, now); e == nil {
		t.Fatal("accepted a prior challenge")
	}
	for _, mode := range []string{"leaf signature", "top signature", "header", "kid", "algorithm", "wrong nonce", "gpu nonce", "stale", "expired", "future", "overall", "issuer", "identity", "debug", "fail", "revoked", "missing", "digest", "extra"} {
		t.Run(mode, func(t *testing.T) {
			token := testEAT(t, key, c, now, mode)
			if mode == "wrong nonce" {
				token = testEAT(t, key, make([]byte, 32), now, "")
			}
			if _, e := verifyEAT(token, c, p, now-1, now); e == nil {
				t.Fatal("accepted invalid EAT")
			}
		})
	}
}

func TestOneUseChallenge(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	n, err := newChallenge(dir, "policy", 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []struct {
		policy string
		now    int64
	}{{"other", 101}, {"policy", 99}, {"policy", 220}} {
		if _, e := outstanding(dir, n, bad.policy, bad.now); e == nil {
			t.Fatal("unexpected challenge accepted")
		}
	}
	var successes atomic.Int32
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			if consume(dir, n) == nil {
				successes.Add(1)
			}
		})
	}
	wg.Wait()
	if successes.Load() != 1 {
		t.Fatalf("consumed %d times", successes.Load())
	}
}

func TestIssueSyntheticJointGrant(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	creation := now.Add(-24 * time.Hour)
	builder := sevtest.AmdSignerBuilder{ProductName: "Milan-B0", CSPID: "test",
		ArkCreationTime: creation, AskCreationTime: creation, AsvkCreationTime: creation, VcekCreationTime: creation, VlekCreationTime: creation,
		TCB: 0x4405000000000002, HWID: [64]byte{1, 2, 3},
	}
	builder.VcekCustom.Extensions = sevtest.CustomExtensions(kds.DecomposeTCBVersion(builder.TCB), builder.HWID[:], builder.CSPID, builder.ProductName)
	fake, err := builder.TestOnlyCertChain()
	if err != nil {
		t.Fatal(err)
	}
	var bundle bytes.Buffer
	for _, cert := range []*x509.Certificate{fake.Vcek, fake.Ask, fake.Ark} {
		if err = pem.Encode(&bundle, &pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}); err != nil {
			t.Fatal(err)
		}
	}
	crl := func(end time.Time, revoked bool) []byte {
		list := &x509.RevocationList{Number: big.NewInt(3), ThisUpdate: now.Add(-time.Hour), NextUpdate: end}
		if revoked {
			list.RevokedCertificateEntries = []x509.RevocationListEntry{{SerialNumber: fake.Ask.SerialNumber, RevocationTime: now.Add(-time.Hour)}}
		}
		der, err := x509.CreateRevocationList(rand.Reader, list, fake.Ark, fake.Keys.Ark)
		if err != nil {
			t.Fatal(err)
		}
		return der
	}
	validCRL := crl(now.Add(time.Hour), false)
	for _, bad := range [][]byte{crl(now, true), crl(now, false), crl(now.Add(time.Hour), true), append(bytes.Clone(validCRL), 0)} {
		if _, err = checkCRL(bad, fake.Ark, fake.Ask, now); err == nil {
			t.Fatal("accepted invalid CRL")
		}
	}

	gpu, p := testGPU(t)
	pub, authority, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p.Authority = enc(pub)
	p.Model = "synthetic/test"
	p.Image = digest([]byte("image"))
	p.Weights = digest([]byte("weights"))
	r := genuine(t).Report
	p.Measurement = enc(r.Measurement)
	p.Chip = digest(fake.HWID[:])
	p.Minimum = "4405000000000002"
	p.CRL = digest(validCRL)
	p.Until = now.Unix() + 600
	dir := t.TempDir()
	if err = os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name string, data []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	args := []string{"challenge", "--state", dir, "--policy", write("policy", mustJSON(t, p))}
	var out bytes.Buffer
	if err = joint(args, &out); err != nil {
		t.Fatal(err)
	}
	id, provider, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	b := signedBinding{Challenge: strings.TrimSpace(out.String()), Authority: p.Authority, Provider: enc(id), Encryption: enc(sess.PublicKey().Bytes()), Model: p.Model, Image: p.Image, Weights: p.Weights}
	b.Signature = enc(ed25519.Sign(provider, b.message()))
	b.Commitment = b.expected()
	commitment, e := b.check(p)
	if e != nil {
		t.Fatal(e)
	}
	other := b
	other.Encryption = enc(make([]byte, 32))
	other.Commitment = other.expected()
	if _, e = other.check(p); e == nil {
		t.Fatal("accepted substituted session key")
	}
	r.Policy = abi.SnpPolicyToBytes(abi.SnpPolicy{SMT: true})
	r.ReportData = append(bytes.Clone(commitment), make([]byte, 32)...)
	r.ChipId = fake.HWID[:]
	r.ReportedTcb = uint64(fake.TCB)
	r.CurrentTcb = r.ReportedTcb
	r.CommittedTcb = r.ReportedTcb
	r.LaunchTcb = r.ReportedTcb
	rep, e := abi.ReportToAbiBytes(r)
	if e != nil {
		t.Fatal(e)
	}
	x, y, e := fake.Sign(abi.SignedComponent(rep))
	if e != nil {
		t.Fatal(e)
	}
	if e = abi.SetSignature(x, y, rep); e != nil {
		t.Fatal(e)
	}
	args[0] = "issue"
	args = append(args, "--seed", write("seed", authority.Seed()), "--binding", write("binding", mustJSON(t, b)), "--report", write("report", rep), "--chain", write("chain", bundle.Bytes()), "--crl", write("crl", validCRL), "--eat", write("eat", testEAT(t, gpu, commitment, time.Now().Unix(), "")))
	reject := func() {
		t.Helper()
		out.Reset()
		if joint(args, &out) == nil || out.Len() != 0 {
			t.Fatal("issued an invalid grant")
		}
	}
	reject() // Real trust anchors must reject the test-only AMD chain.
	// Only this test temporarily replaces the library's in-memory root.
	// Neither the executable nor any command line option can do this.
	original := trust.DefaultRootCerts["Milan"]
	defer func() { trust.DefaultRootCerts["Milan"] = original }()
	trust.DefaultRootCerts["Milan"] = &trust.AMDRootCerts{ProductLine: "Milan", ProductCerts: &trust.ProductCerts{Ask: fake.Ask, Ark: fake.Ark}}
	a, e := authenticate(rep, bundle.Bytes(), now)
	if e != nil {
		t.Fatal(e)
	}
	if err = validate.SnpAttestation(a, &validate.Options{GuestPolicy: abi.SnpPolicy{SMT: true}}); err != nil {
		t.Fatal(err)
	}
	strict := p
	strict.Minimum = "4505000000000002"
	if _, e = platform(a, validCRL, strict, now); e == nil {
		t.Fatal("accepted a stale TCB")
	}
	write("eat", testEAT(t, gpu, commitment, time.Now().Unix(), "revoked"))
	reject()
	write("eat", testEAT(t, gpu, commitment, time.Now().Unix(), ""))
	out.Reset()
	if err = joint(args, &out); err != nil {
		t.Fatal(err)
	}
	var grants []grant
	if decode(out.Bytes(), &grants) != nil || len(grants) != 1 {
		t.Fatal("invalid grant JSON")
	}
	g := grants[0]
	sig, _ := pin(g.Signature, 64)
	msg := Frame("weightlink/2/cpu-gpu-approval", b.Provider, b.Encryption, p.Model, p.Image, p.Weights, g.Evidence, strconv.FormatInt(g.From, 10), strconv.FormatInt(g.Until, 10))
	if !ed25519.Verify(pub, msg, sig) || g.Until-g.From != 120 || !nonzero(g.Evidence, 32) {
		t.Fatal("invalid v2 grant")
	}
	reject() // Same challenge is no longer usable.
}

func TestStrictJSON(t *testing.T) {
	for _, in := range []string{`{"ueid":"1","ueid":"2","hwmodel":"x","driver":"y","vbios":"z"}`, `{"UEID":"1","hwmodel":"x","driver":"y","vbios":"z"}`, `{"ueid":"1","hwmodel":"x","driver":"y","vbios":"z"} {}`, `{}`} {
		var gpu gpuPin
		if decode([]byte(in), &gpu) == nil {
			t.Fatalf("accepted %s", in)
		}
	}
}
