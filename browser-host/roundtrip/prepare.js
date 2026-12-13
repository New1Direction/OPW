import { sha256 } from "@noble/hashes/sha2.js";
import { bytesToHex } from "@noble/hashes/utils.js";
import { IDBBlockstore } from "blockstore-idb";
import { identify } from "@libp2p/identify";
import { webSockets } from "@libp2p/websockets";
import { multiaddr } from "@multiformats/multiaddr";
import { CID } from "multiformats/cid";
import { selectBuild } from "../pilot/limits.js";
import { createUploadLimit } from "../upload-limit.js";

// Lock the ordered file list as well as the two roots before making any
// request. Only the host runner gets this module and access to these sources.
const fileDigest="66cbd120a90c22faff231cd30ff8b2825848195e46b02b19bf3f106382adfbf3";

function approved(item) {
  const build=selectBuild([structuredClone(item)]);
  const files=build.files.map(f=>[f.path,f.bytes,f.sha256,f.cid,f.role]);
  if (build.code!==false || build.manifestBytes!==2396 || build.folderBytes!==25_999_288 ||
      bytesToHex(sha256(new TextEncoder().encode(JSON.stringify(files))))!==fileDigest)
    throw new Error("Unexpected host build.");
  return build;
}

// Load the browser peer only in the remote page. The production session
// imports, verifies and pins before it starts libp2p. No alternate downloads.
const loadSession=()=>Promise.all([import("../session.js"),import("../peer.js")]);

export async function prepare(item,address,onStage,load=loadSession) {
  const build=approved(item);
  if (!/^\/ip4\/127\.0\.0\.1\/tcp\/[1-9]\d{0,4}\/ws\/p2p\/[A-Za-z0-9]+$/.test(address))
    throw new Error("Expected a loopback receiver.");
  const [{runSession},{createPeer}]=await load();
  const db="opw-roundtrip-"+crypto.randomUUID();
  const stop=new AbortController();
  const signal=AbortSignal.any([stop.signal,AbortSignal.timeout(240000)]);
  const limiter=createUploadLimit({rate:2e6,total:1e9},event=>{
    if (event.phase==="quota") stop.abort();
  },signal);
  let node,cleanup,phase;
  const create=store=>node=createPeer(store,{
    addresses:{listen:[]},peerDiscovery:[],transports:[webSockets()],
    services:{identify:identify()},
    connectionGater:{denyDialMultiaddr:ma=>!ma.toString().startsWith("/ip4/127.0.0.1/tcp/")}
  },limiter);
  const ready=Promise.withResolvers();
  const session=runSession([build],db,signal,event=>{
    if (phase!==event.phase) onStage(phase=event.phase);
    if (phase==="network") ready.resolve(event);
  },create);
  // Startup failure or timeout must not be mistaken for a ready host.
  const ended=session.then(()=>{throw new Error("Host exited before it was ready.");});
  async function dispose() {
    stop.abort();
    try { await session; }
    catch (error) { if (error!==stop.signal.reason) throw error; }
    finally { await new IDBBlockstore(db).destroy(); }
  }
  const close=()=>cleanup??=dispose();
  try {
    const status=await Promise.race([ready.promise,ended]);
    if (status.announced!==0 || status.roots!==3 || status.relay) throw new Error("Unexpected IPFS network.");
    for (const root of [build.folder,build.manifest,...build.files.map(f=>f.cid)])
      if (!await node.pins.isPinned(CID.parse(root),{signal,offline:true})) throw new Error("Missing pin.");
    await node.libp2p.dial(multiaddr(address),{signal:AbortSignal.any([signal,AbortSignal.timeout(10000)])});
    return {db,peer:node.libp2p.peerId.toCID().toString(),close,limiter};
  } catch (error) {
    await close();
    throw error;
  }
}
