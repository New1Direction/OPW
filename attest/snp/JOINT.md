# Joint AMD SNP and NVIDIA NRAS verification

Run this command on the independent verifier. It authenticates an AMD CPU guest report and a detached NVIDIA GPU attestation result, checks them against the same signed Weightlink session binding and issues a signed [v2 endorsement](../../trust.go). **The guest and provider must never control the verifier's policy, state or signing seed.** The command runs offline. Obtaining a remote NVIDIA appraisal requires a separate NRAS interaction.

## Before approving a deployment

Independently establish the measured guest's boot chain, inference engine, model manifest enforcement, protected key custody, runtime integrity and device assignment. Enroll a specific CPU chip and the ordered set of GPUs through a trusted inventory process. Check the guest's secure device communication, isolation, accelerator topology and that the enrolled GPUs are the only devices used for inference.

**A shared nonce binds reports to a request but cannot prove physical attachment.** Relaying a challenge to another machine or diverting work after attestation remains possible. This tool cannot inspect how the guest uses its keys, verify live weight residency, prove actual inference, enforce memory handling, audit the token count or independently attest GPU switches. Only configure a signing authority for deployments where independent controls establish those properties. A valid grant means the configured verifier accepted a short-lived set of evidence.

## Local policy

Use a separate, operator-controlled verifier policy. This is a different file from the public Weightlink policy. The template below is intentionally unusable until all pins are replaced. Keep its exact bytes unchanged throughout a challenge. Unknown, duplicate or missing policy fields fail validation.

```json
{
  "authority": "<public Ed25519 key>",
  "image_sha256": "<approved guest workload image digest>",
  "weights_sha256": "<approved model manifest digest>",
  "model": "<exact model ID>",
  "snp_measurement": "<48-byte guest launch measurement>",
  "chip_id_sha256": "<SHA-256 of raw 64-byte SNP CHIP_ID>",
  "minimum_tcb": "<16 lowercase hex digits>",
  "amd_crl_sha256": "<SHA-256 of the full DER product CRL>",
  "nras_signing_jwk": {
    "kid": "<approved NVIDIA key ID>",
    "kty": "EC",
    "alg": "ES384",
    "crv": "P-384",
    "x": "<48-byte public X>",
    "y": "<48-byte public Y>"
  },
  "gpus": [
    {
      "ueid": "<independently enrolled GPU-0 UEID>",
      "hwmodel": "<approved hardware model>",
      "driver": "<approved driver version>",
      "vbios": "<approved VBIOS version>"
    }
  ],
  "valid_until": 0
}
```

* Encode public keys, coordinates, measurement and digests as unpadded base64url. Use an independent 32-byte Ed25519 seed stored as raw bytes with mode 0600. Pin the matching public key in both policies.
* Set `minimum_tcb` from an independently maintained platform baseline. Encode the 64-bit [SNP TCB version](https://docs.amd.com/v/u/en-US/56860_PUB_SEV_SNP) as 16 lowercase hexadecimal digits, most significant first. The verifier compares each component separately across launch, reported, current and committed TCB. Nonzero bootloader, SNP and microcode floors are mandatory. The TEE and other component floors must also reflect deployment requirements.
* Independently refresh and pin the [AMD product CRL](https://docs.amd.com/v/u/en-US/57230) for the enrolled platform. Supply full DER only. The verifier checks the ARK signature, issuer, validity window and ASK revocation. Delta and partitioned CRLs are unsupported. AMD product CRLs address intermediate revocation. VCEK supersession depends on TCB policy. See [Google's CRL implementation](https://github.com/google/go-sev-guest/blob/v0.15.0/verify/verify.go). A current CRL can be superseded before its next update. The independent operator must prevent rollback and retire compromised pins promptly.
* Obtain the NVIDIA public key independently from the [NRAS JWKS](https://nras.attestation.nvidia.com/.well-known/jwks.json) through an authenticated channel, vet it and copy only the listed public fields. Pin one key for both the overall and device JWTs. Rotate the policy before trusting a new key. This verifier never follows a URL or imports a key from an incoming token.
* List one to sixteen unique GPU UEIDs in exact `GPU-0`, `GPU-1`, … order. Set `valid_until` to an integer Unix time in seconds, capped at the earliest required review of the independent pins. Keep a trusted verifier clock.

## Request and verify

Build in this directory using the [module instructions](README.md). The challenge and issue commands need the same private local directory, with mode 0700 and a filesystem supporting atomic exclusive file creation and directory sync.

```sh
GOPROXY=off go build -mod=readonly -o verifier .
mkdir -m 700 challenges
./verifier challenge --state challenges --policy verifier.json
```

1. Deliver the printed 32-byte challenge, already encoded as unpadded base64url, to the protected worker's [binding command](../../operations/verification.md). Retain the returned JSON as `binding.json`.
2. The guest decodes `commitment_sha256` from that binding. Place those 32 bytes followed by 32 zero bytes in the SNP report's 64-byte `REPORT_DATA`. Request the [NRAS remote appraisal](https://docs.nvidia.com/attestation/cloud-services/latest/nras/nras_introduction.html) with the same 32 commitment bytes as the GPU challenge. Use their 64-character lowercase hex representation for a hex nonce argument. Never substitute the external verifier challenge itself for the binding commitment.
3. Supply the raw SNP report and PEM chain as described in the [CPU profile](README.md). Supply the native [detached EAT](https://docs.nvidia.com/attestation/advanced-documentation/latest/claims-guide/introduction.html) array, shaped like `[["JWT","<overall>"],{"GPU-0":"<device>"}]`. For the Python SDK wrapper this is the inner `REMOTE_GPU_CLAIMS` array shown in [NVIDIA's example](https://docs.nvidia.com/attestation/quick-start-guide/latest/attestation-examples/hopper_single_gpu.html). The SDK wrapper, local attestation, EAR and other profiles are rejected.
4. Run the verifier with the independently obtained policy, seed and CRL. Keep input files local and bounded. Supply evidence files through a controlled intake directory. Never allow a worker to select verifier paths or arguments.

```sh
./verifier issue --state challenges --policy verifier.json \
  --seed authority.seed --binding binding.json \
  --report report.bin --chain chain.pem --crl amd.crl --eat nras.json
```

Success prints a JSON array with one signed grant. Require both exit zero and the complete expected array. Merge it into the deployment's current grants by atomic replacement, preserving unexpired overlapping grants. Never redirect an attempt directly over a live grants file. A failed input produces no grant. Each challenge expires after 120 seconds. A successful issue consumes it before signing and leaves a `.spent` marker. If delivery or signing fails after consumption, obtain a new challenge. Preserve state across restarts, never roll it back, and remove abandoned files and spent markers only after the challenge window and all in-flight attempts have ended.

## Acceptance rules and limits

The verifier recomputes the provider's signature input and commitment using [the protocol's exact framing](../../PROTOCOL.md). All CPU diagnostic checks also apply. The [NRAS 3.0 verification profile](https://docs.nvidia.com/attestation/nv-attestation-sdk-cpp/latest/api/group__attestation__result__verification.html) verifies both levels of ES384 signatures, issuer, time claims, nonce and the SHA-256 digest of every compact device JWT. Tokens must be issued during the challenge, currently valid, with a lifetime at most one hour and no clock-skew allowance. Only the pinned production issuer and the platform attestation subject are accepted. Audience-bearing tokens and extra JOSE header fields are rejected.

All [GPU appraisals](https://docs.nvidia.com/attestation/advanced-documentation/latest/claims-guide/gpu_claims.html) must pass. Checks include device identity, model and version pins, secure boot, disabled debug, architecture, report parsing, report signature and nonce, FWID, driver and VBIOS RIM validation, matching measurements, valid unexpired certificate claims and good OCSP results. This relies on NVIDIA's signed assessment. The verifier does not reprocess raw SPDM evidence or query online status services.

Grant lifetime is at most 120 seconds, bounded by the policy, certificate, CRL and JWT expirations. The signed `evidence_sha256` commits to the original files. Using `H` and `F` from the protocol, take SHA-256 over `F("weightlink/2/snp-nras-evidence", policy, binding, report, chain, crl, eat)`, with each file represented by the unpadded base64url SHA-256 of its exact bytes. Archive the evidence securely for independent audit. A signed result cannot revoke plaintext already released.

Tests exercise full issuance with synthetic signing keys and Google's test-only AMD CA, including explicit rejection by the production trust store, altered GPU claims, stale TCB, CRL revocation, expiry and concurrent replay. The production executable exposes no AMD root override. No live NVIDIA service, private hardware or production signing authority was used to validate this implementation.
