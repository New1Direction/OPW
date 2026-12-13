import { createHeliaLight } from "helia/light";
import { withLibp2p } from "@helia/libp2p";
import { withBitswap } from "@helia/bitswap";
import { limitBitswap, protocol } from "./upload-limit.js";

// Session identities and pin metadata live in memory. Verified blocks are
// held in an exclusive browser database until the session ends.
export function createPeer(store,options={},limiter) {
  if (typeof limiter?.take!=="function") throw new Error("An upload limit is required.");
  const helia=withLibp2p(createHeliaLight({blockstore:store}),{
    connectionManager:{maxConnections:24,maxParallelDials:4},
    ...options
  });
  // Helia starts mixins in registration order. Failure to install the
  // limiter must prevent the Bitswap broker from registering its handler.
  helia.addMixin({name:"upload-budget",start(node) {
    node.libp2p.use(protocol,limitBitswap(limiter));
  }});
  return withBitswap(helia,{
    protocols:[protocol],maxWantListSize:8,sendBlocksConcurrency:1,sendBlocksMaxQueueLength:4,
    runOnLimitedConnections:true,
    maxInboundStreams:8,maxOutboundStreams:16,messageSendConcurrency:4
  });
}

export function listenAddress(peer) {
  return peer.getMultiaddrs().find(addr=>addr.toString().split("/").includes("p2p-circuit"));
}

// Count actual ADD_PROVIDER sends, not an empty router result. These are
// advertisements, not receipts proving that a remote peer downloaded data.
export async function announce(dht,cid,signal) {
  let sent=false;
  try {
    for await (const event of dht.provide(cid,{signal})) {
      if (event.name==="PEER_RESPONSE" && event.messageName==="ADD_PROVIDER") sent=true;
    }
  } catch (error) {
    if (!sent) throw error;
  }
  return sent;
}
