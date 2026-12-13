import assert from "node:assert/strict";
import { getEventListeners } from "node:events";
import { setImmediate as turn } from "node:timers/promises";
import { test } from "node:test";
import { item, payload, readme } from "./fixture.mjs";
import { importSelection } from "./import.js";
import { checkBlocks, serveBlocks } from "./channel.js";

const fixture=new Map(),items=[item];
await importSelection({items,store:{put(cid,block) { fixture.set(cid.toString(),block); }},
  fetcher:async url=>{
    if (url.endsWith("/fixture.json")) return new Response("{}");
    if (url.includes("README.txt")) return new Response(readme);
    if (url.includes("fixture.bin")) return new Response(payload);
    throw new Error("Only synthetic files are allowed.");
  }
});
const expected={bytes:item.manifestBytes+item.folderBytes,blocks:6};

// Ordered in-memory delivery in a later turn. The sender must wait for
// bufferedamountlow even though send() itself never blocks.
class Channel extends EventTarget {
  readyState="open";
  ordered=true;
  bufferedAmount=0;
  peak=0;
  frames=[];
  transform=data=>data;

  receive(data) { this.dispatchEvent(new MessageEvent("message",{data})); }
  send(value) {
    const data=typeof value==="string"?value:Uint8Array.from(value).buffer;
    const size=typeof data==="string"?data.length:data.byteLength;
    this.frames.push(typeof data==="string"?data:size);
    this.bufferedAmount+=size;
    this.peak=Math.max(this.peak,this.bufferedAmount);
    setImmediate(()=>{
      const before=this.bufferedAmount;
      this.bufferedAmount-=size;
      if (before>this.bufferedAmountLowThreshold && this.bufferedAmount<=this.bufferedAmountLowThreshold)
        this.dispatchEvent(new Event("bufferedamountlow"));
      this.peer?.receive(this.transform(data));
    });
  }
}

function attempt(t) {
  const host=new Channel(),peer=new Channel();
  host.peer=peer;
  peer.peer=host;
  const blocks=new Map(fixture),reads=[],signed=[],progress=[];
  const controller=new AbortController(),signal=controller.signal;
  t.after(()=>{
    controller.abort();
    for (const channel of [host,peer])
      for (const name of ["message","bufferedamountlow","error","close"])
        assert.deepEqual(getEventListeners(channel,name),[]);
  });
  const store={async *get(cid,options) {
    options.signal.throwIfAborted();
    const key=cid.toString();
    reads.push(key);
    if (!blocks.has(key)) throw new Error("Unavailable block");
    yield blocks.get(key);
  }};
  const serve=()=>serveBlocks({channel:host,items,store,signal,finish:async result=>{
    signed.push(result);
    return "signed token";
  }});
  const check=()=>checkBlocks({channel:peer,items,signal,onProgress:({bytes})=>progress.push(bytes)});
  async function run(first=false) {
    const a=first?check():serve();
    if (first!==null) await turn(); // the initial greeting is lost
    try { return await Promise.all([a,first?serve():check()]); }
    finally { controller.abort(); }
  }
  return {host,peer,store,blocks,reads,signed,progress,run,serve,check,controller};
}

for (const first of [true,false,null]) {
  const order=first===null?"both listening":first?"verifier first":"host first";
  test("complete bounded transfer, "+order,{timeout:3000},async t=>{
    const {run,host,reads,signed,progress}=attempt(t);
    const results=await run(first);
    assert.deepEqual(first?results.reverse():results,[expected,{...expected,token:"signed token"}]);
    assert.deepEqual(signed,[expected]);
    assert.equal(progress.at(-1),expected.bytes);
    assert.deepEqual(reads.sort(),[...fixture.keys()].sort());
    assert.ok(host.peak>512*1024 && host.peak<=528*1024);
    assert.equal(Math.max(...host.frames.filter(Number.isInteger)),16*1024);
  });
}

test("corrupted data in flight cannot produce a completion token",async t=>{
  const {run,host,signed}=attempt(t);
  host.transform=data=>{
    if (data.byteLength===16384) new Uint8Array(data)[5]^=1;
    return data;
  };
  await assert.rejects(run(null),/CID mismatch/);
  assert.deepEqual(signed,[]);
});

test("missing local data never triggers a lookup elsewhere or a receipt",async t=>{
  const {run,blocks,reads,signed}=attempt(t);
  blocks.delete(item.folder);
  await assert.rejects(run(null),/Unavailable block/);
  assert.deepEqual(reads,[item.manifest,item.folder]);
  assert.deepEqual(signed,[]);
});

test("peer cannot choose arbitrary CIDs or pre-acknowledge a known byte count",async t=>{
  const {host,serve,reads,signed}=attempt(t);
  const unknown=serve();
  host.receive("read "+item.manifest);
  await assert.rejects(unknown,/Unexpected/);
  assert.deepEqual(reads,[]);
  const early=serve();
  host.receive("begin");
  host.receive("checked "+expected.bytes+" 6 "+"0".repeat(36));
  await assert.rejects(early,/Unexpected/);
  assert.deepEqual(signed,[]);
});

test("a wrong or oversized header, frame or burst fails closed",async t=>{
  const {peer,check}=attempt(t);
  for (const stream of [
    [item.folder+" 2"],[item.manifest+" 1048577"],[item.manifest+" 2",new ArrayBuffer(1)],
    [new ArrayBuffer(16385)],["x".repeat(4103)],Array(256).fill("ready")
  ]) {
    const result=check();
    peer.receive("ready");
    for (const part of stream) peer.receive(part);
    await assert.rejects(result,/Unexpected/);
  }
});

test("ordered reliable channels only, disconnect, timeout and cancellation",async t=>{
  t.mock.timers.enable({apis:["setTimeout"]});
  const {check,peer,controller}=attempt(t);
  peer.ordered=false;
  await assert.rejects(check(),/reliable/);
  peer.ordered=true;
  peer.maxRetransmits=1;
  await assert.rejects(check(),/reliable/);
  peer.maxRetransmits=null;
  const lost=check();
  peer.dispatchEvent(new Event("close"));
  await assert.rejects(lost,/disconnected/);
  const stalled=check();
  t.mock.timers.tick(45_000);
  await assert.rejects(stalled,/stalled/);
  peer.bufferedAmount=600*1024;
  const waiting=check();
  controller.abort();
  await assert.rejects(waiting,{name:"AbortError"});
  await assert.rejects(check(),{name:"AbortError"});
});
