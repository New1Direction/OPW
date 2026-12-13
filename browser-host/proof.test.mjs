import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { test } from "node:test";
import { schnorr } from "@noble/curves/secp256k1.js";
import { item as fixture, note, weight } from "./fixture.mjs";
import { mailbox } from "./mailbox.js";
import { connectPool } from "./pool-wire.js";
import { finishToken, receipt, sign, withCounts } from "./proof.js";

const item=withCounts([fixture]).get(fixture.name);
const now=1_800_000_000,nonce="a".repeat(64);
const counts={bytes:item.folderBytes+item.manifestBytes,blocks:6};
const digest=value=>createHash("sha256").update(JSON.stringify(value)).digest();
const hex=s=>Buffer.from(s,"hex");
function key() {
  const secret=schnorr.utils.randomSecretKey();
  return {secret,pubkey:Buffer.from(schnorr.getPublicKey(secret)).toString("hex")};
}
function checkEnvelope(e) {
  const bytes=digest([0,e.pubkey,e.created_at,e.kind,e.tags,e.content]);
  assert.equal(e.id,bytes.toString("hex"));
  assert.ok(schnorr.verify(hex(e.sig),bytes,hex(e.pubkey)));
}

test("receipt block counts include shared siblings once and every level of the UnixFS tree",()=>{
  assert.equal(item.expectedBlocks,6);
  const sibling={...fixture,name:"sibling",files:[note]};
  const shared=withCounts([fixture,sibling]);
  assert.equal(shared.get(sibling.name).expectedBlocks,6);
  const deep={...fixture,files:[{...weight,bytes:174*1_048_576+31}]};
  assert.equal(withCounts([deep]).get(deep.name).expectedBlocks,180);
});

test("both signatures bind the same peers, challenge, build, roots, counters and completion time",()=>{
  const {secret,pubkey:host}=key(),verifier=key();
  const token=finishToken(secret,item,host,verifier.pubkey,nonce,counts,now);
  const [created,sig]=JSON.parse(token);
  assert.equal(created,now);
  const binding=["repo-ing-retrieval-1",host,verifier.pubkey,item.name,item.folder,item.manifest,
    nonce,counts.bytes,counts.blocks,created];
  assert.ok(schnorr.verify(hex(sig),digest(binding),hex(host)));
  const result={...counts,token};
  const {fields}=receipt(item,host,verifier.pubkey,nonce,result,now);
  assert.deepEqual(JSON.parse(fields.content),["checked",item.name,host,item.folder,item.manifest,
    nonce,counts.bytes,counts.blocks,sig]);
  assert.deepEqual(fields.tags.at(-1),["expiration",String(now+86400)]);
  checkEnvelope(sign(verifier.secret,verifier.pubkey,fields));
  for (const changed of [{conditional:true},{name:"other"},{folder:item.manifest},{manifest:item.folder}])
    assert.throws(()=>receipt({...item,...changed},host,verifier.pubkey,nonce,result,now));
  for (const changed of [{bytes:counts.bytes-1},{blocks:5},{token:JSON.stringify([now+1,sig])}])
    assert.throws(()=>receipt(item,host,verifier.pubkey,nonce,{...result,...changed},now));
  assert.throws(()=>receipt(item,host,key().pubkey,nonce,result,now));
  assert.throws(()=>receipt(item,host,verifier.pubkey,"b".repeat(64),result,now));
  assert.throws(()=>finishToken(secret,item,host,verifier.pubkey,nonce,{...counts,blocks:5},now));
  assert.throws(()=>finishToken(secret,item,host,host,nonce,counts,now));
  assert.throws(()=>receipt(item,host,verifier.pubkey,nonce,result,now-31));
  assert.throws(()=>receipt(item,host,verifier.pubkey,nonce,result,now+86400));
});

// Independent in-memory relay clients. No real WebSocket is ever opened.
function network(t,model=fixture) {
  t.mock.timers.enable({apis:["setTimeout","setInterval"]});
  const clock={now};
  const tick=(ms=50)=>t.mock.timers.tick(ms);
  function join() {
    const sockets=[];
    let latest;
    class Socket {
      sent=[];
      constructor() { sockets.push(this); }
      send(message) { this.sent.push(JSON.parse(message)); }
      receive(...message) { this.onmessage({data:JSON.stringify(message)}); }
      close() { this.onclose?.(); }
    }
    const pool=connectPool([model.name],data=>{latest=data;},{WebSocket:Socket,now:()=>clock.now,catalog:[model]});
    t.after(pool.close);
    for (const ws of sockets) { ws.onopen(); ws.receive("EOSE","pool"); }
    function deliver(e,id="pool") {
      for (const ws of sockets) ws.receive("EVENT",id,e);
      tick();
    }
    function last() { return sockets[0].sent.at(-1); }
    async function confirm(promise) {
      const [type,e]=last();
      assert.equal(type,"EVENT");
      checkEnvelope(e);
      for (const ws of sockets) ws.receive("OK",e.id,true);
      tick();
      assert.equal(await promise,sockets.length);
      return e;
    }
    tick();
    return {pool,pubkey:pool.pubkey,latest:()=>latest,deliver,confirm,last};
  }
  return {join,clock,tick};
}

test("public checks require a current matching host, count one per host and disappear on stop or expiry",async t=>{
  const {join,clock,tick}=network(t);
  const host=join(),client=join(),observer=join();
  const finish=()=>host.pool.finish(item.name,client.pubkey,nonce,counts);
  const record=result=>client.pool.record(item.name,host.pubkey,nonce,result);
  assert.throws(finish,/expired/);
  const plain=await host.confirm(host.pool.report("verified",item.name));
  assert.throws(finish,/expired/);
  const active=await host.confirm(host.pool.report("verified",item.name,true));
  const result={...counts,token:finish()};
  await assert.rejects(record(result),/expired/);
  client.deliver(active);
  const pending=record(result),duplicate=record(result);
  const first=await client.confirm(pending);
  assert.equal(await duplicate,3);
  observer.deliver(first);
  observer.deliver(plain);
  assert.deepEqual(observer.latest().receipts,[]);
  observer.deliver(active);
  observer.deliver(first);
  const receipts=()=>observer.latest().receipts;
  assert.deepEqual(receipts(),[{state:"checked",name:item.name,host:host.pubkey,verifier:client.pubkey,
    created:now,...counts,id:first.id}]);
  clock.now+=91;
  await assert.rejects(record(result),/expired/);
  const second=await client.confirm(record({...counts,token:finish()}));
  observer.deliver(second);
  observer.deliver(first);
  assert.deepEqual(receipts().map(r=>r.id),[second.id]);
  clock.now=active.created_at+300;
  tick(5000); tick();
  assert.deepEqual(observer.latest().reports,[]);
  assert.deepEqual(receipts(),[]);
  const renewed=await host.confirm(host.pool.report("sharing",item.name,true));
  observer.deliver(renewed);
  assert.equal(receipts().length,1);
  observer.deliver(await host.confirm(host.pool.report("stopped")));
  observer.deliver(renewed);
  observer.deliver(second);
  assert.deepEqual(receipts(),[]);
  clock.now=second.created_at+86400;
  observer.deliver(await host.confirm(host.pool.report("sharing",item.name,true)));
  observer.deliver(second);
  assert.deepEqual(receipts(),[]);
});

test("a relay cannot replace either signature or change a public receipt with a valid outer signature",async t=>{
  const {join}=network(t);
  const host=join(),observer=join(),verifier=key();
  observer.deliver(await host.confirm(host.pool.report("sharing",item.name,true)));
  const token=host.pool.finish(item.name,verifier.pubkey,nonce,counts);
  const {fields}=receipt(item,host.pubkey,verifier.pubkey,nonce,{...counts,token},now);
  const signed=changes=>sign(verifier.secret,verifier.pubkey,{...fields,...changes});
  const genuine=signed({});
  observer.deliver({...genuine,sig:"0".repeat(128)});
  observer.deliver(signed({tags:[...fields.tags,["t","other"]]}));
  for (const [i,value] of [[2,verifier.pubkey],[3,item.manifest],[4,item.folder],[5,"b".repeat(64)],
    [6,counts.bytes-1],[7,counts.blocks+1],[8,"0".repeat(128)]]) {
    const changed=JSON.parse(fields.content);
    changed[i]=value;
    observer.deliver(signed({content:JSON.stringify(changed)}));
  }
  assert.deepEqual(observer.latest().receipts,[]);
  observer.deliver(genuine);
  assert.equal(observer.latest().receipts.length,1);
});

// The pilot tests use the same six synthetic blocks as the other tests.
// Only the build identifier changes to exercise the opt-in protocol.
const pilot={...fixture,name:"yolos-tiny"},run="49158829018";
test("automated receipts require explicit live pilot consent and a verifier-signed run reference",async t=>{
  const {join,clock}=network(t,pilot);
  const host=join(),client=join(),observer=join(),{name}=pilot;
  const report=(state,canCheck,consent)=>host.confirm(host.pool.report(state,name,canCheck,consent));
  assert.equal((await report("copying",true,true)).content,JSON.stringify(["copying",name]));
  assert.equal((await report("verified",false,true)).content,JSON.stringify(["verified",name]));
  const manual=await report("verified",true,"true");
  assert.equal(manual.content,JSON.stringify(["verified",name,"rtc1"]));
  client.deliver(manual);
  const result={...counts,token:host.pool.finish(name,client.pubkey,nonce,counts)};
  const record=id=>client.pool.record(name,host.pubkey,nonce,result,id);
  await assert.rejects(record(run),/opt-in/);
  const optIn=await report("verified",true,true);
  assert.equal(optIn.content,JSON.stringify(["verified",name,"rtc1-pilot"]));
  client.deliver(optIn);
  assert.deepEqual(client.latest().reports,[{name,state:"verified",created:optIn.created_at,
    pubkey:host.pubkey,checkable:true,pilot:true}]);
  for (const bad of ["0","001",123,"",null,["123"],"1".repeat(19),"123/456","7\n"])
    await assert.rejects(record(bad),/Invalid pilot run/);
  const e=await client.confirm(record(run));
  const fields=JSON.parse(e.content);
  assert.equal(fields[9],run);
  const read=()=>observer.pool.receipt(name,host.pubkey);
  observer.deliver(manual);
  observer.deliver(e);
  assert.equal(read(),undefined);
  assert.deepEqual(observer.latest().receipts,[]);
  observer.deliver(optIn);
  observer.deliver(e);
  assert.deepEqual(read(),{state:"checked",name,host:host.pubkey,verifier:client.pubkey,
    created:now,...counts,id:e.id,run});
  assert.deepEqual(observer.latest().receipts,[read()]);
  assert.deepEqual(client.pool.receipt(name,host.pubkey),read());
  const outsider=join();
  outsider.deliver(optIn);
  fields[9]="49158829019";
  outsider.deliver({...e,content:JSON.stringify(fields)});
  fields.pop();
  outsider.deliver({...e,content:JSON.stringify(fields)});
  assert.equal(outsider.pool.receipt(name,host.pubkey),undefined);
  const revoked=await report("verified",true,false);
  observer.deliver(revoked);
  observer.deliver(optIn);
  assert.equal(observer.pool.active(name,host.pubkey),true);
  assert.equal(read(),undefined);
  assert.deepEqual(observer.latest().receipts,[]);
  observer.deliver(await report("sharing",true,true));
  assert.equal(read().run,run);
  clock.now+=305;
  assert.equal(read(),undefined);
});

test("no other catalog entry may opt into the automated pilot or claim its run",async t=>{
  const {join}=network(t);
  const host=join(),client=join(),{name}=fixture;
  const normal=await host.confirm(host.pool.report("sharing",name,true,true));
  assert.equal(normal.content,JSON.stringify(["sharing",name,"rtc1"]));
  client.deliver(normal);
  assert.equal(client.latest().reports[0].pilot,undefined);
  const result={...counts,token:host.pool.finish(name,client.pubkey,nonce,counts)};
  await assert.rejects(client.pool.record(name,host.pubkey,nonce,result,run),/opt-in/);
  assert.throws(()=>receipt(item,host.pubkey,client.pubkey,nonce,result,now,run),/Invalid pilot run/);
  const forged=key();
  client.deliver(sign(forged.secret,forged.pubkey,{kind:normal.kind,tags:normal.tags,created_at:normal.created_at,
    content:JSON.stringify(["sharing",name,"rtc1-pilot"])}));
  assert.equal(client.latest().reports.length,1);
});

test("three relays deliver one encrypted WebRTC offer to the addressed session",async t=>{
  const {join}=network(t);
  const sender=join(),recipient=join(),received=[];
  const offer={type:"offer",sdp:"v=0\r\na=candidate:synthetic-address\r\n",nonce};
  const done=new Promise(resolve=>recipient.pool.onSignal((from,data)=>{received.push({from,data});resolve();}));
  const [req,sub,filter]=recipient.last();
  assert.deepEqual([req,sub,filter["#p"]],["REQ","rtc",[recipient.pubkey]]);
  await sender.pool.sendSignal(recipient.pubkey,offer);
  const [,event]=sender.last();
  checkEnvelope(event);
  assert.deepEqual(event.tags.at(-1),["expiration",String(now+60)]);
  assert.ok(!JSON.stringify(event).includes("synthetic-address"));
  assert.ok(!Buffer.from(event.content,"base64").includes("synthetic-address"));
  recipient.deliver(event,"rtc");
  await done;
  assert.deepEqual(received,[{from:sender.pubkey,data:offer}]);
  recipient.pool.onSignal(null);
  assert.deepEqual(recipient.last(),["CLOSE","rtc"]);
});

test("mailbox rejects stale, misaddressed, tampered and replayed messages",async()=>{
  let time=now;
  function participant() {
    const identity=key(),sent=[],received=[];
    const box=mailbox({...identity,now:()=>time,broadcast:fn=>fn({send:data=>sent.push(JSON.parse(data))})});
    box.onSignal((from,data)=>received.push({from,data}));
    return {...identity,box,sent,received};
  }
  const a=participant(),b=participant(),c=participant();
  const answer={type:"answer",sdp:"synthetic response",nonce};
  await assert.rejects(a.box.sendSignal(a.pubkey,answer));
  await assert.rejects(a.box.sendSignal(b.pubkey,"x".repeat(12001)));
  await a.box.sendSignal(b.pubkey,answer);
  const [,event]=a.sent.at(-1);
  await a.box.sendSignal(b.pubkey,answer);
  const [,other]=a.sent.at(-1);
  assert.notEqual(event.content,other.content);
  await c.box.receive(event);
  assert.deepEqual(c.received,[]);
  await b.box.receive({...event,sig:"0".repeat(128)});
  const damaged=Buffer.from(event.content,"base64");
  damaged[damaged.length-1]^=1;
  const forged=sign(a.secret,a.pubkey,{kind:event.kind,created_at:now,tags:event.tags,
    content:damaged.toString("base64")});
  await assert.rejects(b.box.receive(forged),{name:"OperationError"});
  time=now-31;
  await b.box.receive(other);
  time=now+60;
  await b.box.receive(other);
  assert.deepEqual(b.received,[]);
  time=now;
  await Promise.all([b.box.receive(event),b.box.receive(event)]);
  await b.box.receive(event);
  assert.deepEqual(b.received,[{from:a.pubkey,data:answer}]);
});
