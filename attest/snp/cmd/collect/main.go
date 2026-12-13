// Command collect requests a session-bound guest report. Only the independent
// verifier can authenticate the report and appraise the returned evidence.
package main

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/go-sev-guest/abi"
)

const maxBinding = 8192

var (
	badBinding  = errors.New("invalid signed binding or challenge")
	badReport   = errors.New("unexpected SNP report or REPORT_DATA")
	unsupported = errors.New("collection requires Linux amd64 in an AMD SEV-SNP guest")
)

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }
func raw(s string, size int) []byte {
	b, err := base64.RawURLEncoding.Strict().DecodeString(s)
	if err != nil || len(b) != size || b64(b) != s || bytes.Equal(b, make([]byte, size)) {
		return nil
	}
	return b
}

func frame(fields ...string) []byte {
	var out []byte
	for _, s := range fields {
		out = binary.BigEndian.AppendUint32(out, uint32(len(s)))
		out = append(out, s...)
	}
	return out
}

// Mirror the verifier's canonical Ed25519 encoding and low-order key filter.
func signingKey(s string) bool {
	y := raw(s, 32)
	if y == nil {
		return false
	}
	y[31] &= 127
	if y[31] == 127 && y[0] >= 0xec && bytes.Equal(y[1:31], bytes.Repeat([]byte{255}, 30)) {
		return false
	}
	switch b64(y) {
	case "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", "AQAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		"JuiVj8KyJ7BFw_SJ8u-Y8NXfrAXTxjM5sTgCiG1T_AU", "xxdqcD1N2E-6PAt2DRBnDyogU_osOczGTsf9d5KsA3o":
		return false
	}
	return true
}

func requestData(doc []byte, challenge string) ([64]byte, error) {
	var data [64]byte
	if len(doc) > maxBinding || !utf8.Valid(doc) || raw(challenge, 32) == nil {
		return data, badBinding
	}
	// All nine fields are required strings. Read tokens so duplicate keys,
	// alternate casing and trailing documents never get silently accepted.
	d := json.NewDecoder(bytes.NewReader(doc))
	if token, e := d.Token(); e != nil || token != json.Delim('{') {
		return data, badBinding
	}
	b := map[string]string{}
	for d.More() {
		token, e := d.Token()
		k, ok := token.(string)
		var value string
		if e != nil || !ok || len(b) >= 9 || b[k] != "" || d.Decode(&value) != nil || value == "" {
			return data, badBinding
		}
		b[k] = value
	}
	if token, e := d.Token(); e != nil || token != json.Delim('}') || len(b) != 9 || d.Decode(new(any)) != io.EOF {
		return data, badBinding
	}
	model := b["model"]
	if b["challenge"] != challenge || !signingKey(b["provider"]) || !signingKey(b["authority"]) || b["provider"] == b["authority"] ||
		raw(b["weights_sha256"], 32) == nil || raw(b["image_sha256"], 32) == nil || model == "" || len(model) > 256 || strings.TrimSpace(model) != model {
		return data, badBinding
	}
	for _, ch := range model {
		if !unicode.IsPrint(ch) {
			return data, badBinding
		}
	}
	ek := raw(b["encryption_key"], 32)
	if ek == nil || ek[31]&128 != 0 {
		return data, badBinding
	}
	pub, e := ecdh.X25519().NewPublicKey(ek)
	if e != nil {
		return data, badBinding
	}
	test, e := ecdh.X25519().GenerateKey(rand.Reader)
	if e != nil {
		return data, e
	}
	if _, e = test.ECDH(pub); e != nil {
		return data, badBinding
	}
	m := frame("weightlink/2/key-binding", challenge, b["authority"], b["provider"], b["encryption_key"], model, b["image_sha256"], b["weights_sha256"])
	if !ed25519.Verify(raw(b["provider"], 32), m, raw(b["signature"], 64)) {
		return data, badBinding
	}
	h := sha256.Sum256(frame("weightlink/2/attestation-input", b64(m), b["signature"]))
	if b64(h[:]) != b["commitment_sha256"] {
		return data, badBinding
	}
	copy(data[:], h[:])
	return data, nil
}

func validateReply(report []byte, expected [64]byte) error {
	if len(report) != abi.ReportSize || abi.ValidateReportFormat(report) != nil {
		return badReport
	}
	r, e := abi.ReportToProto(report)
	if e != nil || r.Vmpl != 0 || r.SignatureAlgo != abi.SignEcdsaP384Sha384 || !bytes.Equal(r.ReportData, expected[:]) {
		return badReport
	}
	policy, e := abi.ParseSnpPolicy(r.Policy)
	if e != nil || policy.Debug || policy.MigrateMA || policy.CXLAllowed {
		return badReport
	}
	signer, e := abi.ParseSignerInfo(r.SignerInfo)
	if e != nil || signer.SigningKey != abi.VcekReportSigner || signer.MaskChipKey || bytes.Equal(r.ChipId, make([]byte, abi.ChipIDSize)) {
		return badReport
	}
	return nil
}

func save(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}

func run(args []string, out io.Writer) error {
	// Do not expose the library's device path and VMPL override flags.
	flags := flag.NewFlagSet("collect", flag.ContinueOnError)
	path := flags.String("binding", "", "signed provider binding JSON")
	challenge := flags.String("challenge", "", "original unpadded base64url verifier challenge")
	reportPath := flags.String("report", "", "new raw guest report file")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *path == "" || *reportPath == "" || *challenge == "" {
		return errors.New("require --binding --challenge --report")
	}
	f, e := os.Open(*path)
	if e != nil {
		return e
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil || !info.Mode().IsRegular() || info.Size() > maxBinding {
		return badBinding
	}
	b, e := io.ReadAll(io.LimitReader(f, maxBinding+1))
	if e != nil {
		return e
	}
	data, e := requestData(b, *challenge)
	if e != nil {
		return e
	}
	rep, e := guestReport(data)
	if e != nil {
		return e
	}
	if e = validateReply(rep, data); e != nil {
		return e
	}
	if e = save(*reportPath, rep); e != nil {
		return e
	}
	_, e = fmt.Fprintln(out, hex.EncodeToString(data[:32]))
	return e
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "collection failed:", err)
		os.Exit(1)
	}
}
