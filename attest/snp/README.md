# Independent evidence verifier

The [joint verifier](JOINT.md) issues short-lived grants only after checking CPU and GPU evidence against an independent policy. The **CPU-only diagnostic** below cannot authorize a worker. The main CLI does not import this module. The independent module mirrors the v2 protocol framing and public-key checks. The command uses local files, the verifier's clock and the AMD trust anchors embedded in [Google's go-sev-guest v0.15.0](https://pkg.go.dev/github.com/google/go-sev-guest/verify@v0.15.0).

## Build and run the CPU-only diagnostic

From this directory, use Go 1.26.12. The initial build may need access to the Go package proxy. After caching the dependencies, run the tests and build offline.

```sh
go mod download
GOPROXY=off go test -mod=readonly .
GOPROXY=off go build -mod=readonly -o snp-check .
./snp-check --report report.bin --chain chain.pem \
  --commitment "$VERIFIED_COMMITMENT_SHA256" \
  --measurement "$EXPECTED_SNP_MEASUREMENT"
```

Use local regular files. Protect the report and chain as sensitive identifying metadata. The command rejects incomplete evidence and never downloads certificates or revocation information.

| Input | Required source and format |
| --- | --- |
| `--report` | Exact 1,184-byte raw [AMD SNP guest report](https://docs.amd.com/v/u/en-US/56860_PUB_SEV_SNP). Supply the report alone, without a response header or certificate table. |
| `--chain` | Up to 64 KiB of PEM certificates in [VCEK, ASK, ARK](https://docs.amd.com/v/u/en-US/57230) order. Supply all three. Only the embedded Milan, Genoa and Turin CA pairs are accepted. |
| `--commitment` | 32-byte SHA-256 commitment independently computed from the fresh [signed binding](../../PROTOCOL.md), encoded as unpadded base64url. |
| `--measurement` | 48-byte expected guest launch measurement, independently pinned and encoded as unpadded base64url. This differs from the 32-byte `image_sha256` and `weights_sha256` policy fields. |

The verifier generates a random one-use challenge, checks the provider's signature, session, workload digests and challenge, then recomputes the binding commitment. Have the guest place those **32 decoded bytes followed by 32 zero bytes** in `REPORT_DATA`. The checker compares all 64 bytes. A report from a different challenge fails when the verifier supplies the current expected commitment. The verifier must expire and consume challenges atomically. This stateless command cannot detect reuse of an old report together with its old expected commitment. Never derive either expected pin from the untrusted report.

A successful check exits zero and prints one JSON object naming the scope and unchecked items. Require both the successful exit and the expected output. A rejection exits nonzero. No signing key, grant or enforcement shortcut is provided.

## CPU-only verification boundary

The checker requires a canonical report that round-trips byte for byte through the ABI parser. It verifies the VCEK certificate path and report signature, rejects substituted CA certificates, and checks the certificate validity interval against local time. VLEK, masked chip IDs, debug mode, migration-agent permission, CXL permission and VMPL values other than zero are rejected. SMT is permitted. Google's [policy validator](https://pkg.go.dev/github.com/google/go-sev-guest/validate@v0.15.0) also checks chip identity, reported TCB consistency with the certificate, and committed versus current platform versions.

**The CPU-only diagnostic skips revocation and minimum security baselines.** Independent verification must enforce current revocation information, deployment-specific minimum launch and reported TCB levels, firmware versions, mitigations and guest security policy. Review and update embedded certificates when AMD rotates them. A valid signature alone cannot establish that a platform is patched.

The launch measurement and caller-supplied report data do not establish which process owns the keys or which weights are loaded. The diagnostic checks no GPU evidence, device association, runtime isolation, actual inference or usage. Complete the [independent verification procedure](../../operations/verification.md) before considering any endorsement.

## Offline tests

The tests authenticate Google's [Milan fixture](https://github.com/google/go-sev-guest/tree/v0.15.0/verify/testdata) at a fixed time inside the test certificate's validity interval, then reject its debug-enabled policy. They also reject altered reports and certificates, expired chains, wrong commitments, nonzero padding and wrong measurements. A separate policy-only test changes the decoded fixture to exercise policy acceptance. The altered bytes fail signature verification. No live hardware or successful end-to-end production attestation is claimed.
