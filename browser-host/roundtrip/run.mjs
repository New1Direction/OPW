import { createHash } from "node:crypto";
import { createServer } from "node:http";
import { appendFile, readFile } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { once } from "node:events";
import { catalogSHA, selectBuild, matches, bytes, blocks, runID } from "../pilot/limits.js";

const env=process.env,run=env.GITHUB_RUN_ID;
if (process.platform!=="linux" || env.GITHUB_ACTIONS!=="true" || env.RUNNER_ENVIRONMENT!=="github-hosted" ||
    env.GITHUB_REPOSITORY!=="New1Direction/OPW" || env.GITHUB_REPOSITORY_ID!=="1495242513" ||
    env.GITHUB_REF!=="refs/heads/main" || env.PILOT_VISIBILITY!=="public" ||
    env.GITHUB_WORKFLOW_REF!=="New1Direction/OPW/.github/workflows/yolos-roundtrip.yml@refs/heads/main" ||
    env.GITHUB_EVENT_NAME!=="workflow_dispatch" || !runID(run))
  throw new Error("Hosting is restricted to manual tests on the public OPW GitHub runner.");

const {build}=await import("esbuild");
const {chromium}=await import("@playwright/test");
const {listenBitswap}=await import("./bitswap.mjs");
const {attachRelay}=await import("./relay.mjs");
const read=path=>readFile(new URL(path,import.meta.url));
const data=await read("../../docs/ipfs.json");
if (createHash("sha256").update(data).digest("base64")!==catalogSHA) throw new Error("Unexpected catalog.");
const item=selectBuild(JSON.parse(data));
const assets=new Map();
for (const name of ["pool-wire.min.js","direct.min.js","pool-plan.js","preservation-view.js","archive.js","script-risk.js","ui.js"])
  assets.set("/"+name,await read("../../docs/"+name));
assets.set("/client.js",await read("./client.js"));
assets.set("/limits.js",await read("../pilot/limits.js"));
assets.set("/prepare.js",(await build({
  entryPoints:[fileURLToPath(new URL("./prepare.js",import.meta.url))],
  bundle:true,write:false,format:"esm",platform:"browser",target:"es2022",minify:true
})).outputFiles[0].contents);

let origin,relay,receiver,importing=false,blocked=false;
const external="https://raw.githubusercontent.com https://ipfs.6529.io https://ipfs.filebase.io";
const server=createServer((req,res)=>{
  if (!origin || "http://"+req.headers.host!==origin || req.method!=="GET") return res.writeHead(403).end();
  const path=req.url;
  const page=["/host","/verifier","/observer"].includes(path);
  if (!page && !assets.has(path)) return res.writeHead(404).end();
  const bitswap="ws://127.0.0.1:"+receiver.address.split("/")[4];
  const connect=origin.replace("http:","ws:")+(path==="/host"?" "+bitswap+" "+external:"");
  res.writeHead(200,{
    "Content-Type":page?"text/html":"text/javascript",
    "Content-Security-Policy":"default-src 'none'; script-src 'self'; connect-src "+connect+"; base-uri 'none'; frame-ancestors 'none'",
    "Cache-Control":"no-store","X-Content-Type-Options":"nosniff"
  });
  res.end(page?'<!doctype html><title>Isolated test</title><main id="preservationPanel"></main>':assets.get(path));
});

const browsers=[];
async function open(role) {
  // Chrome uses a fresh temporary profile per launch. Pass no CI credentials.
  const browser=await chromium.launch({channel:"chrome",chromiumSandbox:true,
    env:{PATH:env.PATH,HOME:env.RUNNER_TEMP,LANG:"C.UTF-8"},
    args:["--disable-features=WebRtcHideLocalIpsWithMdns"]});
  browsers.push(browser);
  const page=await browser.newPage({serviceWorkers:"block"});
  page.on("console",msg=>{
    if (/^stage (download|pinning|connecting|network)$/.test(msg.text())) console.log(msg.text());
  });
  await page.route("**/*",route=>{
    const url=new URL(route.request().url());
    if (url.origin===origin && (url.pathname==="/"+role ||
        assets.has(url.pathname) && (role==="host" || url.pathname!=="/prepare.js"))) return route.continue();
    if (role==="host" && importing && url.protocol==="https:" && external.split(" ").includes(url.origin)) return route.continue();
    blocked=true;
    return route.abort();
  });
  await page.goto(origin+"/"+role);
  const key=await page.evaluate(async({item,run})=>{
    const {join}=await import("/client.js");
    window.session=await join(item,run);
    return window.session.pubkey;
  },{item,run});
  return {page,key};
}

async function test() {
  const observer=await open("observer");
  await observer.page.evaluate(()=>window.session.request());
  await observer.page.evaluate(()=>window.session.close());
  await observer.page.close();
  console.log("Signed test request accepted by all three private relays.");
  const host=await open("host");
  importing=true;
  const peer=await host.page.evaluate(address=>window.session.host(address),receiver.address);
  importing=false;
  console.log("Host verified and pinned the folder, files and manifest.");
  const retrieval=await receiver.verify(item,peer);
  if (retrieval.bytes!==bytes || retrieval.blocks!==blocks) throw new Error("Incomplete Bitswap retrieval.");
  console.log("Full retrieval from the browser over IPFS Bitswap verified.");
  const verifier=await open("verifier");
  const start=Date.now();
  const row=await verifier.page.evaluate(()=>window.session.verify());
  const seconds=((Date.now()-start)/1000).toFixed(2);
  if (!matches(row,host.key,verifier.key,run) || !relay.events().some(e=>e.id===row.id))
    throw new Error("Missing signed receipt or mismatched peers.");
  await verifier.page.evaluate(()=>window.session.close());
  console.log("Direct transfer and two signatures verified.");
  const reader=await open("observer");
  await reader.page.evaluate(row=>window.session.dashboard(row),row);
  await host.page.evaluate(()=>window.session.clear());
  await reader.page.evaluate(()=>window.session.stopped());
  if (blocked) throw new Error("Unexpected browser request.");
  return [
    "## YOLOS Tiny isolated hosting test passed",
    "One temporary GitHub machine with separate Chrome processes. No public hosting or preservation credit.",
    "Signed request → assignment → import and pins → Bitswap → WebRTC → signed receipt → fresh dashboard read-back.",
    "All five files and the manifest passed twice, once over IPFS Bitswap and once over WebRTC.",
    bytes+" bytes · "+blocks+" blocks per retrieval · "+seconds+" seconds for WebRTC connection, retrieval and receipt",
    "Test receipt ID \`"+row.id+"\`",
    "Checked hosts on the test dashboard went from zero to one and back to zero. Host database cleared."
  ].join("\n\n");
}

let summary;
try {
  receiver=await listenBitswap();
  server.listen(0,"127.0.0.1");
  await once(server,"listening");
  origin="http://127.0.0.1:"+server.address().port;
  relay=attachRelay(server,origin);
  summary=await test();
} catch (error) {
  // Never print browser stacks, remote URLs, SDP, signed messages or keys.
  const reason=String(error.message).split("\n")[0];
  console.error(/^[a-zA-Z0-9 _.():,-]{1,150}$/.test(reason)?reason:"Browser test failed.");
  process.exitCode=1;
} finally {
  await Promise.allSettled(browsers.map(browser=>browser.close()));
  relay?.close();
  server.close();
  server.closeAllConnections();
  await receiver?.close();
}
if (summary) {
  console.log(summary);
  await appendFile(env.GITHUB_STEP_SUMMARY,summary+"\n");
}
