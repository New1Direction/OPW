import assert from "node:assert/strict";
import { test } from "node:test";
import { readFile } from "node:fs/promises";
import { createHash } from "node:crypto";
import { withCounts } from "./proof.js";
import { connectPool } from "./pool-wire.js";
import { deadline, name, bytes, blocks, catalogSHA, selectBuild, candidate, internetSDP } from "./pilot/limits.js";
import { check } from "./pilot/check.js";

const now=deadline-3600000,run="12345678";
const data=await readFile(new URL("../docs/ipfs.json",import.meta.url));
const catalog=JSON.parse(data),item=selectBuild(catalog);
const host="a".repeat(64),verifier="b".repeat(64),id="c".repeat(64);
const active={name,checkable:true,pilot:true,state:"verified",pubkey:host,created:Math.floor(now/1000)};
const snapshot={ready:3,requests:[{name}],reports:[active],receipts:[]};

test("pins the single public pilot build, catalog digest, byte budget and exact block count",()=>{
  assert.equal(createHash("sha256").update(data).digest("base64"),catalogSHA);
  assert.equal(item.folderBytes+item.manifestBytes,26_001_684);
  assert.equal(withCounts([item]).get(name).expectedBlocks,32);
  for (const changes of [{name:"other"},{manifest:"wrong"},{folder:"wrong"},{conditional:true},{folderBytes:0}])
    assert.throws(()=>selectBuild([{...item,...changes}]));
  assert.throws(()=>selectBuild([item,{...item,name:"sibling"}]));
});

test("no transfer on a stale, unapproved, already checked or wrong volunteer or after the deadline",()=>{
  assert.equal(candidate(snapshot,now),host);
  for (const changed of [{checkable:false},{pilot:false},{pilot:1},{state:"copying"},
    {created:active.created-180},{created:active.created+31},{name:"another"},{pubkey:"not a key"}])
    assert.equal(candidate({...snapshot,reports:[{...active,...changed}]},now),undefined);
  assert.equal(candidate({...snapshot,ready:0},now),undefined);
  assert.equal(candidate({...snapshot,receipts:[{host,name}]},now),undefined);
  assert.equal(candidate(snapshot,deadline),undefined);
});

test("automated signaling keeps only public IPv4 UDP endpoints and data-only media",()=>{
  const cand=(ip,port=40000,transport="udp")=>"a=candidate:123 1 "+transport+" 4321 "+ip+" "+port+" typ srflx";
  const bad=["localhost","local.local","::1","::ffff:7f00:1","0.0.0.0","010.0.0.1","127.1.2.3",
    "10.0.0.2","100.64.0.1","169.254.169.254","168.63.129.16","172.31.4.2","192.168.1.1","192.0.2.1",
    "224.2.3.4","255.255.255.255"];
  const sdp=["v=0","m=application 8000 UDP/DTLS/SCTP webrtc-datachannel","c=IN IP4 10.1.2.3",
    "a=ice-ufrag:example","a=remote-candidates:1 127.0.0.1 8081",...bad.map(ip=>cand(ip)),
    cand("1.1.1.1",443),cand("1.1.1.1",4433,"tcp"),cand("1.1.1.1")+" raddr 10.0.0.5 rport 2222"];
  assert.equal(internetSDP(sdp.join("\r\n")),["v=0","m=application 9 UDP/DTLS/SCTP webrtc-datachannel",
    "c=IN IP4 0.0.0.0","a=ice-ufrag:example",cand("1.1.1.1"),""].join("\r\n"));
  assert.throws(()=>internetSDP("v=0\ra=candidate:hidden"));
});

test("waiting and failed connections never signal a pass or fetch a model",async t=>{
  t.mock.timers.enable({apis:["Date"],now});
  for (const ready of [0,1,3]) {
    const s={...snapshot,ready,reports:[{...active,pilot:false}]};
    let closed=false;
    const result=await check({item,run,signal:new AbortController().signal,pause:async()=>{},
      connectPool(_,emit){emit(s);return {close(){closed=true;}};},checkHost(){assert.fail();}});
    assert.equal(result.state,ready?"waiting":"offline");
    assert.equal(closed,true);
  }
});

test("an ACK without a matching independent relay readback leaves the integration unconfirmed",async t=>{
  t.mock.timers.enable({apis:["Date"],now});
  for (const changed of [{run:"1"},{id:"d".repeat(64)},{host:verifier},{bytes:0},{blocks:29},{}]) {
    let calls=0,closed=0;
    const row={name,host,verifier,id,bytes,blocks,run};
    const result=await check({item,run,signal:new AbortController().signal,pause:async()=>{},
      connectPool(_,emit){
        ++calls;
        emit(snapshot);
        return {pubkey:verifier,receipt:()=>calls===1?row:{...row,...changed},close:()=>closed++};
      },checkHost:async options=>{
        assert.equal(options.host,host);
        assert.equal(options.run,run);
        assert.equal(options.filterSDP,internetSDP);
        assert.deepEqual(options.items,[item]);
        return {acks:1,bytes,blocks};
      }});
    assert.equal(result.state,Object.keys(changed).length?"unconfirmed":"verified");
    assert.equal(calls,2);
    assert.equal(closed,2);
  }
});

test("pilot handshake requires published opt-in, signed receipt and second subscription, entirely in memory",async t=>{
  t.mock.timers.enable({apis:["Date"],now});
  // No live relay, fetch or peer access. Test the receipt boundary using
  // test-only keys, much like the standalone wire protocol tests.
  const log=[],subs=new Set();
  class Socket {
    constructor(){queueMicrotask(()=>this.onopen());}
    receive(...parts){this.onmessage({data:JSON.stringify(parts)});}
    send(raw){
      const [type,value]=JSON.parse(raw);
      if (type==="REQ") {
        subs.add(this);
        for (const note of log) this.receive("EVENT",value,note);
        this.receive("EOSE",value);
      } else if (type==="EVENT") {
        if (!log.some(e=>e.id===value.id)) log.push(value);
        for (const peer of subs) peer.receive("EVENT","pool",value);
        this.receive("OK",value.id,true);
      }
    }
    close(){subs.delete(this);}
  }
  const join=(_names,emit)=>connectPool([name],emit,{catalog:[item],WebSocket:Socket});
  const provider=join([name],()=>{});
  t.after(provider.close);
  await provider.report("verified",name,true,true);
  const result=await check({item,run,signal:new AbortController().signal,
    pause:()=>new Promise(resolve=>setTimeout(resolve,45)),connectPool:join,
    checkHost:async({wire,host,run})=>{
      assert.equal(host,provider.pubkey);
      const nonce="9".repeat(64);
      const token=provider.finish(name,wire.pubkey,nonce,{bytes,blocks});
      const acks=await wire.record(name,host,nonce,{bytes,blocks,token},run);
      return {acks,bytes,blocks};
    }});
  assert.equal(result.state,"verified");
  assert.equal(log.length,2);
  assert.equal(result.id,log[1].id);
  assert.equal(JSON.parse(log[1].content).at(-1),run);
});
