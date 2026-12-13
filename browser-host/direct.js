import { IDBBlockstore } from "blockstore-idb";
import { checkBlocks, serveBlocks } from "./channel.js";
export { createUploadLimit } from "./upload-limit.js";

// A dedicated data-only connection. No media permissions, paid TURN servers,
// public gateways, cached verifier blocks or network-backed blockstores.
const connection=()=>new RTCPeerConnection({iceServers:[{urls:"stun:stun.cloudflare.com:3478"}]});
const channelFor=pc=>pc.createDataChannel("repo-ing-check-1",{negotiated:true,id:0,ordered:true});

function wait(target,event,ready,signal,timeout,optional=false) {
  return new Promise((resolve,reject)=>{
    function done(error) {
      clearTimeout(timer);
      target.removeEventListener(event,test);
      signal.removeEventListener("abort",stop);
      if (error) reject(error); else resolve();
    }
    const stop=()=>done(signal.reason);
    const test=()=>{if (ready()) done();};
    const timer=setTimeout(()=>done(optional?null:new Error("Could not reach this host directly.")),timeout);
    signal.addEventListener("abort",stop,{once:true});
    target.addEventListener(event,test);
    if (signal.aborted) stop(); else test();
  });
}

async function local(pc,description,signal) {
  await pc.setLocalDescription(description);
  // One encrypted message, including collected ICE candidates. Do not
  // require every STUN server to respond before trying a LAN connection.
  await wait(pc,"icegatheringstatechange",()=>pc.iceGatheringState==="complete",signal,5500,true);
  return pc.localDescription.sdp;
}

function valid(data,name,type) {
  return data?.type===type && data.name===name && typeof data.nonce==="string" &&
    /^[0-9a-f]{64}$/.test(data.nonce) && typeof data.sdp==="string" && data.sdp.length<11500 &&
    data.sdp.split(/\r?\nm=/).length===2 && /\nm=application \d+ UDP\/DTLS\/SCTP webrtc-datachannel\r?\n/.test(data.sdp);
}

async function withPeer(signal,run) {
  signal.throwIfAborted();
  const pc=connection();
  const close=()=>pc.close();
  signal.addEventListener("abort",close,{once:true});
  try {
    const channel=channelFor(pc);
    await run(pc,channel,()=>wait(channel,"open",()=>channel.readyState==="open",signal,30000));
  } finally {
    signal.removeEventListener("abort",close);
    close();
  }
}

// The host accepts one check at a time. Only the selected public folder
// can be served, even if the peer asks for anything else.
export function offerChecks({wire,items,db,signal,report,limiter}) {
  if (typeof limiter?.take!=="function") throw new Error("An upload limit is required.");
  const {name}=items.find(e=>e.selected);
  let busy=false,next=0,done;
  const stop=()=>wire.onSignal(null);
  signal.throwIfAborted();
  signal.addEventListener("abort",stop,{once:true});
  wire.onSignal(async (peer,data)=>{
    if (busy || signal.aborted || Date.now()<next ||
        !valid(data,name,"offer")) return;
    next=Date.now()+10000;
    let release;
    done=new Promise(resolve=>{release=resolve;});
    busy=true;
    try {
      report("A browser is connecting to check this copy.");
      await withPeer(signal,async (pc,channel,open)=>{
        await pc.setRemoteDescription({type:"offer",sdp:data.sdp});
        const sdp=await local(pc,await pc.createAnswer(),signal);
        signal.throwIfAborted();
        await wire.sendSignal(peer,{type:"answer",name,nonce:data.nonce,sdp});
        await open();
        const store=new IDBBlockstore(db);
        try {
          await store.open();
          signal.throwIfAborted();
          report("Sending this folder directly to a verifier.");
          await serveBlocks({channel,items,store,signal,limiter,
            finish:result=>wire.finish(name,peer,data.nonce,result)});
        } finally { await store.close(); }
      });
      report("Full transfer completed. Waiting for more checks.");
    } catch {
      if (!signal.aborted) report("Check interrupted. Still available for checks.");
    } finally { busy=false; release(); }
  });
  return ()=>done;
}

export async function checkHost({wire,host,items,signal,onProgress,posting,run,filterSDP=s=>s}) {
  const {name}=items.find(e=>e.selected);
  if (!wire.active(name,host,run!==undefined) || host===wire.pubkey) throw new Error("This host is no longer available.");
  const nonce=Array.from(crypto.getRandomValues(new Uint8Array(32)),n=>n.toString(16).padStart(2,"0")).join("");
  let result;
  try {
    await withPeer(signal,async (pc,channel,open)=>{
      let answered=false;
      wire.onSignal((peer,data)=>{
        if (answered || peer!==host || data?.nonce!==nonce || !valid(data,name,"answer")) return;
        let sdp;
        try { sdp=filterSDP(data.sdp); } catch { return; }
        answered=true;
        pc.setRemoteDescription({type:"answer",sdp}).catch(()=>pc.close());
      });
      const sdp=filterSDP(await local(pc,await pc.createOffer(),signal));
      signal.throwIfAborted();
      await wire.sendSignal(host,{type:"offer",name,nonce,sdp});
      await open();
      result=await checkBlocks({channel,items,signal,onProgress});
    });
  } finally { wire.onSignal(null); }
  signal.throwIfAborted();
  posting();
  const acks=await wire.record(name,host,nonce,result,run);
  return {acks,bytes:result.bytes,blocks:result.blocks};
}
