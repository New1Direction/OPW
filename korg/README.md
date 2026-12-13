# Audit a Weightlink v2 receipt snapshot with Korg

Weightlink can record its offline receipt checks in a flat `korg-ledger@v1` journal. A separate one-line checkpoint lets an auditor detect changes to an exported snapshot. The export runs offline with no Korg installation.

## Create the journal

Use a closed, private copy of the JSONL file written by `weightlink-v2 ask --ledger` or `weightlink-v2 client --api --ledger`. The latter captures API calls only. The exporter reads the Go meter's snake_case JSON with counters directly on `receipt`. Missing `cached_tokens` and `simulation` mean zero and false respectively, as in the Go ledger. Keep all three files stable during verification. Choose new output names in existing directories on filesystems that support hard links.

```sh
weightlink-v2 korg export --ledger receipts.jsonl --journal checks.jsonl --checkpoint tip.jsonl
```

The command prints the terminal event number and SHA-256 digest. **Retain the checkpoint independently** through a trusted channel, for example in an auditor's write-protected archive. Keeping all copies under the same administrator allows a replacement history to be accompanied by a replacement checkpoint.

Each input line must be complete UTF-8 JSON ending in LF, at most 64 KiB including the newline. The exporter verifies each provider signature with [`protocol.VerifyReceipt`](../protocol/transcript.go). It rejects empty input, duplicate request IDs, malformed records, duplicate keys, unknown fields, and inconsistent endorsement metadata. A validation failure leaves no outputs. Existing files are never overwritten. The journal and checkpoint are installed separately. If checkpoint publication fails after the journal was installed, rerun with fresh names and retain the successful pair.

## Verify the export

Use a checkpoint obtained from independent custody. The built-in verifier rechecks provider signatures, reconstructs the journal in source order and requires an exact byte match through the terminal checkpoint.

```sh
weightlink-v2 korg verify --ledger receipts.jsonl --journal checks.jsonl --checkpoint tip.jsonl
```

An auditor can check the chain and causal structure with the standalone Korg verifier, without the source ledger. Older versions lack the `--anchors` option. Use this command on those versions and check the independently retained checkpoint with Weightlink.

```sh
korg-verify checks.jsonl --json
```

For versions whose help lists `--anchors`, include the checkpoint.

```sh
korg-verify checks.jsonl --anchors tip.jsonl --json
```

The Korg anchor check verifies that the specified event belongs to the chain. An extension beyond that event can still pass. Compare the verifier's event count with the independently retained `seq_id` to establish the exact end. Only Weightlink verification with the source ledger checks the original provider signatures.

## Contents and limits

Each event records a native `weightlink.receipt.check` operation. It contains a sequence number starting at 1, the previous digest, a SHA-256 commitment to the exact source line excluding its final LF, the `weightlink/2` protocol identifier, the signature-check result, an explicit simulation flag, and the provider's prompt, completion and cached token counts. Cached tokens are a subset of prompt tokens. Exclude `result.simulation == true` from real workload totals. The simulation flag is signed by the provider. Reformatting a source line changes its commitment. The export omits messages, ciphertexts, model names, provider IDs, keys, raw signatures and endorsement fields. Counts and ordering are still visible, and holders of a source line can recognize its commitment.

All checks are causal roots. The chain starts at 64 zero characters. The exporter hashes compact, sorted ASCII JSON with SHA-256 before adding `entry_hash`. The checkpoint is a structural Korg anchor containing `seq_id` and `entry_hash`. This is a narrow journal writer. It does not register a new `korg-import@v1` profile or invoke an independent witness.

These exports verify archived signatures without imposing a freshness window. Provider signatures authenticate counter claims. The optional endorsement is checked for syntax, key and model association, and time coverage. Use `weightlink-v2 report --ledger receipts.jsonl --policy policy.json` for a separate policy check over the report window. Neither the journal nor its checkpoint proves hardware identity, model execution, token accuracy, completeness before export, or a trusted timestamp.

## Interoperability check

Run `go test ./korg` for round trips, tampering, malformed rows and duplicate handling. To compare the hash routine against Korg's frozen ASCII test data, set `KORG_LEDGER_SPEC_DIR` to a local copy of `spec/korg-ledger-v1` and run `go test -count=1 -run TestKorgASCIIVectors -v ./korg`. This test reads the manifest and checks every hash and both terminal digests in the basic and nested intact vectors. It executes no external verifier code.
