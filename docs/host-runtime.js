import { $ } from "./ui.js";
import { validLimits, meter } from "./limits-ui.js";
import { amount } from "./archive.js";

export const db="repo.ing.ipfs.session.v1";
const lock="repo.ing.ipfs.host";
export const isSupported=()=>window.isSecureContext && navigator.locks && window.indexedDB &&
  navigator.storage?.estimate && window.RTCPeerConnection && window.AbortSignal?.any;

function clearDatabase() {
  return new Promise((resolve,reject)=>{
    const req=indexedDB.deleteDatabase(db);
    const fail=()=>reject(new Error("Could not clear temporary files. Close other hosting tabs and reload."));
    req.onsuccess=()=>resolve();
    req.onerror=req.onblocked=fail;
  });
}

async function capacity(bytes) {
  const {quota,usage}=await navigator.storage.estimate();
  const free=Math.max(0,quota-usage);
  // Quota is an estimate. Leave room for block indexes and incomplete writes.
  if (!Number.isFinite(free) || bytes*1.1+32*1024*1024>free) {
    throw new Error("Not enough browser storage. "+(Number.isFinite(free)?amount(free)+" available. ":"")+
      "Choose fewer folders or use the Kubo option.");
  }
}

export function describe(event,bytes) {
  let title,detail;
  const {phase}=event;
  if (phase==="upload" || phase==="quota") {
    meter(event);
    return $("sessionTitle").textContent;
  }
  $("downloadBar").hidden=phase!=="download";
  if (phase==="waiting") {
    title=event.ready?"Waiting for requests":"Connecting to pool";
    detail=event.ready?"Watching the queue for a model that fits your limit.":
      "Connecting to the public queue. No files will be downloaded until a request matches.";
  } else if (phase==="download") {
    $("downloadBar").max=bytes;
    $("downloadBar").value=event.bytes;
    title="Downloading and checking files";
    detail=amount(event.bytes)+" of "+amount(bytes)+" · "+event.label;
  } else if (phase==="pinning") {
    title="Files verified";
    detail="Pinning the verified blocks in this browser.";
  } else if (phase==="connecting") {
    title="Connecting to IPFS";
    detail="Looking for peers and a relay to accept incoming connections.";
  } else if (phase==="network") {
    const {peers,announced,relay,roots}=event;
    title=!peers?"Waiting for peers":!relay?"Waiting for a relay":!announced?"Announcing files":"Sharing on IPFS";
    detail=peers+" connected peer"+(peers===1?"":"s")+" · "+announced+" of "+roots+" IDs announced. "+
      (announced?"Downloads depend on network reachability.":"Files are verified locally. We’ll keep trying to announce them.");
  } else {
    title="Preparing to host";
    detail="Checking storage and loading the IPFS software.";
  }
  $("sessionPanel").classList.toggle("connected",phase==="network" && event.announced>0);
  $("sessionTitle").textContent=title;
  $("sessionDetail").textContent=detail;
  if ($("sessionLink")) $("sessionLink").textContent=title+" · View session";
  return title;
}

// This document grants no external fetch or WebSocket access. Only create
// the isolated network frame after a click. Its lifetime bounds all peer work.
function session(items,signal,report,limits,limiter) {
  return new Promise((resolve,reject)=>{
    const frame=document.createElement("iframe");
    frame.hidden=true;
    frame.title="IPFS browser session";
    const {port1,port2}=new MessageChannel();
    let done=false;
    let timeout=setTimeout(()=>finish("The hosting software did not load. Refresh and try again."),30000);
    function finish(error) {
      if (done) return;
      done=true;
      clearTimeout(timeout);
      signal.removeEventListener("abort",stop);
      port1.close();
      frame.remove();
      if (error) reject(new Error(error)); else resolve();
    }
    function stop() {
      clearTimeout(timeout);
      port1.postMessage("stop");
      timeout=setTimeout(()=>finish(),2500);
    }
    if (signal.aborted) return finish();
    signal.addEventListener("abort",stop,{once:true});
    port1.onmessage=({data})=>{
      if (data.phase==="closed") return finish();
      if (signal.aborted) return;
      if (data.phase==="take") {
        const respond=type=>{if (!done && !signal.aborted) port1.postMessage({type,id:data.id});};
        limiter.take(data.bytes).then(()=>respond("grant"),()=>respond("reject"));
        return;
      }
      if (data.phase==="failed") return finish(data.message);
      if (data.phase==="ready") clearTimeout(timeout);
      report(data);
    };
    frame.onload=()=>{
      if (signal.aborted || done) return finish();
      frame.contentWindow.postMessage({type:"opw-host",items,limits},location.origin,[port2]);
    };
    frame.src="host-session.html";
    document.body.append(frame);
  });
}

// Cleanup and hosting share one origin-wide lock. The window doing the work
// holds it for the whole session, independently of any catalog tabs.
export function cleanIdle() {
  return navigator.locks.request(lock,{ifAvailable:true},async lease=>{
    if (lease) await clearDatabase();
    return !!lease;
  });
}

// Reserve storage exclusively even while waiting. In pool mode the callback
// returns one catalog-approved job or null if the user stopped volunteering.
export async function ownSession(items,bytes,signal,report,limits,assign,stopChecks) {
  if (!validLimits(limits)) throw new Error("Choose an upload speed and session cap before starting.");
  const {createUploadLimit}=await import("./direct.min.js?v=10");
  const quota=new AbortController();
  const active=AbortSignal.any([signal,quota.signal]);
  const limiter=createUploadLimit(limits,event=>{
    if (event.phase==="quota") quota.abort();
    report(event);
  },active);
  const update=event=>report(event,limiter);
  await navigator.locks.request(lock,{ifAvailable:true},async lease=>{
    if (!lease) throw new Error("Another tab or window is hosting. Stop that session before starting a new one.");
    await clearDatabase();
    await capacity(bytes);
    if (signal.aborted) return;
    report({phase:"owned"});
    report({phase:"upload",sent:0,...limits});
    try {
      if (assign) {
        const job=await assign();
        if (!job || signal.aborted) return;
        if (!Number.isSafeInteger(job.bytes) || job.bytes<=0 || job.bytes>bytes)
          throw new Error("The selected folder exceeds your storage limit.");
        await capacity(job.bytes);
        items=job.items;
        report({phase:"matched",label:job.label,bytes:job.bytes,risk:job.risk});
      }
      if (!signal.aborted) await session(items,active,update,limits,limiter);
    }
    finally {
      quota.abort();
      try { await stopChecks?.(); } finally { await clearDatabase(); }
    }
  });
}

// Prevent a profile that is hosting from acting as its own verifier.
// This does not prove that two different profiles have different owners.
export function checkLease(run) {
  return navigator.locks.request(lock,{ifAvailable:true},lease=>{
    if (!lease) throw new Error("This browser is hosting or checking a build. Use a separate device.");
    return run();
  });
}
