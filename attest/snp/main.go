// Command snp checks CPU guest evidence as one input to an independent verifier.
package main

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/google/go-sev-guest/abi"
	spb "github.com/google/go-sev-guest/proto/sevsnp"
	"github.com/google/go-sev-guest/validate"
	"github.com/google/go-sev-guest/verify"
	"github.com/google/go-sev-guest/verify/trust"
)

const maxChain = 64 << 10

type offline struct{}

func (offline) Get(string) ([]byte, error) {
	return nil, errors.New("offline evidence verifier")
}

func readFile(path string, size int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > size {
		return nil, errors.New("expected a bounded regular file")
	}
	b, err := io.ReadAll(io.LimitReader(f, size+1))
	if err != nil || int64(len(b)) > size {
		return nil, errors.New("could not read bounded input")
	}
	return b, nil
}

// Require exactly three PEM certificates. Reject any junk that pem.Decode
// would otherwise skip while searching for the next valid block.
func parseChain(raw []byte) (*spb.CertificateChain, error) {
	if len(raw) > maxChain {
		return nil, errors.New("certificate chain too large")
	}
	var certs [3][]byte
	for i := range certs {
		raw = bytes.TrimSpace(raw)
		block, rest := pem.Decode(raw)
		if block == nil || block.Type != "CERTIFICATE" || len(block.Headers) != 0 ||
			!bytes.HasPrefix(raw, []byte("-----BEGIN CERTIFICATE-----")) ||
			bytes.Count(raw[:len(raw)-len(rest)], []byte("-----BEGIN")) != 1 {
			return nil, errors.New("expected PEM certificates in VCEK, ASK, ARK order")
		}
		certs[i], raw = block.Bytes, rest
	}
	if len(bytes.TrimSpace(raw)) != 0 {
		return nil, errors.New("extra certificate data")
	}
	if _, err := x509.ParseCertificate(certs[0]); err != nil {
		return nil, errors.New("invalid VCEK certificate encoding")
	}
	return &spb.CertificateChain{VcekCert: certs[0], AskCert: certs[1], ArkCert: certs[2]}, nil
}

func authenticate(report, bundle []byte, now time.Time) (*spb.Attestation, error) {
	if len(report) != abi.ReportSize || abi.ValidateReportFormat(report) != nil {
		return nil, errors.New("invalid raw SNP report")
	}
	r, err := abi.ReportToProto(report)
	if err != nil {
		return nil, errors.New("malformed SNP fields")
	}
	signer, err := abi.ParseSignerInfo(r.SignerInfo)
	if err != nil || signer.SigningKey != abi.VcekReportSigner || signer.MaskChipKey || bytes.Equal(r.ChipId, make([]byte, abi.ChipIDSize)) {
		return nil, errors.New("expected VCEK report with unmasked chip ID")
	}
	// SnpAttestation reserializes the report for signature verification.
	// Require that representation to match every byte of the original.
	canonical, err := abi.ReportToAbiBytes(r)
	if err != nil || !bytes.Equal(report, canonical) {
		return nil, errors.New("noncanonical SNP report")
	}
	chain, err := parseChain(bundle)
	if err != nil {
		return nil, err
	}
	// Trust only the library's embedded AMD roots. Pin both CA certs so
	// substituted or unrelated certificates in the bundle also fail closed.
	roots := make(map[string][]*trust.AMDRootCerts)
	for _, line := range []string{"Milan", "Genoa", "Turin"} {
		root, err := trust.GetDefaultRootCerts(line)
		if err == nil && bytes.Equal(chain.AskCert, root.ProductCerts.Ask.Raw) && bytes.Equal(chain.ArkCert, root.ProductCerts.Ark.Raw) {
			roots[line] = []*trust.AMDRootCerts{root}
		}
	}
	if len(roots) != 1 {
		return nil, errors.New("untrusted AMD signing or root certificate")
	}
	a := &spb.Attestation{Report: r, CertificateChain: chain}
	opts := &verify.Options{DisableCertFetching: true, CheckRevocations: false, Getter: offline{}, Now: now, TrustedRoots: roots}
	if verify.SnpAttestation(a, opts) != nil {
		return nil, errors.New("SNP signature or VCEK chain verification failed")
	}
	return a, nil
}

func checkPolicy(a *spb.Attestation, commitment, measurement []byte) error {
	if len(commitment) != sha256.Size || len(measurement) != abi.MeasurementSize ||
		bytes.Equal(commitment, make([]byte, sha256.Size)) || bytes.Equal(measurement, make([]byte, abi.MeasurementSize)) {
		return errors.New("invalid commitment or launch measurement pin")
	}
	var data [abi.ReportDataSize]byte
	copy(data[:], commitment)
	if !bytes.Equal(a.Report.ReportData, data[:]) {
		return errors.New("REPORT_DATA does not match the expected fresh commitment and zero padding")
	}
	if !bytes.Equal(a.Report.Measurement, measurement) {
		return errors.New("launch measurement mismatch")
	}
	p, err := abi.ParseSnpPolicy(a.Report.Policy)
	if err != nil || p.Debug {
		return errors.New("invalid policy or guest debugging enabled")
	}
	vmpl := 0
	opts := &validate.Options{VMPL: &vmpl, GuestPolicy: abi.SnpPolicy{SMT: true}}
	if validate.SnpAttestation(a, opts) != nil {
		return errors.New("SNP guest policy or platform consistency check failed")
	}
	return nil
}

func pin(s string, size int) ([]byte, error) {
	enc := base64.RawURLEncoding.Strict()
	if len(s) != enc.EncodedLen(size) {
		return nil, fmt.Errorf("expected %d bytes as unpadded base64url", size)
	}
	b, err := enc.DecodeString(s)
	if err != nil || len(b) != size || enc.EncodeToString(b) != s {
		return nil, errors.New("noncanonical base64url pin")
	}
	return b, nil
}

func run(args []string) error {
	if len(args) > 0 && (args[0] == "challenge" || args[0] == "issue") {
		return joint(args, os.Stdout)
	}
	// A private FlagSet prevents enabling dependency flags from the CLI.
	f := flag.NewFlagSet("snp", flag.ContinueOnError)
	reportPath := f.String("report", "", "raw 1184-byte SNP guest report")
	chainPath := f.String("chain", "", "offline VCEK, ASK and ARK PEM bundle")
	commit := f.String("commitment", "", "independently verified fresh binding commitment (32 bytes, base64url)")
	measure := f.String("measurement", "", "independently pinned guest launch measurement (48 bytes, base64url)")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || *reportPath == "" || *chainPath == "" {
		return errors.New("require --report, --chain, --commitment and --measurement")
	}
	commitment, err := pin(*commit, sha256.Size)
	if err != nil {
		return fmt.Errorf("commitment: %w", err)
	}
	measurement, err := pin(*measure, abi.MeasurementSize)
	if err != nil {
		return fmt.Errorf("measurement: %w", err)
	}
	report, err := readFile(*reportPath, abi.ReportSize)
	if err != nil {
		return errors.New("cannot read raw SNP report")
	}
	chain, err := readFile(*chainPath, maxChain)
	if err != nil {
		return errors.New("cannot read offline PEM bundle")
	}
	a, err := authenticate(report, chain, time.Now())
	if err != nil {
		return err
	}
	return checkPolicy(a, commitment, measurement)
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(2)
		}
		fmt.Fprintln(os.Stderr, "Evidence rejected:", err)
		os.Exit(1)
	}
	if len(os.Args) > 1 && (os.Args[1] == "challenge" || os.Args[1] == "issue") {
		return
	}
	fmt.Println(`{"scope":"snp_cpu_guest","signature_and_pins_checked":true,"revocation_checked":false,"minimum_tcb_checked":false,"gpu_checked":false,"grant_issued":false}`)
}
