import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { test } from "node:test";
import { schnorr } from "@noble/curves/secp256k1.js";
import { connectPool } from "./pool-wire.js";

// A completely in-memory transport. Even a failed test cannot publish a note.
function network(t) {
  t.mock.timers.enable({apis:["setTimeout","setInterval"]});
  const sockets=[],clock={now:1_800_000_000};
  class Socket {
    sent=[];
    constructor(url){ this.url=url; sockets.push(this); }
    open(){ this.onopen(); }
    send(data){ this.sent.push(JSON.parse(data)); }
    receive(...packet){ this.onmessage({data:JSON.stringify(packet)}); }
    close(){ this.closed=true; this.onclose?.(); }
  }
  function join() {
    const updates=[];
    const index=sockets.length;
    const pool=connectPool(["build-a","build-b"],data=>updates.push(data),
      {WebSocket:Socket,now:()=>clock.now,retryMs:500,timeoutMs:1000});
    t.after(pool.close);
    const connections=sockets.slice(index);
    return {pool,connections,updates,latest:()=>updates.at(-1),open:()=>{
      for (const ws of connections) { ws.open(); ws.receive("EOSE","pool"); }
    }};
  }
  return {sockets,clock,join,tick:(ms=60)=>t.mock.timers.tick(ms)};
}

function digest(e) {
  const bytes=JSON.stringify([0,e.pubkey,e.created_at,e.kind,e.tags,e.content]);
  return createHash("sha256").update(bytes,"utf8").digest();
}

// Sign independently, including invalid application data with genuine signatures.
const key=schnorr.utils.randomSecretKey();
function event(state,name,created,overrides={}) {
  const request=state==="request";
  const topic="repo-ing-pool-v1";
  const note={kind:39429,pubkey:Buffer.from(schnorr.getPublicKey(key)).toString("hex"),
    tags:[["d",topic+(request?":request:"+name:":host")],["t",topic],
      ["expiration",String(created+(request?86400:300))]],
    created_at:created,content:JSON.stringify([state,name]),...overrides};
  note.id=digest(note).toString("hex");
  note.sig=Buffer.from(schnorr.sign(digest(note),key)).toString("hex");
  return note;
}

test("requests need a matching positive OK, even if a relay echoes the signed event",async t=>{
  const {join,tick,clock}=network(t);
  const {pool,connections,latest,open}=join();
  assert.deepEqual(connections.map(s=>s.url),["wss://relay.damus.io","wss://relay.primal.net","wss://nos.lol"]);
  const pending=pool.request("build-a");
  assert.equal(pool.request("build-a"),pending);
  open();
  const [a,b,c]=connections;
  assert.deepEqual(a.sent[0],["REQ","pool",{kinds:[39429],"#t":["repo-ing-pool-v1"],since:clock.now-86400,limit:500}]);
  assert.deepEqual(a.sent,c.sent);
  const [type,note]=a.sent[1];
  assert.equal(type,"EVENT");
  assert.equal(note.pubkey,pool.pubkey);
  assert.equal(note.id,digest(note).toString("hex"));
  assert.ok(schnorr.verify(Buffer.from(note.sig,"hex"),digest(note),Buffer.from(pool.pubkey,"hex")));
  assert.deepEqual(note.tags,event("request","build-a",clock.now).tags);
  assert.equal(note.content,'["request","build-a"]');
  a.receive("EVENT","pool",note);
  a.receive("OK","a".repeat(64),true);
  a.receive("OK",note.id,"true");
  tick();
  assert.deepEqual(latest(),{online:3,ready:3,requests:[],reports:[]});
  a.receive("OK",note.id,true); a.receive("OK",note.id,true);
  b.receive("OK",note.id,false); c.receive("OK",note.id,true);
  assert.equal(await pending,2);
  tick();
  assert.deepEqual(latest().requests,[{name:"build-a",created:clock.now}]);
  assert.equal(await pool.request("build-a"),2);
  assert.equal(a.sent.length,2);
});

test("two independent clients coordinate and a stop supersedes earlier same-second reports",async t=>{
  const {join,tick,clock}=network(t);
  const client=join(),host=join();
  assert.notEqual(client.pool.pubkey,host.pool.pubkey);
  client.open(); host.open();
  const request=client.pool.request("build-b");
  const note=client.connections[0].sent.at(-1)[1];
  host.connections[1].receive("EVENT","pool",note);
  client.connections[0].receive("OK",note.id,true);
  tick(200);
  assert.equal(await request,1);
  assert.equal(host.latest().requests[0].name,"build-b");
  let previous;
  for (const state of ["waiting","copying","verified","sharing","stopped"]) {
    const name=["waiting","stopped"].includes(state)?"":"build-b";
    const report=host.pool.report(state,name);
    const e=host.connections[0].sent.at(-1)[1];
    assert.equal(+e.tags[2][1],e.created_at+300);
    if (previous) assert.ok(e.created_at>previous.created_at);
    host.connections[0].receive("OK",e.id,true);
    client.connections[0].receive("EVENT","pool",e);
    if (previous) client.connections[2].receive("EVENT","pool",previous);
    tick(200);
    assert.equal(await report,1);
    assert.deepEqual(client.latest().reports,state==="stopped"?[]:[
      {name,state,created:e.created_at,pubkey:host.pool.pubkey}
    ]);
    previous=e;
  }
  assert.ok(previous.created_at>=clock.now);
});

test("invalid names, signatures, envelopes, skew, expiration and free text never enter the pool",async t=>{
  const {join,clock,tick}=network(t);
  const {connections,pool,open,latest}=join();
  open();
  const now=clock.now,ws=connections[0],valid=event("sharing","build-a",now);
  ws.onmessage({data:"["});
  ws.onmessage({data:null});
  ws.onmessage({data:JSON.stringify(["EVENT","pool",valid])+" ".repeat(2048)});
  ws.receive("EVENT","wrong",valid);
  for (const data of [
    null,{},valid.content,{...valid,id:"0".repeat(64)},{...valid,sig:"0".repeat(128)},
    {...valid,pubkey:pool.pubkey},event("sharing","build-a",now+31),
    event("verified","build-a",now-300),event("request","build-a",now-86400),
    event("request","unknown",now),event("request","build-a",now,{kind:30078}),
    event("request","build-a",now,{tags:[["d","anything"]]}),
    event("sharing","build-a",now,{content:'["sharing","build-a","extra"]'}),
    event("sharing","build-a",now,{tags:[...valid.tags,["url","https://example.org"]]}),
    event("waiting","build-a",now),event("stopped","build-b",now),
    event("copying","",now),event("fake","build-b",now)
  ]) ws.receive("EVENT","pool",data);
  tick();
  assert.deepEqual(latest(),{online:3,ready:3,reports:[],requests:[]});
  for (const rejected of [pool.request("unknown"),pool.report("request","build-a"),
    pool.report("verified",""),pool.report("waiting","build-a")]) await assert.rejects(rejected,/Invalid/);
  assert.equal(ws.sent.length,1);
  ws.receive("EVENT","pool",valid);
  tick();
  assert.equal(latest().reports.length,1);
});

test("requests and host reports deduplicate, resolve ties and expire on independent schedules",t=>{
  const {join,clock,tick}=network(t);
  const {connections,open,latest}=join();
  open();
  const now=clock.now;
  const tied=[event("verified","build-a",now),event("sharing","build-b",now)].sort((a,b)=>a.id<b.id?-1:1);
  for (const e of [tied[1],tied[0],tied[1],event("request","build-a",now-4),
    event("request","build-b",now-2),event("request","build-a",now-1)]) {
    for (const ws of connections) ws.receive("EVENT","pool",e);
  }
  tick();
  assert.deepEqual(latest().requests,[{name:"build-b",created:now-2},{name:"build-a",created:now-1}]);
  assert.equal(latest().reports.length,1);
  assert.equal(latest().reports[0].state,JSON.parse(tied[0].content)[0]);
  clock.now+=300; tick(5000); tick();
  assert.equal(latest().reports.length,0);
  assert.equal(latest().requests.length,2);
  clock.now+=86400; tick(5000); tick();
  assert.equal(latest().requests.length,0);
});

test("timeouts, rejection and superseded reports never produce a false confirmation",async t=>{
  const {join,tick}=network(t);
  const {pool,connections,latest,open}=join();
  open();
  const first=pool.request("build-a");
  for (const ws of connections) ws.receive("OK",ws.sent.at(-1)[1].id,false,"blocked");
  await assert.rejects(first,/No relay confirmed/);
  const second=pool.request("build-b");
  tick(1100);
  await assert.rejects(second,/No relay confirmed/);
  const stale=pool.report("waiting");
  const old=connections[0].sent.at(-1)[1];
  const stopped=pool.report("stopped");
  await assert.rejects(stale);
  for (const ws of connections) {
    ws.receive("OK",old.id,true);
    ws.receive("OK",ws.sent.at(-1)[1].id,true);
  }
  assert.equal(await stopped,3);
  tick();
  assert.deepEqual(latest(),{online:3,ready:3,reports:[],requests:[]});
});

test("retry resubscribes, ignores stale sockets and close cancels all work",async t=>{
  const {join,sockets,tick}=network(t);
  const {connections,open,latest,pool,updates}=join();
  open();
  connections[0].close();
  tick();
  assert.equal(latest().online,2);
  assert.equal(latest().ready,2);
  const posting=pool.request("build-a");
  const id=connections[1].sent.at(-1)[1].id;
  connections[0].receive("OK",id,true);
  tick(650);
  const retry=sockets[3];
  retry.open();
  assert.equal(retry.sent[0][0],"REQ");
  assert.equal(retry.sent[1][1].id,id);
  retry.receive("OK",id,true);
  tick(160);
  assert.equal(await posting,1);
  const pending=pool.report("waiting");
  const count=updates.length;
  pool.close(); pool.close();
  await assert.rejects(pending,/closed/i);
  await assert.rejects(pool.request("build-b"),/closed/i);
  tick(120000);
  assert.equal(updates.length,count);
  assert.equal(sockets.length,4);
  assert.ok(sockets.every(socket=>socket.closed));
});
