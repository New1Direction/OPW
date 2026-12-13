import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { IDBBlockstore } from "blockstore-idb";
import { createHeliaLight } from "helia/light";
import { CID } from "multiformats/cid";
import { item, payload, readme, weight } from "./fixture.mjs";
import { importSelection } from "./import.js";
import { selectBuild } from "./pilot/limits.js";
import { prepare, pinLocal, sources } from "./roundtrip/prepare.js";

const build=selectBuild(JSON.parse(readFileSync(new URL("../docs/ipfs.json",import.meta.url))));
const signal=new AbortController().signal;
const fixture=url=>new Response(url.endsWith("/fixture.json")?"{}":url.includes("README.txt")?readme:payload);

test("reject changed metadata before opening storage and await cleanup on bad manifest",async t=>{
  const events=[];
  const idb=IDBBlockstore.prototype;
  t.mock.method(idb,"open",async()=>{ events.push("open"); });
  t.mock.method(idb,"close",async()=>{ events.push("close"); });
  t.mock.method(idb,"destroy",async()=>{
    await new Promise(resolve=>setImmediate(resolve));
    events.push("deleted");
  });
  t.mock.method(globalThis,"fetch",async url=>{
    events.push(new URL(url).pathname.split("/").pop());
    return new Response(new Uint8Array(build.manifestBytes));
  });
  for (const changes of [{name:"unknown"},{code:true},{manifest:"wrong"},{folder:"wrong"},
    {files:build.files.map(f=>({...f,sha256:"0".repeat(64)}))},
    {files:build.files.map(f=>({...f,cid:weight.cid}))}])
    await assert.rejects(prepare({...build,...changes},signal),/Unexpected/);
  await assert.rejects(prepare(build,AbortSignal.abort()),{name:"AbortError"});
  assert.deepEqual(events,[]);
  await assert.rejects(prepare(build,signal),/Manifest verification failed/);
  assert.deepEqual(events,["open","yolos-tiny.json","close","deleted"]);
});

test("synthetic blocks must be recursively pinnable offline, including the separate manifest",async()=>{
  const node=createHeliaLight();
  try {
    await importSelection({items:[item],store:node.blockstore,fetcher:fixture});
    await pinLocal(node,item,signal);
    for (const id of [item.folder,item.manifest,weight.cid])
      assert.equal(await node.pins.isPinned(CID.parse(id),{offline:true}),true);
  } finally { await node.stop(); }
  const empty=createHeliaLight();
  try { await assert.rejects(pinLocal(empty,item,signal)); }
  finally { await empty.stop(); }
});

test("try both gateways before a pinned source and verify redirected bytes through the importer",async()=>{
  const hosts=[],stages=[];
  const input=sources(item,async(url,options)=>{
    const {host}=new URL(url);
    hosts.push(host);
    if (host==="ipfs.6529.io" && url.includes(weight.path)) throw new Error("Unavailable");
    if (host==="ipfs.filebase.io") return new Response("missing",{status:404});
    const response=fixture(url);
    if (host==="huggingface.co") {
      assert.equal(options.redirect,"follow");
      assert.equal(options.credentials,"omit");
      assert.ok(url.includes("/resolve/95a90f3c189fbfca3bcfc6d7315b9e84d95dc2de/"));
      Object.defineProperties(response,{redirected:{value:true},url:{value:"https://cas-bridge.xethub.hf.co/test"}});
    }
    return response;
  },stage=>stages.push(stage));
  await importSelection({items:[item],store:{put(){}},fetcher:input.fetcher});
  assert.deepEqual(hosts,["raw.githubusercontent.com","ipfs.6529.io","ipfs.filebase.io","huggingface.co","ipfs.6529.io"]);
  assert.deepEqual(stages,["fallback"]);
  assert.equal(input.source,"IPFS + pinned originals");
});

test("no retry on corrupted bytes, no unapproved redirect or fallback on cancellation",async()=>{
  const hosts=[];
  const input=sources(item,url=>{
    hosts.push(new URL(url).host);
    return url.includes(weight.path)?new Response(new Uint8Array(payload.length)):fixture(url);
  },assert.fail);
  await assert.rejects(importSelection({items:[item],store:{put(){}},fetcher:input.fetcher}),/SHA-256 mismatch/);
  assert.deepEqual(hosts,["raw.githubusercontent.com","ipfs.6529.io"]);
  const url="https://ipfs.filebase.io/ipfs/"+weight.cid+"?download=true&filename="+weight.path;
  const redirected=sources(item,uri=>{
    if (uri===url) throw new Error("Unavailable");
    return Object.defineProperties(fixture(uri),{
      redirected:{value:true},url:{value:"https://hf.co.example.invalid/file"}
    });
  },()=>{});
  await assert.rejects(redirected.fetcher(url,{signal}),/Unexpected source redirect/);
  const cancelled=sources(item,()=>{throw new Error("Unavailable");},assert.fail);
  await assert.rejects(cancelled.fetcher(url,{signal:AbortSignal.abort()}),{name:"AbortError"});
});
