import { item } from "./fixture.mjs";
import assert from "node:assert/strict";
import { once } from "node:events";
import { createServer } from "node:http";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import { withBitswap } from "@helia/bitswap";
import { withLibp2pLight } from "@helia/libp2p/light";
import { identify } from "@libp2p/identify";
import { noise } from "@libp2p/noise";
import { webSockets } from "@libp2p/websockets";
import { yamux } from "@libp2p/yamux";
import { chromium } from "@playwright/test";
import { build } from "esbuild";
import { createHeliaLight } from "helia/light";
import { CID } from "multiformats/cid";
import { sha256 } from "multiformats/hashes/sha2";

// Same two-leaf UnixFS fixture as import.test.mjs. Only the input fetches
// are simulated. The receiver has no HTTP broker, DHT or discovery service.
const fixture = `
  import { createPeer } from "./peer.js";
  import { runSession } from "./session.js";
  import { identify } from "@libp2p/identify";
  import { webSockets } from "@libp2p/websockets";
  import { multiaddr } from "@multiformats/multiaddr";
  import { CID } from "multiformats/cid";
  import { sha256 } from "multiformats/hashes/sha2";
  import * as raw from "multiformats/codecs/raw";

  window.startHost = async address => {
    const payload = new Uint8Array(1048576 + 31).fill(165);
    const readme = new TextEncoder().encode("hello world\\n");
    const item = ${JSON.stringify(item)};
    const [weight, note] = item.files;
    const fetcher = async url => {
      if (url.endsWith("/fixture.json")) return new Response("{}");
      if (url.includes("fixture.bin")) return new Response(payload);
      if (url.includes("README.txt")) return new Response(readme);
      throw new Error("Unexpected request");
    };
    let node;
    const create = store => node = createPeer(store, {
      addresses: { listen: [] },
      peerDiscovery: [],
      transports: [webSockets()],
      services: { identify: identify() },
      connectionGater: {
        denyDialMultiaddr: ma => !ma.toString().startsWith("/ip4/127.0.0.1/tcp/")
      }
    });
    const controller = new AbortController();
    const phases = new Set();
    const ready = Promise.withResolvers();
    const report = event => {
      phases.add(event.phase);
      if (event.phase === "network") ready.resolve(event);
    };
    const db = "synthetic-blocks";
    const session = runSession([item], db, controller.signal, report, create, fetcher);
    window.stopHost = async () => {
      controller.abort();
      await session;
      // Deletion would be blocked if the session kept IndexedDB open.
      await new Promise((resolve, reject) => {
        const request = indexedDB.deleteDatabase(db);
        request.onsuccess = resolve;
        request.onerror = request.onblocked = () => reject(new Error("Database not released"));
      });
      return node.status;
    };
    const network = await Promise.race([ready.promise, session]);
    const leaf = async part => CID.createV1(raw.code, await sha256.digest(part)).toString();
    const ids = [item.folder, item.manifest, weight.cid, note.cid,
      await leaf(payload.subarray(0,1048576)), await leaf(payload.subarray(1048576))];
    for (const id of ids) {
      if (!await node.pins.isPinned(CID.parse(id))) throw new Error("Unpinned " + id);
    }
    await node.libp2p.dial(multiaddr(address), { signal: AbortSignal.timeout(5000) });
    return { ids, peer: node.libp2p.peerId.toCID().toString(), phases: [...phases], network };
  };
`;

test("a browser session verifies, pins and serves a folder over loopback Bitswap, then stops", {timeout: 30000}, async t => {
  const receiver = withBitswap(withLibp2pLight(createHeliaLight(), {
    addresses: { listen: ["/ip4/127.0.0.1/tcp/0/ws"] },
    transports: [webSockets()],
    connectionEncrypters: [noise()],
    streamMuxers: [yamux()],
    services: { identify: identify() }
  }));
  t.after(() => receiver.stop());
  await receiver.start();
  const [address] = receiver.libp2p.getMultiaddrs();
  assert.match(address.toString(), /^\/ip4\/127\.0\.0\.1\/tcp\/\d+\/ws\/p2p\//);

  const result = await build({
    stdin: {contents: fixture, resolveDir: fileURLToPath(new URL(".", import.meta.url))},
    bundle: true, write: false, platform: "browser", format: "iife"
  });
  const server = createServer((req, res) => {
    res.setHeader("Content-Security-Policy", "default-src 'none'; script-src 'self'; connect-src ws://127.0.0.1:*");
    if (req.url === "/") {
      res.setHeader("Content-Type", "text/html");
      res.end('<script src="/fixture.js"></script>');
    } else if (req.url === "/fixture.js") {
      res.setHeader("Content-Type", "text/javascript");
      res.end(result.outputFiles[0].contents);
    } else {
      res.writeHead(404).end();
    }
  });
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  t.after(() => server.close());
  const browser = await chromium.launch({executablePath: process.env.WL_CHROMIUM_PATH, timeout: 8000});
  t.after(() => browser.close());
  const page = await browser.newPage({acceptDownloads: false, serviceWorkers: "block"});
  await page.goto("http://127.0.0.1:" + server.address().port, {timeout: 5000});
  const signal = AbortSignal.timeout(12000);
  const identified = once(receiver.libp2p, "peer:identify", {signal});
  const [host] = await Promise.all([
    page.evaluate(address => window.startHost(address), address.toString()), identified
  ]);
  assert.deepEqual(host.phases, ["download","pinning","connecting","network"]);
  assert.equal(host.network.roots, 3);
  assert.equal(host.network.announced, 0);
  const lengths = [];
  for (const id of host.ids) {
    const cid = CID.parse(id);
    assert.equal(await receiver.blockstore.has(cid), false);
    const chunks = [];
    let source;
    const onProgress = event => {
      if (event.type === "helia:block-broker:receive-block") source = event.detail;
    };
    for await (const block of receiver.blockstore.get(cid, {signal, onProgress})) chunks.push(block);
    const bytes = Buffer.concat(chunks);
    lengths.push(bytes.length);
    assert.ok(cid.equals(CID.createV1(cid.code, await sha256.digest(bytes))));
    assert.equal(source?.broker, "bitswap");
    assert.equal(source?.provider.toString(), host.peer);
  }
  assert.deepEqual(lengths, [115, 2, 104, 12, 1048576, 31]);
  assert.equal(await page.evaluate(() => window.stopHost()), "stopped");
});
