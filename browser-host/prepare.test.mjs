import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { IDBBlockstore } from "blockstore-idb";
import { selectBuild } from "./pilot/limits.js";
import { prepare } from "./roundtrip/prepare.js";

const item=selectBuild(JSON.parse(readFileSync(new URL("../docs/ipfs.json",import.meta.url))));
const address="/ip4/127.0.0.1/tcp/9031/ws/p2p/12D3KooWPYLxDoeRcGq6a5EC2iD2X9nEkKJ5P8Hv7Dpp6bBxmwnF";

test("reject catalog drift or external peers before loading the host",async()=>{
  for (const changes of [{name:"unknown"},{code:true},{manifest:"wrong"},{folder:"wrong"},
    {files:item.files.map(f=>({...f,sha256:"0".repeat(64)}))},
    {files:item.files.map(f=>({...f,cid:item.folder}))}])
    await assert.rejects(prepare({...item,...changes},address,assert.fail,assert.fail),/Unexpected/);
  for (const bad of ["",address.replace("127.0.0.1","192.0.2.1"),address+"/p2p-circuit"])
    await assert.rejects(prepare(item,bad,assert.fail,assert.fail),/loopback/);
});

function fixture(t,{missing,early,announced=0}={}) {
  const events=[];
  t.mock.method(IDBBlockstore.prototype,"destroy",async()=>{
    await new Promise(resolve=>setImmediate(resolve));
    events.push("deleted");
  });
  function createPeer(store,options,limiter) {
    assert.equal(typeof limiter.take,"function");
    assert.deepEqual(options.addresses.listen,[]);
    assert.deepEqual(options.peerDiscovery,[]);
    assert.ok(options.connectionGater.denyDialMultiaddr("/ip4/203.0.113.1/tcp/1234"));
    return {
      pins:{async isPinned(cid,{offline}) {
        assert.ok(offline);
        events.push(cid.toString());
        return cid.toString()!==missing;
      }},
      libp2p:{peerId:{toCID:()=>"peer"},dial:async ma=>events.push(ma.toString())}
    };
  }
  async function runSession(items,db,signal,report,create) {
    assert.deepEqual(items,[item]);
    assert.match(db,/^opw-roundtrip-/);
    if (early) throw new Error("Could not import.");
    create();
    report({phase:"network",announced,roots:3,relay:false});
    await new Promise(resolve=>signal.addEventListener("abort",resolve,{once:true}));
    events.push("stopped");
  }
  return {events,load:async()=>[{runSession},{createPeer}]};
}

test("await all pin checks before dialing, and await shutdown before deleting storage once",async t=>{
  const {events,load}=fixture(t);
  const host=await prepare(item,address,()=>{},load);
  assert.equal(host.peer,"peer");
  assert.deepEqual(events,[item.folder,item.manifest,...item.files.map(f=>f.cid),address]);
  await Promise.all([host.close(),host.close()]);
  assert.deepEqual(events.slice(-2),["stopped","deleted"]);
  assert.equal(events.filter(e=>e==="deleted").length,1);
});

for (const fault of [{early:true},{missing:item.files[0].cid},{announced:1}]) {
  test("tear down failed host before any dial with "+Object.keys(fault)[0],async t=>{
    const {events,load}=fixture(t,fault);
    await assert.rejects(prepare(item,address,()=>{},load),/Could not import|Missing pin|Unexpected IPFS/);
    assert.equal(events.at(-1),"deleted");
    assert.ok(!events.includes(address));
  });
}
