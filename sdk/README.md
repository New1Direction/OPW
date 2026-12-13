# Embedding a Weightlink provider

Use one `*sdk.Provider` per model server. Call `Serve` once per relay with the same provider to share the X25519 session key, replay cache and concurrency limit. Each relay sees its own outstanding jobs. A competing request from another relay can receive `rate-limit` even when a listing showed free slots.

## Try the simulator

This example needs Go 1.26.12. It makes no model calls. Both the registration and the signed receipts identify a simulation. The sample digest describes the fixture.

From the repository root, start a local relay with `go run . relay`. Leave it running. In a second terminal, save the following program as `example/main.go` under the same Go module and run `go run ./example` from the repository root.

```go
package main

import (
    "context"
    "crypto/sha256"
    "encoding/base64"
    "fmt"
    "log"
    "net/http"
    "os"
    "os/signal"

    pb "weightlink/gen/weightlink/v2"
    "weightlink/sdk"
)

func main() {
    ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
    defer cancel()
    digest := sha256.Sum256([]byte("synthetic provider example"))
    p, err := sdk.New(sdk.Config{
        Registration: &pb.Registration{
            Name: "Example simulation", Model: "demo/fixture",
            WeightsSha256: base64.RawURLEncoding.EncodeToString(digest[:]),
            ContextTokens: 8192, Concurrency: 2,
        },
        Backend: sdk.Sim{},
    })
    if err != nil { log.Fatal(err) }
    fmt.Println("Provider public key", p.Registration().Provider)
    protocols := new(http.Protocols)
    protocols.SetUnencryptedHTTP2(true)
    client := &http.Client{Transport: &http.Transport{Protocols: protocols}}
    if err := p.Serve(ctx, "http://127.0.0.1:8989", client); err != nil && ctx.Err() == nil {
        log.Fatal(err)
    }
}
```

In a third terminal, set `PROVIDER` to the public key printed by the example. Once the listing appears, send a test message. The response should say `Simulated response. No model was run.` Use Control-C in each of the first two terminals to stop the processes.

```sh
go run . list --include-sim
printf '%s' 'Test message' | go run . ask --include-sim --provider "$PROVIDER" --model demo/fixture
```

For a remote HTTP/2 relay use an HTTPS origin and a client configured with `protocols.SetHTTP2(true)` and normal certificate verification. Keep the client timeout unset for the persistent stream. `Serve` retries a broken connection with backoff until the context is canceled. Each interrupted query ends with the connection. For WebSocket relay origins (`wss://`), use the CLI's [transport adapter](../public.go). `Serve` accepts HTTPS or loopback HTTP origins directly.

## Connect an inference backend

Implement `sdk.Backend.Complete` on a concurrency-safe type. Supply a real weights manifest digest, model ID, context limit, concurrency and prices in the registration. Nonzero prices require a [durable credit ledger](../credits/README.md) in `Config.Ledger`. A nil signing key generates a temporary identity. Pass a privately held Ed25519 key for a stable public identity. The SDK always creates a fresh X25519 key at provider startup. Share the public identity with callers independently.

- Honor context cancellation. A query has at most 210 seconds. The backend owns any subprocess or inference cleanup.
- Call `emit` serially for each public UTF-8 text delta and stop on error. An unstreamed backend can omit these calls. Keep private reasoning and diagnostics out of emitted text.
- Return a `wire.Answer` containing the entire emitted text, a finish reason and actual engine usage. Supported reasons are `stop`, `length` and `tool_calls`. Prompt counts already include cached tokens. No receipt can be issued without usage.
- Return tool calls as data. The caller controls argument validation, authorization and execution.
- Use `Config.Allow` for a concurrency-safe, independently verified policy. The SDK checks before joining, before opening the request, during streaming and before releasing the final receipt. Revocation cannot recall provisional text already sent.

Registrations last 120 seconds and renew every 45 seconds. The SDK accepts outstanding references to still-valid older signatures. It reserves authenticated query IDs until the referenced registration expires, with a hard cap of 65,536 live IDs. Only accept a result after verifying the terminal chunk and receipt.

## Fault injection

`sdk.Sim{Delay: d}` waits for the requested duration before emitting three fixed text deltas. Its counters are synthetic. Exclude all simulated receipts from production totals.

| Config.Fault | Effect |
| --- | --- |
| `stall` | Send the first provisional text chunk, then wait for cancellation or deadline |
| `disconnect` | Drop the provider connection and reconnect |
| `rate-limit` | Return a capacity failure |
| `replay` | Repeat the first response chunk |
| `wrong-model` | Change the final receipt's model |
| `bad-signature` | Corrupt the final signature |
| `inflated` | Change the completion count to 4,097 |

The last three faults alter an already signed receipt. The SDK rejects fault configuration on any backend other than `sdk.Sim` or `*sdk.Sim`.
