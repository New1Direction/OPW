# repo.ing · Open weights

**[Browse the model library](https://weights.repo.ing/)** · [GitHub Pages mirror](https://new1direction.github.io/OPW/)

Pick a text model, select a GGUF file and use **Download** to retrieve it directly from Hugging Face. Search by model or publisher, filter by file size or task, and save models in your browser. Opening the catalog never requests weights. The site has no account system.

**Download & verify** checks the size and SHA-256 against the catalog on your device before saving. With a browser file picker, choose the destination first. Other browsers use temporary storage, then offer **Save verified file**. If the source blocks browser verification or storage is unavailable, an explicitly unverified link may be offered. Use **Check a local file** to verify a copy without uploading it. A mismatch stops the save. External tools and links are outside these checks.

Warnings identify custom code and script or patch filenames across shared folders. They cannot detect malicious content or certify that a matching file is safe. Review the publisher and code before running anything.

Select a model name to see its original repository, GGUF uploader, license, pinned revision, SHA-256 digest and resumable curl command. Some GGUF files come from community contributors. File size refers to disk space. Check runtime compatibility, memory needs and license terms before use.

### [Download via IPFS](https://weights.repo.ing/#ipfs)

The archive lists **297 registry entries** from [6529](https://6529.io/ai/models/pinned), including different versions of the same model. Search by name, publisher or task, then filter by output, access or format. The [snapshot](docs/ipfs.json) contains 170 GGUF, 122 safetensors and 5 GGML builds. Five individual files also match the single-file library by filename, size and published SHA-256.

**269 public entries** have direct IPFS options. Select **Get files** to choose an individual file and see its SHA-256. For split models, collect every required part. The Filebase gateway sees your IP address and requested file. A second gateway is offered for smaller files. Either gateway may rate-limit or time out. Use the [Kubo](https://docs.ipfs.tech/install/command-line/) commands for a single file or the full folder. A shared folder can contain multiple builds. Compare checksums before loading files, follow the original repository’s layout instructions and review any custom code. Registry inclusion does not imply runtime support.

**28 entries require license review.** Select **Review** and find the exact build on 6529. Where 6529 offers access and you are eligible, review and accept the terms there. Paste its folder and manifest IDs back into the dialog. The site checks their combined hash against the registry locally and keeps the pair only in memory for this page session. That check establishes an ID match only. Eligibility and compliance are the user’s responsibility. Some licenses have territory restrictions.

### [Community hosting pool](https://weights.repo.ing/#pool)

**Request a copy.** Select **Connect to relays**. Choose any of the 269 public builds and click **Request preservation**. A relay must acknowledge the signed request before the page calls it published. The model name is public. Requests appear for up to 24 hours. A request cannot guarantee a copy, and relays can drop events or retain them after expiration.

**Volunteer storage.** Choose a budget and click **Volunteer up to 100 MB** or the amount selected. The independent window can wait for a future request. Leave it open and the device awake. It downloads at most one matching folder and one manifest per session, verifies them and shares over IPFS. The default storage limit is 100 MB. Leave space for browser indexes and network overhead. **Stop & clear** cancels pending work and removes temporary files. Closing the host window or quitting the browser ends browser hosting.

**Browser upload limits.** Before volunteering or starting a browser IPFS host, choose a speed and session cap. The default is 2 MB/s and 1 GB per session across all peers. The meter counts bytes reserved for IPFS Bitswap and direct WebRTC uploads, including interrupted writes. Hosting stops and clears its temporary files when the next chunk would exceed the cap or the cap is reached. Other network traffic, protocol overhead, external IPFS nodes and torrent clients are outside these limits.

The queue prefers requests without a recent host report and then older requests. Concurrent volunteers may pick the same model. The client only accepts public identifiers from its integrity-pinned catalog. It counts every file in shared folders and never downloads code or weights from a URL in a request. Gated builds remain excluded even if a local user has entered their IDs.

**Privacy and trust.** The pool and dashboard open without connecting to relays. **Connect to relays** opens a session with three public Nostr relays. Volunteering starts a separate connection that stays open until hosting stops. Relays see IP addresses and can retain signed events. [The client](browser-host/pool-wire.js) generates a new in-memory key for each connection group. No account, real name, credentials or exact storage budget are sent. Requests and volunteer updates use application-specific [NIP-01](https://github.com/nostr-protocol/nips/blob/master/01.md) addressable kind 39429, topic `repo-ing-pool-v1`, and [expiration tags](https://github.com/nostr-protocol/nips/blob/master/40.md). The client also checks expiration locally.

A volunteer reports waiting, copying, local verification or IPFS announcements. Reports are renewed every two minutes and expire after five minutes without renewal. Signatures authenticate the report’s author key only. They cannot prove the user is unique, the model is retrievable, or the volunteer will keep it online. The pool offers no replication guarantee. Signed spam and dishonest reports remain possible. The browser treats reports as hints, bounds event sizes and verification work, and uses a single storage lock.

### [Test hosting without a volunteer](https://github.com/New1Direction/OPW/actions/workflows/yolos-roundtrip.yml)

Maintainers can select **Run workflow** on **main** to test YOLOS Tiny on a temporary standard GitHub runner. This manual test is restricted to the public OPW repository. There is no local install or model download. The workflow has read-only permissions and uploads no artifacts.

One browser submits a signed preservation request. A second browser accepts the assignment, imports the five files from the IPFS gateways and verifies the pinned registry manifest, SHA-256 hashes and IPFS content IDs. The normal hosting session runs with discovery disabled. A fresh IPFS client retrieves every block directly from that browser over Bitswap. A separate browser with no gateway access then checks the complete copy over WebRTC. Each retrieval must verify **26,001,684 bytes in 32 blocks**.

The host and verifier sign a receipt. A fresh dashboard must read it back, count one checked host and return to zero after shutdown. The test checks that the browser database was deleted. Inspect the workflow summary for the result and test receipt ID. All peers and three private relays run on one machine. This cannot establish public reachability, independent ownership or ongoing availability. Test results never credit the public dashboard.

### [Host YOLOS Tiny for the first live integration test](https://weights.repo.ing/#pool/yolos-tiny)

One volunteer can test the direct retrieval path. Open the invitation, choose **Host YOLOS Tiny**, then leave the host window open and the device awake. The link fixes the build even when the request queue changes. Opening the invitation alone never starts a download. The volunteer downloads 26 MB, shares it publicly and may upload another 26 MB per complete check, plus overhead. Peers can see the host’s IP address. **Stop & clear** ends hosting.

Until **December 14, 2026 at 11:19 AM Pacific**, that button also opts the session into a [time-limited integration test](https://github.com/New1Direction/OPW/actions/workflows/yolos-integration.yml). A standard public GitHub-hosted Linux runner checks the new software with the first eligible live volunteer. Runs are scheduled about every 15 minutes and may be delayed. Allow 30 minutes or more. A successful full check produces a signed receipt. Ordinary pool sessions remain outside the pilot. The dedicated invitation still hosts the model after the test window closes.

The [test](browser-host/pilot/check.js) requires a fresh signed opt-in. It tests one unchecked host per run, using the same browser transfer and verification code as the dashboard. It pins the catalog, build, folder, manifest, **26,001,684 bytes** and **32 blocks**. It never executes model code, fetches from a gateway, uploads artifacts or saves weights. Only public IPv4 UDP candidates are eligible for the automated WebRTC connection. Restrictive networks or unavailable relays can prevent a check. An idle run can finish green while still waiting for a volunteer.

**Verify the result.** Open [Hosts and receipts](https://weights.repo.ing/#preservation/yolos-tiny) for YOLOS Tiny. For an automated check, follow the reported run link and match its receipt ID to the **Verified** entry in the GitHub job summary. A signed reference to a run alone cannot authenticate GitHub. The test requires a positive relay acknowledgment and a fresh subscription that reads back the same receipt. A separate job disables only this pilot workflow on the first confirmed pass or expiry. The test job has read-only repository permissions, uses no account secrets and runs only on this public repository’s main branch.

### [Preservation dashboard](https://weights.repo.ing/#preservation)

Browse 269 public builds, filter by **Ready to check** or **In queue**, or open a [specific build](https://weights.repo.ing/#preservation/yolos-tiny). Select **Connect to relays** to read the live queue and coverage metadata. A volunteer who has finished local checks can answer one direct retrieval at a time while the host window stays open. This can consume the full folder’s worth of upload bandwidth on each check.

On a separate device choose **Check host**, review the size and licenses, then **Download & check**. This transfers the entire folder, including sibling files and notices, plus the selected manifest. The [verifier](browser-host/retrieval.js) checks each IPFS block, the folder layout, paths, lengths and whole-file SHA-256 digests. It discards the bytes as it goes. The [direct channel](browser-host/channel.js) reads only the selected host’s local blockstore. It never falls back to a gateway, another peer or a verifier cache. Closing the dialog cancels the transfer. Local checks, aborted transfers and failures earn no coverage.

| Pool status | Active host keys with a recent full check |
| --- | --- |
| At risk | 0 |
| Vulnerable | 1 |
| Replicated | 2 |
| Resilient | 3 or more |

**What counts.** Both session keys sign a [receipt](browser-host/proof.js) bound to the two parties, a fresh challenge, the catalog build, folder and manifest CIDs, expected byte and block totals and completion time. Clients verify both signatures and deduplicate by build and host. Receipts count for up to 24 hours with a matching current host report. Stopping or missing a five-minute renewal window removes the host from coverage. A fully disconnected dashboard shows unavailable coverage. Relay retention, delivery, query limits and filtering can affect the counts.

**Limits.** A browser profile cannot host and verify concurrently. One person can still control several keys or fabricate a report using cooperating signers. A receipt records their claim about a past transfer. It cannot establish distinct owners, durable storage, reachability over general IPFS or availability after the host stops. These ratings describe this pool only.

**Privacy.** The [connection setup](browser-host/mailbox.js) encrypts WebRTC offers and answers for the addressed session over the pool relays. Session keys, timing, model identifiers and successful receipts are public. WebRTC peers and the Cloudflare STUN service can see IP addresses. There is no TURN fallback, so some network pairs cannot connect. No account, paid backend or automatic model downloads are needed to view coverage.

### [Help host](https://weights.repo.ing/#host)

Click **Start hosting** to share the default 26 MB folder, or select other builds first. With **Host window** selected, wait for the message that you can close the catalog tab. The small window now owns the download, storage and IPFS connection. You can minimize it. Leave that window open and your device awake. No installation, terminal, GPU or account is needed.

If a pop-up is blocked, allow it for this site or choose **This tab**. That option ends when you close the catalog tab. The site never switches modes or starts a download automatically. Opening the host window directly or restoring it after a restart leaves it idle.

Review each license and its redistribution terms, including sibling builds in shared folders. Presets fill the selected budget with public models. Changing the GB field preserves your selection.

In either browser mode, the browser fetches manifests from GitHub and files from IPFS gateways. It checks byte counts, SHA-256 hashes and IPFS content IDs, then pins the verified data in temporary browser storage and starts a Helia node. It never executes model code. Gateways can see requests. Hosting uses disk space and upload bandwidth and can [expose your IP address, peer ID and content IDs](https://docs.ipfs.tech/concepts/privacy-and-encryption/).

**Sharing on IPFS** means the node has a relay address and has sent at least one provider announcement. Peer discovery, relay availability and downloads depend on network conditions. Browsers can pause background windows. **Stop & clear files** ends the session and removes the temporary copy. Closing or reloading the window or tab that runs the node ends sharing. If cleanup is interrupted, the next visit tries to clear leftover blocks.

**To keep hosting on IPFS with the browser closed**, use an existing IPFS node. Select **IPFS app → Download IPFS list**. The text file contains one content ID per line, deduplicated across all selected folders and manifests. Keep the list private if it includes restricted IDs. In a [WebUI with bulk import](https://github.com/ipfs/ipfs-webui/blob/main/src/files/modals/bulk-import-modal/bulk-import-modal.tsx), import the list into a new empty folder, check the item count, then explicitly pin that folder to the local node. Wait for pinning to finish and keep the node running. The site never contacts your node or verifies its pins.

**Advanced · Kubo pin commands** is also available for people running the command-line client. All public entries need about **5.88 TB** before overhead, with 203 distinct folders and 269 manifests. Shared folders count once. Actual disk usage depends on block sharing and IPFS settings.

To rebuild the browser client, install the repository’s test dependencies and Playwright Chromium first, then run the following from the repository root. The peer test closes the catalog before retrieving synthetic blocks from the host window over loopback. Pool tests exchange signed messages through in-memory relays and use synthetic files. The browser suite runs a complete 26,001,684-byte synthetic WebRTC transfer, checks the receipt in a third profile, and exercises cancellation, corruption and stop. No test publishes a real request.

```sh
cd browser-host
npm ci --ignore-scripts
npm run build
npm test
cd ..
node_modules/.bin/playwright test -c e2e/catalog.config.mjs
```

### [Seed with a torrent app](https://weights.repo.ing/#seed)

Select **Open magnet** to hand a build to an existing torrent app. The browser or app may ask for confirmation. Once the app accepts the transfer, you can quit the browser. Keep the app running and seeding enabled. If the link does nothing, expand **Files, sources and magnet** and paste the magnet into your client. This shares the model over BitTorrent. It does not pin an IPFS folder. Peers, trackers and web seeds may see your IP address.

The first [snapshot](docs/torrents.json) lists five matches from [Pirate Face](https://pirateface.co/how-it-works). **Fewest seeders** brings models with the lowest reported counts to the top. Counts are dated observations. To recruit a volunteer, choose **Copy invite** on any torrent or select a single public IPFS build. Invitations contain only the site address, a hosting mode and a public build name. The recipient chooses whether to share.

The catalog only links public, ungated builds with a matching file inventory. The checker compares each file’s path, published SHA-256 and size with 6529, checks the torrent info hashes and compares weight checksums with the pinned Hugging Face revision. It does not retrieve weights. A torrent info hash authenticates torrent metadata. Compare downloaded files with the published SHA-256 values before using them. Review the license and retain all required notices.

The website reads a local, integrity-pinned snapshot. It constructs magnets with fixed tracker and web seed destinations and never receives a Pirate Face account key or connects to a torrent client’s control interface. Browsing the catalog makes no request to a tracker. Availability and successful seeding depend on the client and the network.

### Check or update the catalog

Edit [models.json](docs/models.json) using existing entries as examples. Each file must be a standalone text GGUF in a public repository at an immutable commit. Keep split archives and vision adapters out of the single-file list.

```sh
python3 -B scripts/check-models.py
python3 -B scripts/check-models.py --online
python3 -B scripts/check-ipfs.py
python3 -B scripts/check-ipfs.py --online
python3 -B scripts/test_torrent_descriptor.py
python3 -B scripts/check-torrents.py
python3 -B scripts/check-torrents.py --online
./node_modules/.bin/playwright test --config e2e/catalog.config.mjs
python3 -m http.server 8080 --bind 127.0.0.1 --directory docs
```

The online check reads Hugging Face repository metadata and makes anonymous HEAD requests through the download redirects. It compares sizes and published hashes without transferring or executing weights. When editing `models.json`, update its SHA-256 integrity pin in `docs/catalog.js`. The offline check requires a match. For independent verification after downloading, use `shasum -a 256 "model.gguf"` on macOS or `sha256sum "model.gguf"` on Linux and compare all 64 hexadecimal characters.

To refresh torrent candidates, use a fresh metadata cache outside the repository. Run `python3 -B scripts/check-torrents.py --discover --online --cache /path/to/fresh-cache`. Review skipped builds and matches, then repeat with `--write`, inspect the changes and update the integrity pin in [seeding.js](docs/seeding.js). Only use a cache collected on the observation date. The online check without discovery compares published builds and allows seeder counts to change.

The IPFS check validates the snapshot hash, browser integrity pin and conditional ID redaction. Its online mode also checks a pinned 6529 registry revision, manifest digests, license metadata and CID table. It never fetches weight files. Regenerate the reviewed snapshot with `python3 -B scripts/check-ipfs.py --online --write`. When refreshing the registry, review pinning rights and update the registry revision, counts and snapshot hashes in the checker, interface, tests and [IPFS module](docs/ipfs.js) together. The browser tests use local Chromium with external requests blocked.

## Weightlink v2 · Separate protocol preview

Weightlink lets a client send an encrypted request through a relay to a provider running an existing text model. Clients can use the protocol without a Weightlink account. The provider opens an outbound connection and signs the final usage receipt.

**[Try the browser lab](https://weights.repo.ing/lab.html)** · [Download the node](https://github.com/New1Direction/OPW/releases) · [Read the protocol](PROTOCOL.md)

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
