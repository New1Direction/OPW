# Private inference benchmark

This opt-in command sends real, non-sensitive text requests through an installed Weightlink client. Run it only on approved capacity. It sends no payment, credit proof, file contents or credentials. It never downloads models. Real inference still consumes provider resources.

Run the tests from the repository root and build the command with the rest of the tools. These steps send no inference requests.

```sh
go test ./cmd/privatebench
./scripts/build.sh
```

Configure an installed client with `--api --policy`, an active independent verifier, and an exact eligible model. Pass the public client policy containing `authority`, `image_sha256`, `weights_sha256` and `grants_file`. Prefer an absolute grants path. The benchmark checks the client's local configuration and currently published approvals before any inference request.

The following example explicitly enables real traffic.

```sh
./bin/privatebench --run --url http://127.0.0.1:8988 \
  --policy policy.json --model "$MODEL" \
  --duration 60s --concurrency 4 --calls 64 --max-tokens 256
```

* Use a literal HTTP loopback origin with an explicit port. Proxies and redirects are disabled. The client and its local policy files must be trusted.
* Dispatch ends after the first of the requested window (1 second to 24 hours), attempt cap (1 to 1,000,000), or a failed request. There are 1 to 32 workers and no application retries. Each in-flight request has a 270-second timeout. Wall time includes draining outstanding requests. The output cap is 1 to 4,096 tokens per call.
* Each request asks for SSE, final usage and a signed receipt using `TE: trailers`, `X-Weightlink-Include-Receipt: true` and `X-Weightlink-Provisional: true`. The benchmark discards text. It reads to EOF to obtain the receipt trailer, then checks the provider signature, counters, model, session, timestamps, independent verifier signature and current grant membership. The local clock must be synchronized. Receipts dated before request start are rejected. Simulation and duplicate receipt IDs are rejected.
* The JSON report separates provisional first-content latency from buffered replay. Provisional streams require a receipt trailer. Verified buffered responses may carry the receipt in either a trailer or a header. A run with zero `provisional_streams` supplies no live first-content measurement.
* Percentiles use nearest rank across accepted calls. Total latency includes local verification. Completion throughput counts output tokens only. Total throughput includes prompt and completion tokens, with cached input counted once. Rates use the measured wall interval after preflight. Failures return nonzero. A partial report has `ok: false` and excludes failed requests from totals. Preflight failures produce no throughput report.

The workload is one generated prompt template with a random tag per request. Results depend on caching, batching, scheduling, engine settings and network conditions. Receipts authenticate provider assertions and external approvals. The benchmark cannot verify raw hardware evidence or recompute ciphertext commitments from this plaintext API. It trusts the installed client to check the complete encrypted transcript. ID deduplication applies within one process. Do not extrapolate a short run into a verified daily token total.
