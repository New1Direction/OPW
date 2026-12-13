# Local notification journal

This Unix reference receiver writes an authenticated notification to a private bbolt database and returns the acknowledgement expected by Weightlink. **It cannot send money or make outbound connections.** Acknowledged notifications appear under `paid` in the sender's internal accounting.

Run from the repository root. Use a new directory and a dedicated key for this local test.

```sh
umask 077
dir=$(mktemp -d)
echo "$dir"
openssl rand -hex 32 > "$dir/payout.key"
go run ./cmd/payoutsink --db "$dir/sink.db" --secret-file "$dir/payout.key"
```

Give the local provider `--payout-url http://127.0.0.1:9011/v1/notifications` and `--payout-secret-file` pointing to the same key file. Use a different database for provider credits. Connecting an existing ledger can acknowledge pending real notifications, so use an isolated test ledger.

The listener accepts only literal loopback IP addresses. Each POST requires the exact compact JSON and HMAC described in [the credit protocol](../../credits/README.md). The ID indexes a durable record. A byte-identical authenticated retry gets the same acknowledgement after restart. A validly signed change under that ID returns HTTP 409. Keep the same journal for every retry.

After stopping the receiver, inspect aggregate notification counts and micro-USD units with `go run ./cmd/payoutsink --summary --db "$dir/sink.db"`. Run the offline tests with `go test -race ./cmd/payoutsink`.
