# Weightlink v2 protocol

The [protobuf schema](proto/weightlink/v2/network.proto) defines the ConnectRPC service `weightlink.v2.NetworkService`. The provider opens a bidirectional HTTP/2 `Serve` stream to a relay. Clients use unary `List` for discovery and server-streaming `Generate` for one encrypted exchange. The reference relay caps individual messages at 1 MiB. Use TLS outside loopback.

## Encoding

- `B(x)` is canonical unpadded base64url of bytes. Public keys and SHA-256 digests encode 32 bytes, Ed25519 signatures encode 64. The protobuf `bytes` fields carry raw bytes.
- `F(s1,…,sn)` concatenates `uint32_be(length(UTF8(s))) || UTF8(s)` for each string, in order, without Unicode normalization. Supply encoded fields as their exact text. Convert integers to shortest decimal strings and booleans to `"1"` or `"0"`. Preserve 64-bit precision with JavaScript `bigint`.
- `H(...)` means `B(SHA256(F(...)))`. Sign the specified bytes directly with Ed25519, then apply `B` to the signature. All times are whole Unix seconds. Draw keys, IDs and nonces from a cryptographically secure random generator.

## Provider registration

The relay sends a fresh 16-byte challenge encoded with `B`. The provider replies with `Join`. Its registration contains the provider's Ed25519 public key, a session X25519 public key, the declared SHA-256 of the weights manifest and the following signed terms.

| Field | Accepted values |
| --- | --- |
| `name`, `model` | 1–96 and 1–256 UTF-8 bytes respectively. Use Unicode letters, marks, numbers, punctuation, symbols and interior ASCII spaces. |
| `context_tokens`, `concurrency` | 1–16,777,216 and 1–128 |
| `input_price`, `output_price` | 0–10¹² micro-USD per million prompt or generated tokens |
| `sequence` | 1–2⁶³−1 |
| `expires` | `now < expires <= now + 330`, allowing 30 seconds of skew |
| `simulation` | True for a simulated workload |

Verify both signatures under `provider`.

```text
registration.signature signs
  F("weightlink/2/register", provider, name, encryption_key, model,
    weights_sha256, context_tokens, concurrency, input_price, output_price,
    sequence, expires, simulation)

join.proof signs
  F("weightlink/2/join", registration.signature, challenge.nonce)
```

The relay acknowledges with `Ready(sequence)`. Renew on the same stream using its challenge and a strictly greater sequence. Only sequence, expiry and signature can change. The SDK uses 120-second leases and refreshes every 45 seconds. An earlier unexpired signature can remain routable during renewal. Reply to each `Ping` with a `Pong` carrying the same nonce.

Check the signature and expiry of each listing before use. The relay supplies `available` separately, from zero through the signed concurrency. Apply provider pins, price ceilings, simulation and verifier policy locally.

## Query

Create a fresh 16-byte `id` encoded with `B`. Copy `provider`, `encryption_key`, `model` and `registration_signature` from the selected registration. Create a fresh RFC 9180 HPKE Base context using the decoded X25519 key, DHKEM(X25519, HKDF-SHA256) `0x0020`, HKDF-SHA256 `0x0001` and AES-128-GCM `0x0001`.

```text
info = F("weightlink/2/query", id, provider, encryption_key, model,
         registration_signature)
encapsulated = HPKE encapsulation (32 bytes)
ciphertext = sender.Seal(empty AAD, UTF8(JSON(chat)))
K = context.Export(UTF8("weightlink/2/response"), 16)
I = H("weightlink/2/input", id, provider, encryption_key, model,
      registration_signature, B(encapsulated), B(ciphertext))
```

Plaintext is one [wire.Chat](wire/wire.go) object up to 320 KiB. The ciphertext includes HPKE's 16-byte tag. Use 1–64 messages, up to 48 KiB total message content, and `max_tokens` from 1 through 4096, below the provider's context limit. The [validation rules](wire/agent.go) also cover sampling options, function declarations and tool histories.

The relay and provider match all routing fields to the same live registration. The provider opens the query with empty AAD and derives the same `K`. Reject duplicate IDs through registration expiry, including across relays serving the same provider. HPKE alone permits replay.

## Ordered response

Start with `P = I` and index `i = 0`. Every chunk repeats the query ID. Generate a fresh random 12-byte nonce per chunk. Concatenate the nonce, AES-128-GCM ciphertext and 16-byte tag in the chunk's `ciphertext` field.

```text
AAD = F("weightlink/2/chunk", id, i, final, P)
chunk.ciphertext = nonce || AES-GCM-Seal(K, nonce, plaintext, AAD)
P = H("weightlink/2/output", P, i, final, B(chunk.ciphertext))
i = i + 1
```

Accept up to 8,192 nonempty UTF-8 text deltas totaling at most 96 KiB. The single final chunk encrypts a complete [wire.Answer](wire/wire.go) JSON object up to 608 KiB. Its `content` must equal all prior deltas concatenated when any were sent. With zero deltas the final answer carries the entire result. Display the text once. Text finishes with `stop` or `length`. The Go path also accepts requested `tool_calls` subject to the original tool selection. The browser path accepts text only.

Only the final chunk carries a public receipt. After folding that chunk into `P`, verify the provider signature over the following bytes.

```text
F("weightlink/2/receipt", id, provider, encryption_key, model, I, P,
  finished, prompt_tokens, completion_tokens, cached_tokens, simulation)
```

Match the registration, query ID, simulation flag, `input_hash = I`, `output_hash = P` and `now − 60 <= finished <= now + 30`. The three integer counts must exactly match the encrypted `usage`. Prompt counts range from 1 through 131,072, completion counts from 1 through the requested limit, and cached counts from zero through the prompt count. Cached tokens are included in prompt tokens.

Require contiguous indices, authenticated chunks, exactly one valid final receipt and clean RPC completion. A failure, cancellation, missing final chunk or trailing data invalidates the result. Treat earlier deltas as provisional. Archived `VerifyReceipt` checks the statement's structure and signature. Live freshness and transcript matching require the exchange itself.

## Optional independent approval

The [binding socket](binding.go) accepts a separate 32-byte verifier challenge as `B` text followed by LF. The provider signs `M` and returns a commitment for an independent verifier. The [approval policy](trust.go) pins that verifier's distinct Ed25519 key and both workload digests.

```text
M = F("weightlink/2/key-binding", challenge, authority, provider,
      encryption_key, model, image_sha256, weights_sha256)
commitment_sha256 = H("weightlink/2/attestation-input", B(M), binding.signature)

authority signature covers
  F("weightlink/2/cpu-gpu-approval", provider, encryption_key, model,
    image_sha256, weights_sha256, evidence_sha256, from, until)
```

Require an approved, nonsimulated session. A grant lasts at most 600 seconds. At completion one grant must cover both current time and receipt time in `[from, until)`. The verifier must independently check hardware evidence, workload and key custody. Ordinary software can produce a binding.

For the optional AMD SNP profile, the entire 64-byte REPORT_DATA must equal the decoded 32-byte commitment followed by 32 zero bytes. The independent verifier must pin the expected 48-byte guest launch measurement separately, track challenge freshness, check the measured workload and verify co-resident accelerator evidence. The standalone CPU checker cannot issue a grant. The online validator only checks the signed external decision. See the [verification procedure and its limits](operations/verification.md).

Browser gateways bind each local Connect request and approval lookup to a random process instance returned by `/config.json` in the `X-Weightlink-Instance` header. This prevents a stale tab from sending to a replacement gateway on the same port. This local value is public, confers no user identity and does not travel to the relay.

## Trust and interoperability

The provider and its backend see plaintext. The relay sees network metadata, terms, timing, sizes and signed usage. A party controlling browser code can read messages. Compromise of a session X25519 key can expose recorded queries and responses under it. A receipt authenticates the provider's claims. It cannot independently establish the model executed, actual compute consumed, honest counters or settlement.

The [browser interoperability test](web/interop.test.mjs) asks the [Go fixture generator](protocol/vector_test.go) to write a simulated exchange, disposable X25519 and response keys and a fixture clock to a private temporary directory. The test removes this directory after use. Decode protobuf objects with standard ProtoJSON rules, including padded standard base64 for byte fields and stringified 64-bit integers. Use `B` for the fixture's separate `provider_private` and `response_key` fields. With Go and the npm dependencies installed, run these checks from the module root.

```sh
go test -count=1 ./protocol
npm test
```

## Node extensions

The encrypted `Chat` object optionally includes `spend`, a canonical 32-byte base64url proof derived by [SpendSecret](credits/store.go). The bearer owner token never belongs in the query. The provider reserves the proof against a signed offer and query ID after decryption. It clears the proof before engine invocation. Priced sessions emit only a final encrypted answer after local settlement. A failed request cannot reuse the submitted proof. The owner redeems any positive balance for a fresh token. These rules do not change the registration or receipt signature formats.

The [two-host relay kit](operations/relay-pair/README.md) carries the same HTTP/2 RPCs through a binary TLS WebSocket. Supply a `wss://` origin to the native CLI. Its [transport adapter](public.go) adds the path `/weightlink/v2/socket` and uses subprotocol `weightlink.h2.v2`. The socket carries a single HTTP/2 connection, with no arbitrary destination and no fallback route. The public listener also exposes `GET /healthz`. Browser chat uses the installed local bridge. A TLS forwarder can read outer frames and metadata.

For benchmark use, an approved text-only `stream:true` request can send `X-Weightlink-Include-Receipt: true`, `X-Weightlink-Provisional: true` and exactly `TE: trailers`. The client can then emit provisional text before the terminal signed receipt. The receiver must consume the stream to EOF and validate the receipt in the `X-Weightlink-Receipt` trailer for live content. A fully buffered verified response can use the same field as a normal response header. Missing receipts, revocation or failed validation invalidate the run. The [benchmark](cmd/privatebench/README.md) documents its acceptance criteria.

The [joint verifier](attest/snp/JOINT.md) imposes a stricter 120-second maximum grant term on top of the general v2 grant envelope. Its pinned profile requires AMD SNP report data equal to the 32-byte binding commitment followed by 32 zero bytes. The GPU nonce equals the commitment in lowercase hexadecimal. The signed response binds the selected provider and X25519 key, model, image and manifest to a one-use verifier challenge.
