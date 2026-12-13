import { once } from "node:events";
import { withBitswap } from "@helia/bitswap";
import { withLibp2pLight } from "@helia/libp2p/light";
import { identify } from "@libp2p/identify";
import { noise } from "@libp2p/noise";
import { webSockets } from "@libp2p/websockets";
import { yamux } from "@libp2p/yamux";
import { createHeliaLight } from "helia/light";
import { verifyRetrieval } from "../retrieval.js";

// A fresh, memory-only receiver for a single inbound browser connection.
// No discovery, routing services, gateways or outbound socket dials.
export async function listenBitswap() {
  let admitted=false,used=false,identified,closing;
  const lifetime=new AbortController();
  const node=withBitswap(withLibp2pLight(createHeliaLight(),{
    addresses:{listen:["/ip4/127.0.0.1/tcp/0/ws"]},
    peerDiscovery:[],
    transports:[webSockets()],
    connectionEncrypters:[noise()],
    streamMuxers:[yamux()],
    services:{identify:identify()},
    connectionGater:{
      denyDialMultiaddr:()=>true,
      denyOutboundConnection:()=>true,
      denyInboundConnection:conn=>!conn.remoteAddr.toString().startsWith("/ip4/127.0.0.1/tcp/"),
      denyInboundEncryptedConnection() {
        if (admitted) return true;
        admitted=true;
        return false;
      }
    }
  }));
  const close=()=>{
    lifetime.abort();
    return closing??=node.stop();
  };
  async function verify(item,browserPeer) {
    lifetime.signal.throwIfAborted();
    if (used) throw new Error("Bitswap receiver already used.");
    used=true;
    const signal=AbortSignal.any([lifetime.signal,AbortSignal.timeout(60_000)]);
    if (!identified) await once(node.libp2p,"peer:identify",{
      signal:AbortSignal.any([signal,AbortSignal.timeout(10_000)])
    });
    const {peerId,connection,protocols}=identified;
    const provider=peerId.toCID();
    if (provider.toString()!==browserPeer || connection.remotePeer.toCID().toString()!==browserPeer ||
        connection.direction!=="inbound" || connection.status!=="open" ||
        !protocols.includes("/ipfs/bitswap/1.2.0")) throw new Error("Unexpected Bitswap peer.");

    async function readBlock(cid) {
      if (await node.blockstore.has(cid,{signal})) throw new Error("Unexpected cached block.");
      const chunks=[],sources=[];
      const onProgress=event=>{
        if (event.type==="helia:block-broker:receive-block") sources.push(event.detail);
      };
      for await (const data of node.blockstore.get(cid,{signal,onProgress,providers:[provider]}))
        chunks.push(data);
      const [source]=sources;
      if (sources.length!==1 || source.broker!=="bitswap" ||
          !provider.equals(source.provider) || !cid.equals(source.cid))
        throw new Error("Unverified Bitswap block source.");
      // Discard the sole unpinned block. Even a repeated CID must be
      // received from the peer again, never served from Helia's cache.
      await node.gc({signal});
      return Buffer.concat(chunks);
    }
    return verifyRetrieval({items:[item],readBlock,signal});
  }
  try {
    await node.start();
    // Identify can finish while the browser's dial result is in transit.
    node.libp2p.addEventListener("peer:identify",event=>{identified=event.detail;},{once:true});
    const address=node.libp2p.getMultiaddrs()[0]?.toString();
    if (!/^\/ip4\/127\.0\.0\.1\/tcp\/[1-9]\d*\/ws\/p2p\/\w+$/.test(address))
      throw new Error("Expected a loopback Bitswap listener.");
    return {address,verify,close};
  } catch (error) {
    await close();
    throw error;
  }
}
