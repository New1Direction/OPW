import { item } from "./fixture.mjs";
import assert from "node:assert/strict";
import { once } from "node:events";
import { readFile } from "node:fs/promises";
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

// Inject loopback-only networking and the two-leaf fixture at runSession's
// dependency boundary. Exercise the production iframe and host window code.
const fixture = `
  import { createPeer } from "./peer.js";
  import { runSession as run } from "./session.js";
  import { identify } from "@libp2p/identify";
  import { webSockets } from "@libp2p/websockets";
  import { multiaddr } from "@multiformats/multiaddr";
  import { CID } from "multiformats/cid";
  import { sha256 } from "multiformats/hashes/sha2";
  import * as raw from "multiformats/codecs/raw";

  export function runSession(items, db, signal, report, createArg, fetchArg, limiter) {
    const payload = new Uint8Array(1048576 + 31).fill(165);
    const readme = new TextEncoder().encode("hello world\\n");
    const [item] = items;
    const [weight, note] = item.files;
    const fetcher = async url => {
      if (url.endsWith("/fixture.json")) return new Response("{}");
      if (url.includes("fixture.bin")) return new Response(payload);
      if (url.includes("README.txt")) return new Response(readme);
      throw new Error("Unexpected request");
    };
    let node;
    const create = (store, options, limit) => node = createPeer(store, {
      addresses: { listen: [] },
      peerDiscovery: [],
      transports: [webSockets()],
      services: { identify: identify() },
      connectionGater: {
        denyDialMultiaddr: ma => !ma.toString().startsWith("/ip4/127.0.0.1/tcp/")
      }
    }, limit);
    const phases = new Set();
    let network;
    const observe = event => {
      phases.add(event.phase);
      if (event.phase === "network") network = event;
      report(event);
    };
    // The test only calls this after closing the opener.
    window.checkAndDial = async address => {
      const leaf = async part => CID.createV1(raw.code, await sha256.digest(part)).toString();
      const ids = [item.folder, item.manifest, weight.cid, note.cid,
        await leaf(payload.subarray(0,1048576)), await leaf(payload.subarray(1048576))];
      for (const id of ids) {
        if (!await node.pins.isPinned(CID.parse(id))) throw new Error("Unpinned " + id);
      }
      await node.libp2p.dial(multiaddr(address), { signal: AbortSignal.timeout(5000) });
      return { ids, peer: node.libp2p.peerId.toCID().toString(), phases: [...phases], network };
    };
    // Observe actual authorized writes. No local substitute for the parent
    // limiter, even after the original catalog tab disappears.
    window.grantedBytes = 0;
    const measured = { async take(n, request) {
      await limiter.take(n, request);
      window.grantedBytes += n;
    }};
    return run(items, db, signal, observe, create, fetcher, measured).finally(() => {
      parent.finalNodeStatus = node?.status;
    });
  }
`;

async function serveFixture(t, context) {
  const frame = fileURLToPath(new URL("./frame.js", import.meta.url));
  const resolveDir = fileURLToPath(new URL(".", import.meta.url));
  const result = await build({
    entryPoints: [frame], bundle: true, write: false, platform: "browser", format: "esm",
    plugins: [{
      name: "loopback",
      setup(builder) {
        builder.onResolve({filter: /^\.\/session\.js$/}, args =>
          args.importer === frame ? {path: "session", namespace: "fixture"} : undefined);
        builder.onLoad({filter: /.*/, namespace: "fixture"}, () => ({contents: fixture, resolveDir}));
      }
    }]
  });
  // Serve the pages from actual loopback so Chromium can permit loopback
  // WebSockets without disabling its local network access protections.
  const docs = new URL("../docs/", import.meta.url);
  const mime = {js: "text/javascript", html: "text/html", css: "text/css",
    woff2: "font/woff2", webp: "image/webp", svg: "image/svg+xml"};
  const server = createServer(async (req, res) => {
    const path = new URL(req.url, "http://127.0.0.1").pathname;
    if (path === "/") return res.writeHead(200, {"Content-Type": "text/html"}).end("<button>Start</button>");
    const match = path.match(/^\/(?:assets\/)?[\w.-]+\.(html|css|js|woff2|webp|svg)$/);
    if (!match) return res.writeHead(404).end();
    try {
      let body = path === "/host-session.min.js" ? result.outputFiles[0].contents :
        await readFile(new URL(path.slice(1), docs));
      if (path === "/host-session.html") {
        body = body.toString().replace(/connect-src [^;]+/, "connect-src ws://127.0.0.1:*");
      }
      res.writeHead(200, {"Content-Type": mime[match[1]]}).end(body);
    } catch {
      res.writeHead(404).end();
    }
  });
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  t.after(() => server.close());
  const origin = "http://127.0.0.1:" + server.address().port;
  await context.route("**/*", route =>
    new URL(route.request().url()).origin === origin ? route.continue() : route.abort());
  return origin;
}

async function startWindow(context, origin) {
  const catalog = await context.newPage();
  await catalog.goto(origin + "/");
  await catalog.evaluate(item => {
    document.querySelector("button").onclick = () => {
      const host = window.open("host-window.html", "_blank", "popup");
      window.onmessage = event => {
        if (event.origin !== location.origin || event.source !== host ||
            event.data?.type !== "repo.ing.host.ready") return;
        const {port1, port2} = new MessageChannel();
        window.sessionPort = port1;
        host.postMessage({type: "repo.ing.host.start", items: [item], light: false, limits: {rate: 2000000, total: 1000000000},
          bytes: item.folderBytes + item.manifestBytes}, location.origin, [port2]);
      };
    };
  }, {...item, title: "Synthetic fixture"});
  const [host] = await Promise.all([catalog.waitForEvent("popup"), catalog.locator("button").click()]);
  await host.locator("#sessionTitle").filter({hasText: "Waiting for peers"}).waitFor();
  assert.equal(await host.evaluate(() => window.opener === null), true);
  await catalog.close();
  assert.ok(catalog.isClosed());
  return host;
}

test("a host window keeps serving verified pins over Bitswap after the catalog closes, then stops", {timeout: 30000}, async t => {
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

  const browser = await chromium.launch({executablePath: process.env.WL_CHROMIUM_PATH, timeout: 8000});
  t.after(() => browser.close());
  const context = await browser.newContext({acceptDownloads: false, serviceWorkers: "block"});
  context.setDefaultTimeout(6000);
  const origin = await serveFixture(t, context);
  const page = await startWindow(context, origin);
  const frame = page.frames().find(f => new URL(f.url()).pathname === "/host-session.html");
  assert.ok(frame);
  const signal = AbortSignal.timeout(12000);
  const identified = once(receiver.libp2p, "peer:identify", {signal});
  const [host] = await Promise.all([
    frame.evaluate(address => window.checkAndDial(address), address.toString()), identified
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
  const charged = await frame.evaluate(() => window.grantedBytes);
  const payload = lengths.reduce((sum, length) => sum + length, 0);
  assert.ok(charged > payload && charged < payload + 4096, "Bitswap payload and framing charged");
  await page.locator("#stopHost").click();
  await page.locator("#sessionResult").filter({hasText: "cleared"}).waitFor();
  assert.equal(await page.evaluate(() => window.finalNodeStatus), "stopped");
  assert.ok(frame.isDetached());
  assert.equal(await page.evaluate(async () => (await indexedDB.databases())
    .some(d => d.name === "repo.ing.ipfs.session.v1")), false);
});
