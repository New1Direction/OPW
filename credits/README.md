# Local prepaid credits

A single operator issues prepaid accounting units to one provider identity per database. One unit is one micro-USD of internal credit. Issuance records a local obligation. Operators must record any actual funding, redemption for cash, taxation and external transfers separately. A webhook acknowledgement confirms only that a receiver acknowledged the event.

## Custody and charging

1. Open an owner-controlled local directory on Unix. Use a dedicated database path inside it. The ledger opens a regular 0600 file with one hard link, checks ownership, refuses a final symlink and acquires an exclusive bbolt lock. Keep the directory private and the host clock accurate. Retain secure backups. Restoring an older backup can undo replay protection and requires independent reconciliation before continuing.
2. The first issuance pins the provider public key. Use `IssueCapped(provider, model, amount, expires, maxIn, maxOut)` for an exact model and explicit rate ceilings. `Issue` permits the maximum protocol rates. Keep the original random 32-byte base64url capability confidential and retain it until the balance is reclaimed. Database records contain only hashes of capabilities and public accounting metadata. There is no account lookup if the owner loses the original.
3. Derive `SpendSecret(token)` on the client. Send only that proof in the sealed request. Anyone with it can spend the credit once and cannot reclaim change. Never send it to a model backend or log it. The SDK must call `Reserve(proof, r, q, now)` after authenticated decryption and before any inference. The store checks registration signature, provider, model, session key, query ID, terms, expiry and available balance. It rejects simulations. The entire balance goes on hold. Only one transaction can claim the capability or query ID.
4. Call `Settle(receipt)` before releasing the final answer. This checks the public signing key, Ed25519 signature, query commitment, session, model, context size, timing and simulation flag. A provider signature authenticates the operator's usage claim. It cannot prove what hardware, model or counters an operator used. The application verifies the encrypted response transcript. A charge and pending notification commit in one write transaction. A repeated identical settlement is harmless. A client disconnect after commit can still leave a valid charge.
5. On every unsuccessful path after a successful reservation, call `Refund(queryID)`. A refund cannot reverse an existing settlement. A reservation may settle for up to 240 seconds after it began. Later, the original owner can reclaim a timed-out reservation directly with `Redeem`. On exclusive reopen all interrupted holds without a committed receipt become refundable. A completed or refunded proof cannot be spent again.
6. `Redeem(original)` atomically rotates positive change or a refund into a fresh capability with identical rate ceilings, model and expiry. It works once. Save the replacement immediately. A lost response after the rotation commits can strand the replacement. Expiry is in whole Unix seconds. Expired balances cannot be spent or rotated and stay on the books as expired liabilities. Small balances below the minimum hold require a lower-priced registration or operator reconciliation.

## Integer arithmetic and audit

Prices are micro-USD per million tokens. The minimum hold is `ceil(max(input_price, output_price) × min(context_tokens, 135168) / 1000000)`. This covers all permitted usage before any provisional output. The wire limits are 131072 prompt tokens and 4096 completion tokens. The actual charge is `ceil((prompt_tokens × input_price + completion_tokens × output_price) / 1000000)`. Cached tokens are already included in prompt tokens. The combined amount is rounded up once. All calculations use bounded unsigned integers.

`Balances()` and `Snapshot()` expose aggregate accounting without capabilities, query IDs or prompts. `Reconcile()` also verifies archived registrations, signatures and charge computations. These calls scan the database and are intended for administrative use. Accounting fails closed on conservation errors.

- Issued equals available plus reserved plus refundable plus expired plus earned.
- Earned equals paid plus outstanding. Paid counts acknowledged notifications. Outstanding counts pending notifications.

History retains signed receipts, registration terms, query identifiers and cryptographic commitments. Block access to database files and backups. Plan for storage growth and protect against restoration of stale snapshots. This is a single-writer ledger without replication.

## Optional outbox delivery

Run `Payout(ctx, endpoint, secret)` periodically. Each call drains up to 128 entries, stopping at the first error. No ledger transaction spans the HTTP request. Configure an HTTPS endpoint without credentials, query or fragment. Literal loopback IPs also support HTTP for isolated tests. Redirects are refused. Use a random, confidential HMAC key of at least 32 bytes. Each POST has a ten-second timeout.

The compact JSON body has this shape.

```json
{"id":"<stable-id>","provider":"<provider-public-key>","micro_usd":123}
```

The `Idempotency-Key` header equals the body ID. `X-Weightlink-Signature` is the lowercase hexadecimal HMAC-SHA256 using the exact secret bytes over the ID, one LF byte, and the exact HTTP body. Verify this MAC in constant time and validate both IDs. Atomically deduplicate the ID with the receiver's own accounting operation. Both first acceptance and replay must return HTTP 200 with exactly `{"id":"<stable-id>"}` and optional outer whitespace, up to 256 bytes. A bad or missing acknowledgement leaves the event pending. Delivery is at least once. A crash after remote acceptance can repeat the same event. Keep a durable deduplication record at the receiver and reconcile notifications before changing endpoints.

The tests use generated keys, local encrypted messages, temporary databases and an in-memory HTTP transport. No inference or external payments occur.
