# Connecting an independently verified worker

The independent [joint verifier](../attest/snp/JOINT.md) verifies AMD SEV-SNP and a specific NVIDIA NRAS detached-EAT profile. It signs short-lived grants. Clients pin the verifier and workload. The verifier still needs independent evidence of guest integrity, GPU assignment and protected key custody. There is no live hardware validation in this release. Intel DCAP is unsupported.

## 1. Establish the trust policy

Choose the expected image digest, weights manifest digest and verifier public key out of band. Each field below except the path must be 32 bytes encoded as unpadded base64url. The policy and grant files must be regular files of at most 1 MiB. Use a private directory and an absolute grants path local to each machine. Keep service credentials, attestation evidence and the verifier's enrollment records outside the source tree.

```json
{
  "authority": "<verifier Ed25519 public key>",
  "image_sha256": "<expected workload image digest>",
  "weights_sha256": "<expected weights manifest digest>",
  "grants_file": "/private/path/to/approvals.json"
}
```

Create an empty JSON array as the initial grants file. Grant replacement must be atomic. Do not give an operator access to the authority signing key. A provider-signed challenge does not establish its own trustworthiness.

## 2. Start the pending worker

Use an enrolled Linux amd64 SEV-SNP guest with a matching local engine and a read-only model bundle. Provide enough locked-memory allowance for the worker. Use zero prices. The examples assume a native build from [scripts/build.sh](../scripts/build.sh) on each machine. When building the guest tools on a different platform, use the binaries ending in `-linux-amd64` inside the guest. Use the same manifest digest as in the policy. The socket parent must be private, mode 0700, with a short absolute path.

```sh
./bin/weightlink-v2 provide --policy policy.json --relay "$RELAY" \
  --model "$MODEL" --max-attempts 100 --engine http://127.0.0.1:8000/v1 \
  --manifest "$BUNDLE/weights.json" --weights-sha256 "$MANIFEST_SHA256" --binding-socket "$PRIVATE_DIR/wl.sock"
```

The provider uses fresh signing and encryption keys. It waits for authorization before connecting to a relay. The attestation agent inside the guest passes a fresh 32-byte random challenge issued by the external verifier.

```sh
./bin/weightlink-v2 binding --policy policy.json --socket "$PRIVATE_DIR/wl.sock" \
  --challenge "$VERIFIER_NONCE"
```

On the independent verifier, save the returned JSON as `reply.json`, keep the original verifier-issued challenge separately and verify the signed reply.

```sh
./bin/weightlink-v2 verify-binding --policy policy.json --binding reply.json \
  --challenge "$VERIFIER_NONCE"
```

Require the expected provider public key, encryption key and model to match the intended session. The verifier must issue unpredictable challenges, expire them and consume each once. Never let the provider choose the expected nonce or commitment. For the Weightlink SNP profile the expected 64-byte REPORT_DATA is the raw 32-byte binding commitment followed by 32 zero bytes. Pass the recomputed `commitment_sha256` to the [offline CPU verifier](../attest/snp/README.md) with an independently pinned 48-byte launch measurement. This is different from the policy image SHA-256. The signed binding itself always reports `hardware_verified=false`.

Use the resulting commitment in the guest's hardware evidence. The verifier must check the challenge, commitment, workload measurements, accelerator evidence, guest-to-GPU association, key custody and policy for handling plaintext. This step requires a real deployment. Independently establish that the measured workload checks the weights, protects its keys, reports actual usage and confines plaintext to the approved path.

### Guest collection with vendor tooling

Use only on approved hardware. This step submits GPU evidence to NVIDIA. It has **not** been run on a live GPU. Use the [NVIDIA CLI profile](https://docs.nvidia.com/attestation/nv-attestation-sdk-cpp/latest/sdk-cli/command-reference.html) that supports remote GPU appraisal and JSON detached EAT output. Install the trusted executable in the measured guest. Supply its service credential through the secret manager as `NV_ATTESTATION_SERVICE_KEY`. Keep this separate from end users and the verifier seed. The operator needs that credential even though inference clients have no Weightlink account.

From the repository root, use this opt-in command in place of manually requesting the binding and quotes. Obtain a fresh challenge from the independent verifier for each attempt. Set `POLICY` to the public policy's path in the guest. Use a new output path in a private directory.

```sh
python3 -B scripts/evidence.py --policy "$POLICY" --socket "$PRIVATE_DIR/wl.sock" \
  --challenge "$VERIFIER_NONCE" --nvattest /usr/bin/nvattest \
  --out "$PRIVATE_DIR/new-evidence" --run-nras
```

The [SNP collector](../attest/snp/cmd/collect/README.md) checks the signed binding, uses VMPL 0 and returns the matching 32-byte challenge for the GPU in hex. The helper saves only `binding.json`, `report.bin` and `nras.json` on success. Discard partial output on failure. Transfer these files privately to the independent verifier and provide the required AMD chain and independently pinned CRL. The collector performs no endorsement. Only the [joint issue command](../attest/snp/JOINT.md) authenticates both vendor results and signs a grant.

## 3. Enforce and renew

Only after checking the evidence should the verifier issue an endorsement. The [signed field order](../PROTOCOL.md) binds provider, encryption key, model, image, weights, evidence digest and a validity interval. The protocol allows ten minutes at most. The joint verifier enforces a shorter limit of **120 seconds**, subject to earlier evidence or policy expiry. Deliver an array of current endorsements to each enforcing party over a trusted channel. The program reads this file as needed. Replace it before expiry, with overlapping grants for in-flight work. Removing a grant prevents new approvals. The software cannot retract text already submitted to a worker.

Run the relay with `--policy policy.json` to restrict the directory. Run each client with its own policy, even if its relay enforces one.

```sh
./bin/weightlink-v2 client --relay "$RELAY" --model "$MODEL" \
  --policy policy.json --api --ledger approved.jsonl
```

Check that an incorrect digest, missing grant, replayed challenge, expired window or switched session blocks service. A verifier-approved session still sees plaintext inside the workload. A malicious client build, compromised endpoint, bad verifier decision or leaked key can defeat confidentiality. Network metadata remains observable.

## 4. Measure one real day

Start with the [text-only streaming benchmark](../cmd/privatebench/README.md) on an approved replica. Also measure representative prompts, generation lengths, caching and tool calls for the intended workload. Record successful requests, latency, separately measured input and output throughput, failure rates and cost. Open the [capacity planner](capacity.html) locally to estimate the required fleet. Confirm operators can deliver enough sustained capacity before running workloads for a fixed 24-hour window.

Freeze the CLI/API receipt snapshots, use a common UTC end time, and verify against the historical policy. When merging logs, count a signed ID only once across the entire window. Keep each policy's workload separate unless using a deduplicating external auditor. Retain contemporaneous evidence, policy versions, acceptance criteria and revocation history for an independent review.

```sh
./bin/weightlink-v2 report --policy policy.json --ledger approved.jsonl --end "$WINDOW_END"
```

The approved subset counts valid statements endorsed for their recorded completion time. Offline checking uses the archived endorsement, pinned authority and expected workload. It does not fetch fresh revocation history, reverify raw quotes, prove real customer demand, reconstruct usage from text, or prevent an authorized signer from lying. The two target fields measure arithmetic gaps against this subset only. Do not advertise an enclave record without independent checks of these assumptions.
