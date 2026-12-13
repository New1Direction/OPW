import assert from "node:assert/strict";
import { once } from "node:events";
import { test } from "node:test";
import { setTimeout as delay } from "node:timers/promises";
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

async function peers(t) {
  const receiver=await listenBitswap();
  t.after(receiver.close);
  assert.match(receiver.address,/^\/ip4\/127\.0\.0\.1\/tcp\/\d+\/ws\/p2p\//);
  const host=withBitswap(withLibp2pLight(createHeliaLight(),{
    addresses:{listen:[]},peerDiscovery:[],transports:[webSockets()],
    connectionEncrypters:[noise()],streamMuxers:[yamux()],services:{identify:identify()},
    connectionGater:{denyDialMultiaddr:ma=>!ma.toString().startsWith("/ip4/127.0.0.1/tcp/")}
  }));
  t.after(()=>host.stop());
  await importSelection({items:[item],store:host.blockstore,fetcher:url=>
    new Response(url.endsWith("/fixture.json")?"{}":url.includes("README.txt")?readme:payload)});
  await host.start();
  const peer=host.libp2p.peerId.toCID().toString();
  const dial=()=>host.libp2p.dial(multiaddr(receiver.address),{signal:AbortSignal.timeout(5000)});
  return {host,receiver,peer,dial};
}

test("retrieve all six synthetic blocks over loopback even if identify finishes before verify",{timeout:15000},async t=>{
  const {host,receiver,peer,dial}=await peers(t);
  await Promise.all([once(host.libp2p,"peer:identify",{signal:AbortSignal.timeout(5000)}),dial()]);
  await delay(50);
  assert.deepEqual(await receiver.verify(item,peer),{bytes:item.folderBytes+item.manifestBytes,blocks:6});
  await assert.rejects(receiver.verify(item,peer),/already used/);
});

test("wait for the authenticated browser peer and reject a mismatched identity",{timeout:15000},async t=>{
  const {receiver,peer,dial}=await peers(t);
  await Promise.all([assert.rejects(receiver.verify(item,peer+"x"),/Unexpected Bitswap peer/),dial()]);
});

test("enforce file SHA-256 in addition to the received block CIDs",{timeout:15000},async t=>{
  const {receiver,peer,dial}=await peers(t);
  const changed={...item,files:item.files.map(file=>({...file,sha256:"0".repeat(64)}))};
  await Promise.all([assert.rejects(receiver.verify(changed,peer),/SHA-256 mismatch/),dial()]);
});

test("closing the receiver cancels pending identify and is idempotent",{timeout:5000},async()=>{
  const receiver=await listenBitswap();
  const pending=assert.rejects(receiver.verify(item,"missing"),{name:"AbortError"});
  await Promise.all([receiver.close(),receiver.close(),pending]);
});
