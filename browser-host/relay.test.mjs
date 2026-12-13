import assert from "node:assert/strict";
import { on, once } from "node:events";
import { createServer } from "node:http";
import { test } from "node:test";
import { WebSocket } from "ws";
import { schnorr } from "@noble/curves/secp256k1.js";
import { connectPool } from "./pool-wire.js";
import { kind, sign, topic } from "./proof.js";
import { attachRelay } from "./roundtrip/relay.mjs";

const now=()=>Math.floor(Date.now()/1000);
const query={kinds:[kind],"#t":[topic]};
const key=schnorr.utils.randomSecretKey();
const pubkey=Buffer.from(schnorr.getPublicKey(key)).toString("hex");
function report(time,state="waiting",extra={}) {
  const tags=[["d",topic+":host"],["t",topic],["expiration",String(time+300)]];
  return sign(key,pubkey,{kind,created_at:time,tags,content:JSON.stringify([state,""]),...extra});
}

async function fixture(t) {
  const server=createServer();
  server.listen(0,"127.0.0.1");
  await once(server,"listening");
  const host="127.0.0.1:"+server.address().port;
  const origin="http://"+host;
  const relay=attachRelay(server,origin);
  const pools=[];
  t.after(async()=>{
    for (const pool of pools) pool.close();
    relay.close();
    server.close();
    await once(server,"close");
  });
  const open=(room,from=origin)=>new WebSocket("ws://"+host+"/relay/"+room,{origin:from});
  async function join(room) {
    const ws=open(room),messages=on(ws,"message");
    await once(ws,"open");
    const send=(...frame)=>ws.send(JSON.stringify(frame));
    const read=async()=>JSON.parse((await messages.next()).value[0]);
    return {send,read,async submit(event,expected=true) {
      send("EVENT",event);
      assert.deepEqual((await read()).slice(0,3),["OK",event.id,expected]);
    }};
  }
  async function client() {
    let ready,index=0;
    const synced=new Promise(resolve=>{ready=resolve;});
    // Ignore the production URL unconditionally. Only open local sockets.
    class LocalSocket { constructor(){ return open(index++%3); } }
    const pool=connectPool(["yolos-tiny"],state=>{ if (state.ready===3) ready(); },
      {WebSocket:LocalSocket});
    pools.push(pool);
    await synced;
    return pool;
  }
  return {open,join,client,relay,server};
}

test("upgrades require the exact route and origin, closing leaves HTTP running",{timeout:5000},async t=>{
  const {open,relay,server}=await fixture(t);
  for (const [route,from] of [[0,"http://other.invalid"],[3],["0?extra"],["0/"]])
    await assert.rejects(once(open(route,from),"open"));
  const ws=open(2);
  await once(ws,"open");
  const closed=once(ws,"close");
  relay.close();
  await closed;
  assert.ok(server.listening);
  assert.equal(server.listenerCount("upgrade"),0);
});

test("rejects tampered IDs, signatures, invalid topics, expiries and skew",{timeout:5000},async t=>{
  const {join,relay}=await fixture(t);
  const ws=await join(0),time=now(),e=report(time);
  for (const bad of [
    {...e,id:"a".repeat(64)}, {...e,sig:"b".repeat(128)}, {...e,content:"changed"},
    report(time,"waiting",{tags:[e.tags[0],["t","other"],e.tags[2]]}),
    report(time,"waiting",{tags:[...e.tags.slice(0,2),["expiration",String(time+301)]]}),
    report(time-300), report(time+60)
  ]) await ws.submit(bad,false);
  assert.deepEqual(relay.events(),[]);
  await ws.submit(e);
  await ws.submit(e);
  assert.deepEqual(relay.events(),[e]);
});

test("replay is isolated, addressable, filtered and expires",{timeout:5000},async t=>{
  const {join,relay}=await fixture(t);
  const writer=await join(0),reader=await join(0),other=await join(1);
  const time=now();
  const [low,high]=[report(time),report(time,"stopped")].sort((a,b)=>a.id.localeCompare(b.id));
  const older=report(time-5),expiredSoon=report(time-299);
  await writer.submit(high);
  await writer.submit(low);
  await writer.submit(high,false);
  await writer.submit(older,false);
  other.send("REQ","test",query);
  assert.deepEqual(await other.read(),["EOSE","test"]);
  await other.submit(low);
  assert.deepEqual(await other.read(),["EVENT","test",low]);
  assert.deepEqual(relay.events(),[high,low]);
  const request=report(time-2,"request",{content:'["request","yolos-tiny"]',
    tags:[["d",topic+":request:yolos-tiny"],["t",topic],["expiration",String(time-2+86400)]]});
  await writer.submit(request);
  for (const [params,expected] of [[{},[low,request]],[{limit:1},[low]],[{since:time},[low]],
    [{since:time+1},[]],[{limit:0},[]],[{"#p":[pubkey]},[]]]) {
    reader.send("REQ","test",{...query,...params});
    for (const event of expected) assert.deepEqual(await reader.read(),["EVENT","test",event]);
    assert.deepEqual(await reader.read(),["EOSE","test"]);
  }
  const third=await join(2);
  t.mock.timers.enable({apis:["Date"],now:time*1000});
  await third.submit(expiredSoon);
  t.mock.timers.tick(1000);
  third.send("REQ","test",query);
  assert.deepEqual(await third.read(),["EOSE","test"]);
});

test("live subscriptions honor recipient filters and CLOSE",{timeout:5000},async t=>{
  const {join}=await fixture(t);
  const ws=await join(0),rtc="repo-ing-rtc-v1",time=now();
  const target={kinds:[kind],"#t":[rtc],"#p":[pubkey]};
  const msg=report(time,"",{content:"YWJj",tags:[["d",rtc+":"+pubkey],["t",rtc],
    ["p",pubkey],["expiration",String(time+60)]]});
  for (const [id,f] of [["wrong",{...target,"#p":["d".repeat(64)]}],["right",target],["pool",query]]) {
    ws.send("REQ",id,f);
    assert.deepEqual(await ws.read(),["EOSE",id]);
  }
  ws.send("CLOSE","pool");
  await ws.submit(report(time));
  await ws.submit(msg);
  assert.deepEqual(await ws.read(),["EVENT","right",msg]);
});

test("real pool clients get three ACKs and exchange encrypted signaling over loopback",{timeout:5000},async t=>{
  const {client,relay}=await fixture(t);
  const [a,b]=await Promise.all([client(),client()]);
  assert.equal(await a.request("yolos-tiny"),3);
  assert.equal(await b.report("waiting"),3);
  const incoming=new Promise(resolve=>b.onSignal((sender,data)=>resolve({sender,data})));
  await a.sendSignal(b.pubkey,{example:"roundtrip"});
  assert.deepEqual(await incoming,{sender:a.pubkey,data:{example:"roundtrip"}});
  const events=relay.events();
  assert.equal(events.length,3);
  assert.ok(!events[2].content.includes("roundtrip"));
});
