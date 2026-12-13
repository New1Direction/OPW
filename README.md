# repo.ing · Open weights

**[Browse the model library](https://new1direction.github.io/OPW/)**

Pick a text model, select a GGUF file and use **Download** to retrieve it directly from Hugging Face. Search by model or publisher, filter by file size or task, and save models in your browser. Opening the catalog never requests weights. The site has no account system.

Select a model name to see its original repository, GGUF uploader, license, pinned revision, SHA-256 digest and resumable curl command. Some GGUF files come from community contributors. File size refers to disk space. Check runtime compatibility, memory needs and license terms before use.

### [Download via IPFS](https://new1direction.github.io/OPW/#ipfs)

Use the **IPFS** filter to show only matching builds. **Get via IPFS** opens the file’s content ID, SHA-256 digest, public Filebase gateway download, and a command for [Kubo](https://docs.ipfs.tech/install/command-line/). The gateway sees your IP address and which file you request. If a large download stalls or hits a limit, use the Hugging Face link in the same dialog. Check the file’s SHA-256 before opening it.

### [Help host](https://new1direction.github.io/OPW/#host)

Choose a storage budget or select models individually. Review each license, manifest and pair of pin commands before running them on your own IPFS node. The site never runs the commands. Pinning downloads the whole folder, including notices and supporting files, plus the manifest. Allow extra space for IPFS overhead. Leave your node online to serve other people. This uses upload bandwidth and can [expose your IP address, peer ID and content IDs](https://docs.ipfs.tech/concepts/privacy-and-encryption/). No GPU is required.

The [6529 registry](https://6529.io/ai/models/pinned) supplies the identifiers. [Our snapshot](docs/ipfs.json) covers five Apache 2.0 bundles with exact GGUF matches by filename, size and published SHA-256. A CID identifies content and does not guarantee a peer is available.

### Check or update the catalog

Edit [models.json](docs/models.json) using existing entries as examples. Each file must be a standalone text GGUF in a public repository at an immutable commit. Keep split archives and vision adapters out of the single-file list.

```sh
python3 -B scripts/check-models.py
python3 -B scripts/check-models.py --online
python3 -B scripts/check-ipfs.py
python3 -B scripts/check-ipfs.py --online
./node_modules/.bin/playwright test --config e2e/catalog.config.mjs
python3 -m http.server 8080 --bind 127.0.0.1 --directory docs
```

The online check reads Hugging Face repository metadata and makes anonymous HEAD requests through the download redirects. It compares sizes and published hashes without transferring or executing weights. For independent verification after downloading, use `shasum -a 256 "model.gguf"` on macOS or `sha256sum "model.gguf"` on Linux and compare all 64 hexadecimal characters.

The IPFS check compares the reviewed snapshot against the catalog. Its online mode also checks a pinned 6529 registry revision, manifest digests, license metadata and CID table. It never fetches weight files. Regenerate the reviewed snapshot with `python3 -B scripts/check-ipfs.py --online --write`. When adding a bundle, review pinning rights and update the allowlist, registry revision and snapshot hashes in the checker and [IPFS module](docs/ipfs.js) together. The browser tests use local Chromium with external requests blocked.

## Weightlink v2 · Separate protocol preview

Weightlink lets a client send an encrypted request through a relay to a provider running an existing text model. Clients can use the protocol without a Weightlink account. The provider opens an outbound connection and signs the final usage receipt.

**[Try the browser lab](https://new1direction.github.io/OPW/lab.html)** · [Download the node](https://github.com/New1Direction/OPW/releases) · [Read the protocol](PROTOCOL.md)

This is a **developer preview**. The browser lab runs a client, a relay transcript and a simulated provider in one tab. It uses the Go protocol compiled to WebAssembly. Edit the example, select **Encrypt & send**, then try **Flip a bit**. The test changes the encrypted request and shows the provider rejecting it. All replies are simulated. The site serves static files only.

There is no hosted inference service, permanent public relay pair, verified hardware deployment or funded payments service included here. No model is downloaded by the node.

## Run the node

Download the node archive from the [preview release](https://github.com/New1Direction/OPW/releases), verify its SHA-256 digest against the published checksum and extract it. Use these commands from the extracted directory.

| Platform | Start the local console |
| --- | --- |
| Apple silicon | `./bin/weightlink-v2 node --open` |
| Linux x86-64 | `./bin/weightlink-v2-linux-amd64 node` and open the printed link on that machine |

Select **Run simulation** for an isolated encrypted exchange. Select **Stop node** to end the session and stop the terminal process with Control-C. Closing the browser alone leaves the process running. Keep the full console link private. It controls your local instance.

Opening the [operator console](nodeui/README.md) reads hardware information and checks for installed engines on loopback ports 11434 and 8000. It starts idle. For a local chat simulator without engine discovery, replace `node` with `lab`. The binaries are preview builds without Apple notarization.

## Connect a provider

1. Set up [two independent relays](operations/relay-pair/README.md) or obtain trusted relay origins. The GitHub Pages URL cannot route requests. The optional `Public Relays.command` exposes temporary test relays through a third party. It is separate from the local simulation.
2. On the provider machine, run an existing compatible engine on loopback. In **Set up sharing**, check the exact model, relay origins, worker limit and request budget. Confirm sharing only when you intend to accept work from users of those relays. Check engine logging, forwarding and model licensing first.
3. Give the client the provider's full public key through an independent channel. The client should pin it or use an independently established [verification policy](operations/verification.md). Start with synthetic, non-sensitive messages.

**Who can read a prompt?** A standard provider and its backend see the message. An honest client encrypts to the selected provider key. A relay can observe network addresses, model selection, sizes, timing, prices and usage. A provider signature authenticates a key. It does not establish model identity or hardware isolation. The browser code itself must be trusted.

| Component | What to inspect |
| --- | --- |
| Request and reply encryption | [HPKE and stream processing](protocol/stream.go), [receipt verification](protocol/transcript.go), [browser client](web/network.ts) |
| Provider service | [SDK](sdk/README.md), [console](nodeui/README.md), [engine adapter](engine) |
| Confidential mode | [AMD SEV-SNP and NVIDIA evidence](attest/snp/JOINT.md), [deployment limitations](operations/verification.md). A hardware trial and independent custody validation are still required. |
| Accounting | [Single-use credits, reservations and refunds](credits/README.md), [notification receiver](cmd/payoutsink/README.md), [audit journal](korg/README.md). Internal balances are unfunded. No money moves. |
| Performance | [Gated inference benchmark](cmd/privatebench/README.md), [capacity planner](operations/capacity.html). Synthetic receipts count as zero production tokens. |

## Build and test

Use Go 1.26.12, Node.js 22+, npm, Python 3 and `shasum`. The race tests require a C toolchain. The normal Go build embeds the checked-in web client. Run `npm run build` after editing that client.

```sh
git clone https://github.com/New1Direction/OPW.git
cd OPW
./scripts/build.sh
./bin/weightlink-v2 rehearse
./bin/weightlink-v2 node
```

The build creates native tools, Linux x86-64 tools and `SHA256SUMS`. macOS launchers require this build when using the source tree. To rebuild the browser lab and run the test suite with simulated traffic, use the following commands.

```sh
npm ci --ignore-scripts
./scripts/check.sh
# Optional browser integration test with Chromium installed for Playwright
npm run e2e -- --project=chromium
```

For just the [browser lab](cmd/browserlab), run `./scripts/build-lab.sh` and `node --test cmd/browserlab/browserlab.test.mjs`, then serve `docs/` with `python3 -m http.server 8080 --bind 127.0.0.1 --directory docs`. The browser test can also use a locally installed Chromium executable via `WL_CHROMIUM_PATH`.

Keep keys, credentials, databases, approval files, evidence and logs outside the repository. The interoperability tests generate new disposable keys in a private temporary directory. Review [security reporting](SECURITY.md) and [third-party notices](THIRD_PARTY.txt).
