package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"
)

type signingJWK struct {
	KID   string `json:"kid"`
	KTY   string `json:"kty"`
	Curve string `json:"crv"`
	Alg   string `json:"alg"`
	X     string `json:"x"`
	Y     string `json:"y"`
}

type gpuPin struct {
	UEID   string `json:"ueid"`
	Model  string `json:"hwmodel"`
	Driver string `json:"driver"`
	VBIOS  string `json:"vbios"`
}

var errNRAS = errors.New("invalid or untrusted NRAS detached EAT")

func (j signingJWK) key() (*ecdsa.PublicKey, error) {
	x, ex := pin(j.X, 48)
	y, ey := pin(j.Y, 48)
	if ex != nil || ey != nil || j.KID == "" || len(j.KID) > 256 || j.KTY != "EC" || j.Alg != "ES384" || j.Curve != "P-384" {
		return nil, errNRAS
	}
	pk := &ecdsa.PublicKey{Curve: elliptic.P384(), X: new(big.Int).SetBytes(x), Y: new(big.Int).SetBytes(y)}
	if !pk.Curve.IsOnCurve(pk.X, pk.Y) {
		return nil, errNRAS
	}
	return pk, nil
}

type claims = map[string]any

func number(c claims, k string) int64 {
	n, ok := c[k].(json.Number)
	if !ok {
		return -1
	}
	v, err := strconv.ParseInt(string(n), 10, 64)
	if err != nil {
		return -1
	}
	return v
}

// NRAS 3.0 signs both the overall token and each GPU token. Never accept a
// key or URL from a JOSE header. No algorithm negotiation or unsigned mode.
func (j signingJWK) verifyJWT(token, nonce string, issued, now int64) (claims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 || len(parts[0]) > 1024 || len(parts[1]) > 128<<10 {
		return nil, errNRAS
	}
	h, err := rawURL(parts[0])
	var header claims
	if err != nil || decode(h, &header) != nil || header["alg"] != "ES384" || header["kid"] != j.KID || !(len(header) == 2 || len(header) == 3 && header["typ"] == "JWT") {
		return nil, errNRAS
	}
	pk, err := j.key()
	if err != nil {
		return nil, err
	}
	sig, err := pin(parts[2], 96)
	sum := sha512.Sum384([]byte(parts[0] + "." + parts[1]))
	if err != nil || !ecdsa.Verify(pk, sum[:], new(big.Int).SetBytes(sig[:48]), new(big.Int).SetBytes(sig[48:])) {
		return nil, errNRAS
	}
	data, err := rawURL(parts[1])
	var c claims
	if err != nil || decode(data, &c) != nil {
		return nil, errNRAS
	}
	iat, nbf, exp := number(c, "iat"), number(c, "nbf"), number(c, "exp")
	jti, _ := c["jti"].(string)
	_, aud := c["aud"]
	if c["iss"] != "https://nras.attestation.nvidia.com" || c["eat_nonce"] != nonce || jti == "" || aud || iat < issued || iat > now || nbf <= 0 || nbf > now || exp <= now || exp-iat > 3600 {
		return nil, errNRAS
	}
	return c, nil
}

func gpuClaims(c claims, p gpuPin, now int64) (int64, error) {
	if c["ueid"] != p.UEID || c["hwmodel"] != p.Model || c["x-nvidia-gpu-driver-version"] != p.Driver || c["x-nvidia-gpu-vbios-version"] != p.VBIOS ||
		c["oemid"] != "5703" || c["secboot"] != true || c["dbgstat"] != "disabled" || c["measres"] != "success" || c["x-nvidia-attestation-warning"] != nil {
		return 0, errNRAS
	}
	for _, claim := range []string{"arch-check", "attestation-report-signature-verified", "attestation-report-parsed", "attestation-report-nonce-match", "attestation-report-cert-chain-fwid-match", "vbios-index-no-conflict"} {
		if c["x-nvidia-gpu-"+claim] != true {
			return 0, errNRAS
		}
	}
	exp := number(c, "exp")
	for _, component := range []string{"attestation-report", "driver-rim", "vbios-rim"} {
		prefix := "x-nvidia-gpu-" + component + "-"
		if component != "attestation-report" {
			for _, suffix := range []string{"fetched", "schema-validated", "signature-verified", "version-match", "measurements-available"} {
				if c[prefix+suffix] != true {
					return 0, errNRAS
				}
			}
		}
		chain, _ := c[prefix+"cert-chain"].(claims)
		date, _ := chain["x-nvidia-cert-expiration-date"].(string)
		end, err := time.Parse(time.RFC3339, date)
		if err != nil || end.Unix() <= now || chain["x-nvidia-cert-status"] != "valid" || chain["x-nvidia-cert-ocsp-status"] != "good" || chain["x-nvidia-cert-revocation-reason"] != nil {
			return 0, errNRAS
		}
		exp = min(exp, end.Unix())
	}
	return exp, nil
}

func verifyEAT(raw, commitment []byte, p verifierPolicy, issued, now int64) (int64, error) {
	var envelope []any
	if len(commitment) != 32 || len(p.GPUs) == 0 || len(raw) > 1<<20 || decode(raw, &envelope) != nil || len(envelope) != 2 {
		return 0, errNRAS
	}
	top, _ := envelope[0].([]any)
	devices, _ := envelope[1].(claims)
	if len(top) != 2 || top[0] != "JWT" || len(devices) != len(p.GPUs) {
		return 0, errNRAS
	}
	nonce := hex.EncodeToString(commitment)
	token, _ := top[1].(string)
	c, err := p.JWK.verifyJWT(token, nonce, issued, now)
	mods, _ := c["submods"].(claims)
	if err != nil || c["sub"] != "NVIDIA-PLATFORM-ATTESTATION" || c["x-nvidia-ver"] != "3.0" || c["x-nvidia-overall-att-result"] != true || len(mods) != len(devices) {
		return 0, errNRAS
	}
	exp := number(c, "exp")
	for i, gpu := range p.GPUs {
		name := fmt.Sprintf("GPU-%d", i)
		jwt, _ := devices[name].(string)
		ref, _ := mods[name].([]any)
		if len(ref) != 2 || ref[0] != "DIGEST" {
			return 0, errNRAS
		}
		digest, _ := ref[1].([]any)
		sum := sha256.Sum256([]byte(jwt))
		if len(digest) != 2 || digest[0] != "SHA-256" || digest[1] != hex.EncodeToString(sum[:]) {
			return 0, errNRAS
		}
		d, err := p.JWK.verifyJWT(jwt, nonce, issued, now)
		if err != nil {
			return 0, err
		}
		end, err := gpuClaims(d, gpu, now)
		if err != nil {
			return 0, err
		}
		exp = min(exp, end)
	}
	return exp, nil
}
