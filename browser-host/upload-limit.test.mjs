import assert from "node:assert/strict";
import { test } from "node:test";
import { once } from "node:events";
import { withBitswap } from "@helia/bitswap";
import { withLibp2pLight } from "@helia/libp2p/light";
import { identify } from "@libp2p/identify";
import { noise } from "@libp2p/noise";
import { webSockets } from "@libp2p/websockets";
import { yamux } from "@libp2p/yamux";
import { multiaddr } from "@multiformats/multiaddr";
import { createHeliaLight } from "helia/light";
import { item, payload, readme } from "./fixture.mjs";
import { importSelection } from "./import.js";
import { listenBitswap } from "./roundtrip/bitswap.mjs";
import { serveBlocks } from "./channel.js";
import { createPeer } from "./peer.js";
import { offerChecks } from "./direct.js";
import { chunkSize, createUploadLimit, frameLimiter, limitBitswap, protocol } from "./upload-limit.js";

const config={rate:10e6,total:100e6};

test("neither transport starts a host without an upload budget",()=>{
  assert.throws(()=>createPeer({}),/upload limit/);
  assert.throws(()=>offerChecks({}),/upload limit/);
});
const fixture=url=>new Response(url.endsWith("/fixture.json")?"{}":url.includes("README.txt")?readme:payload);

function budget(t,limits=config) {
  const control=new AbortController();
  t.after(()=>control.abort());
  const events=[];
  const limiter=createUploadLimit(limits,event=>events.push(event),control.signal);
  return {control,events,limiter};
}

test("validate rate, cap and reservation sizes, including concurrent last grants",async t=>{
  for (const key of ["rate","total"]) for (const value of [0,-1,0.5,NaN,Infinity,1e15,"10",null])
    assert.throws(()=>budget(t,{...config,[key]:value}),/Invalid/);
  const {limiter,events}=budget(t,{...config,total:30});
  for (const n of [0,1.1,-1,NaN,chunkSize+1])
    await assert.rejects(limiter.take(n),/Invalid/);
  const attempts=await Promise.allSettled([10,10,10,1,1].map(n=>limiter.take(n)));
  assert.equal(attempts.filter(a=>a.status==="fulfilled").length,3);
  assert.equal(events.filter(e=>e.phase==="quota").length,1);
  assert.deepEqual(events.at(-1),{phase:"quota",rate:config.rate,total:30,sent:30});
  await assert.rejects(limiter.take(1),/exhausted/);
});

test("pace concurrent calls from one monotonic bucket and bound queued grants",async t=>{
  t.mock.timers.enable({apis:["setTimeout"]});
  let now=0;
  t.mock.method(performance,"now",()=>now);
  const {control,limiter}=budget(t,{rate:1000,total:1e6});
  const grants=[];
  const jobs=Array.from({length:16},()=>limiter.take(1000).then(()=>grants.push(now)));
  const finished=Promise.allSettled(jobs);
  await assert.rejects(limiter.take(1),/busy/);
  async function advance(ms) {
    now+=ms;
    t.mock.timers.tick(ms);
    await new Promise(resolve=>setImmediate(resolve));
  }
  await advance(999);
  assert.deepEqual(grants,[]);
  await advance(1);
  await advance(1000);
  assert.deepEqual(grants,[1000,2000]);
  control.abort();
  assert.equal((await finished).filter(j=>j.status==="rejected").length,14);
  await assert.rejects(limiter.take(10),{name:"AbortError"});
});

test("no frame grant can be reused, and stop cancels even a pending IPFS write",async t=>{
  const {port1,port2}=new MessageChannel();
  t.after(()=>{port1.close();port2.close();});
  const control=new AbortController();
  const proxy=frameLimiter(port2,control.signal,()=>control.abort());
  const first=proxy.take(40);
  const [request]=await once(port1,"message");
  assert.deepEqual(request,{phase:"take",bytes:40,id:1});
  port1.postMessage({type:"grant",id:1});
  await first;
  const second=proxy.take(40);
  const [again]=await once(port1,"message");
  assert.equal(again.id,2);
  port1.postMessage({type:"grant",id:1});
  port1.postMessage({type:"reject",id:2});
  await assert.rejects(second,/denied/);
  const last=proxy.take(40);
  port1.postMessage("stop");
  await assert.rejects(last,{name:"AbortError"});
  await assert.rejects(proxy.take(40),{name:"AbortError"});
});

test("Bitswap sends only charged slices in order and honors stream backpressure",async t=>{
  const {limiter,events}=budget(t,{...config,total:chunkSize+7});
  const calls=[];
  const raw={send(value){calls.push(value.length);return false;},async onDrain(){calls.push("drain");}};
  let stream;
  limitBitswap(limiter)(raw,{},s=>{stream=s;});
  assert.equal(stream.send(new Uint8Array(chunkSize+8)),false);
  assert.deepEqual(calls,[]);
  assert.throws(()=>stream.send(new Uint8Array(5)),/Invalid/);
  await assert.rejects(stream.onDrain(),/exhausted/);
  assert.deepEqual(calls,[chunkSize,"drain"]);
  assert.equal(events.at(-1).sent,chunkSize);
  assert.equal(events.at(-1).phase,"quota");
});

test("IPFS and direct checks share a hard cap, no signature after interruption",async t=>{
  const blocks=new Map();
  await importSelection({items:[item],fetcher:fixture,store:{put(cid,data){blocks.set(cid.toString(),data);}}});
  const {limiter,events}=budget(t,{...config,total:1000});
  let bytes=0;
  const raw={send(data){bytes+=data.byteLength;return true;}};
  let stream;
  limitBitswap(limiter)(raw,{},s=>{stream=s;});
  stream.send(new Uint8Array(995));
  await stream.onDrain();
  const channel=Object.assign(new EventTarget(),{readyState:"open",ordered:true,bufferedAmount:0,
    send(value) {
      if (value==="ready") queueMicrotask(()=>this.dispatchEvent(new MessageEvent("message",{data:"begin"})));
      if (value instanceof Uint8Array) bytes+=value.byteLength;
    }});
  const store={async *get(cid){yield blocks.get(cid.toString());}};
  await assert.rejects(serveBlocks({channel,store,items:[item],finish:assert.fail,limiter}),/exhausted/);
  assert.equal(bytes,995+item.manifestBytes);
  assert.equal(events.at(-1).sent,bytes);
  assert.equal(events.at(-1).phase,"quota");
});

test("real loopback Bitswap sends every block through the frame and parent bucket",{timeout:15000},async t=>{
  const {port1,port2}=new MessageChannel();
  t.after(()=>{port1.close();port2.close();});
  const {limiter,control}=budget(t);
  const proxy=frameLimiter(port2,control.signal,()=>control.abort());
  let sent=0;
  port1.onmessage=async({data})=>{
    await limiter.take(data.bytes);
    sent+=data.bytes;
    port1.postMessage({type:"grant",id:data.id});
  };
  const receiver=await listenBitswap();
  t.after(receiver.close);
  const host=withLibp2pLight(createHeliaLight(),{
    addresses:{listen:[]},peerDiscovery:[],transports:[webSockets()],
    connectionEncrypters:[noise()],streamMuxers:[yamux()],services:{identify:identify()},
    connectionGater:{denyDialMultiaddr:ma=>!ma.toString().startsWith("/ip4/127.0.0.1/tcp/")}
  });
  host.addMixin({name:"upload-budget",start(node){node.libp2p.use(protocol,limitBitswap(proxy));}});
  withBitswap(host,{protocols:[protocol]});
  t.after(()=>host.stop());
  await importSelection({items:[item],store:host.blockstore,fetcher:fixture});
  await host.start();
  const peer=host.libp2p.peerId.toCID().toString();
  await host.libp2p.dial(multiaddr(receiver.address),{signal:AbortSignal.timeout(5000)});
  const result=await receiver.verify(item,peer);
  assert.equal(result.bytes,item.manifestBytes+item.folderBytes);
  assert.ok(sent>result.bytes && sent<result.bytes+4096);
});
