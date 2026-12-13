# Weightlink Node console

Use the complete private launch link printed by the node process. The console starts idle. Leave the process running while you use it. Closing the browser tab leaves the session running. Use **Stop node** to cancel it. Reloading the tab locks the console until you reopen the launch link.

## Choose what to run

| Mode | What happens |
| --- | --- |
| **Run simulation** | Starts an isolated local relay and a simulated worker. Sends one encrypted test request and stays active until stopped. No public sharing, model inference, or real credits. |
| **Standard** | Connects your existing engine to the listed relays. The local engine receives plaintext. Signatures identify the provider key. They cannot prove hardware or model identity. |
| **Confidential** | Requires an absolute verifier policy path and binding socket path. An independent service must check the evidence and issue a signed approval before sharing begins. The approved workload processes plaintext. The console cannot attest hardware. |

For either real mode, choose **Set up sharing**, check the full settings summary, explicitly authorize inference, then select **Start sharing**. Every user of an accepted relay can potentially send requests. Check your model licence and local inference server's data retention and cloud forwarding settings first.

- Select an installed model and its exact engine URL. In Standard mode, leave the manifest path empty to use the exact installed Ollama tag’s SHA-256 digest. This works for free and priced sessions. The digest is engine-declared metadata. For other engines, or for Confidential mode, supply an absolute manifest file path. Check that it matches the deployed files.
- Add one to eight distinct relay origins. Separate them with commas or line breaks. External relays use HTTPS or WSS. Plain HTTP is limited to loopback.
- Set the worker cap, context token capacity and a positive attempt budget. A failed engine call consumes an attempt. Starting a new session resets the budget. Use streaming only with an engine that reports final usage.
- Only Standard mode supports priced work. Confidential mode requires zero rates and no ledger until keys can be recovered safely. Enter input and output rates separately in micro-USD per million tokens. Zero for both means free access. For priced use, provide an absolute private credits database path ending in `.db`. Credit totals track the internal ledger. Acknowledgement means the notification receiver confirmed an event. It does not establish fiat payment. See the [credit rules](../credits/README.md).
- The session panel shows the last provider and session public keys plus counters supplied by the worker. Check its status and connected relay count before expecting service. A disconnected dashboard cannot confirm whether the node has stopped.

## Local discovery

Opening the authorized console or selecting **Detect again** reads local hardware information and sends read-only `GET /v1/models` requests to `127.0.0.1` ports 11434 and 8000. For servers listing models, the console also checks `GET /api/tags` for installed Ollama digests. Automatic selection requires one exact case-sensitive model name and a 64-digit hexadecimal SHA-256, optionally prefixed by `sha256:`. No default tag or alias is guessed. **Check this engine** can add one explicitly entered `http://127.0.0.1:PORT/v1` endpoint. Requests omit proxies and refuse redirects. No ports are enumerated. Discovery never pulls a model, runs inference, or starts an engine. Obvious cloud tags are filtered. A local endpoint can still forward requests elsewhere.

macOS detection uses sysctl and the display section of system_profiler. Apple silicon shares system RAM with the GPU. Linux detection reads procfs, NVIDIA's installed nvidia-smi utility when available and DRM sysfs. Device names and VRAM counters depend on the installed drivers. Missing readings stay unknown.

The suggested cap starts at one worker. Two are suggested only with at least eight logical CPUs, 32 GiB of system memory and 48 GiB free on a single discrete GPU. This heuristic does not measure model fit, free host memory, context cache size or throughput. Start with a smaller context if memory is tight.

## Integration and checks

`New(start)` returns an embedded HTTP handler. Serve it on an explicit loopback address and port, append `/#` and `site.Token()` to the origin when launching, and defer `site.Close()`. Treat the full URL as an operator credential. The page removes the fragment, holds the credential in memory and supplies it via a custom header. The console also checks the caller, host and request origin. Never reverse proxy this endpoint or expose it to other users.

The host callback implements each mode and must honor cancellation, validate the files and selected model, and enforce policy, pricing and budget. Emit safe status strings only. All numeric event fields form one absolute snapshot. Set `SetMetrics` to publish an all-zero snapshot. The handler suppresses raw callback errors and ignores events from stopped sessions. UI state never contains chat contents or private key material.

From the module root, run the offline checks with no model, local server, browser, or external relay required.

```sh
go test -race ./nodeui
go vet ./nodeui
node --check nodeui/app.js
```
