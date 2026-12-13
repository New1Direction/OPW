package main

import (
	"bytes"
	"encoding/base64"
	"encoding/pem"
	"strings"
	"testing"
	"time"

	"github.com/google/go-sev-guest/abi"
	spb "github.com/google/go-sev-guest/proto/sevsnp"
	"github.com/google/go-sev-guest/verify/testdata"
	"github.com/google/go-sev-guest/verify/trust"
)

func milanChain() []byte {
	leaf := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: testdata.VcekBytes})
	return append(leaf, trust.AskArkMilanVcekBytes...)
}

// This date is inside the test certificate's validity interval. Production
// validation always uses the current time and exposes no time override.
var sampleTime = time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)

func genuine(t *testing.T) *spb.Attestation {
	t.Helper()
	a, err := authenticate(testdata.AttestationBytes, milanChain(), sampleTime)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestAuthenticSampleFailsDebugPolicy(t *testing.T) {
	a := genuine(t)
	if err := checkPolicy(a, a.Report.ReportData[:32], a.Report.Measurement); err == nil || !strings.Contains(err.Error(), "debugging") {
		t.Fatalf("wanted debug rejection, got %v", err)
	}
}

func TestAuthenticationRejectsChanges(t *testing.T) {
	report := testdata.AttestationBytes
	chain := milanChain()
	mutate := func(n int) []byte { b := bytes.Clone(report); b[n] ^= 1; return b }
	withoutDebug := bytes.Clone(report)
	withoutDebug[0x0a] &^= 0x08 // POLICY bit 19
	for name, b := range map[string][]byte{
		"truncated": report[:len(report)-1], "overlong": append(bytes.Clone(report), 0),
		"report data": mutate(0x50), "measurement": mutate(0x90), "signature": mutate(0x2a0),
		"disable debug": withoutDebug,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := authenticate(b, chain, sampleTime); err == nil {
				t.Error("modified report accepted")
			}
		})
	}
	certs, err := parseChain(chain)
	if err != nil {
		t.Fatal(err)
	}
	mutateCert := func(idx int) []byte {
		var buf bytes.Buffer
		for i, der := range [][]byte{certs.VcekCert, certs.AskCert, certs.ArkCert} {
			b := bytes.Clone(der)
			if i == idx {
				b[len(b)-1] ^= 1
			}
			if err := pem.Encode(&buf, &pem.Block{Type: "CERTIFICATE", Bytes: b}); err != nil {
				t.Fatal(err)
			}
		}
		return buf.Bytes()
	}
	for name, b := range map[string][]byte{
		"leaf": mutateCert(0), "intermediate": mutateCert(1), "root": mutateCert(2),
		"missing": nil, "no leaf": trust.AskArkMilanVcekBytes, "extra chain": append(bytes.Clone(chain), chain...),
		"trailing data": append(bytes.Clone(chain), 'x'), "junk": append([]byte("junk\n"), chain...),
		"oversize": make([]byte, maxChain+1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := authenticate(report, b, sampleTime); err == nil {
				t.Error("invalid chain accepted")
			}
		})
	}
	if _, err := authenticate(report, chain, sampleTime.AddDate(10, 0, 0)); err == nil {
		t.Error("expired certificate accepted")
	}
}

// Policy-only unit tests. A modified report has no valid signature and cannot
// pass the command. The signature tests above always use the original bytes.
func TestPinsAndGuestPolicy(t *testing.T) {
	a := genuine(t)
	r := a.Report
	r.Policy = abi.SnpPolicyToBytes(abi.SnpPolicy{SMT: true})
	commitment := bytes.Clone(r.ReportData[:32])
	pin := bytes.Clone(r.Measurement)
	if err := checkPolicy(a, commitment, pin); err != nil {
		t.Fatal(err)
	}
	reject := func(c, m []byte) {
		t.Helper()
		if checkPolicy(a, c, m) == nil {
			t.Fatal("unexpected policy acceptance")
		}
	}
	fresh := bytes.Clone(commitment)
	fresh[31] ^= 1
	reject(fresh, pin)
	reject(commitment[:31], pin)
	reject(commitment, nil)
	pin[47] ^= 1
	reject(commitment, pin)
	pin[47] ^= 1
	r.ReportData[63] = 1
	reject(commitment, pin)
	r.ReportData[63] = 0
	r.ReportedTcb ^= 1
	reject(commitment, pin)
	r.ReportedTcb ^= 1
	r.Vmpl = 1
	reject(commitment, pin)
}

func TestCanonicalInputs(t *testing.T) {
	valid := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	if _, err := pin(valid, 32); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"", valid + "=", valid + "\n", valid[:42] + "F"} {
		if _, err := pin(s, 32); err == nil {
			t.Fatal("accepted noncanonical commitment")
		}
	}
	if run(nil) == nil {
		t.Fatal("accepted missing inputs")
	}
}
