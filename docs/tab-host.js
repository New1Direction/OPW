import { $, el, link } from "./ui.js";
import { amount } from "./archive.js";

const db="repo.ing.ipfs.session.v1";
const lock="repo.ing.ipfs.host";
const isSupported=()=>window.isSecureContext && navigator.locks && window.indexedDB &&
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

function describe(event,bytes) {
  let title,detail;
  const {phase}=event;
  $("downloadBar").hidden=phase!=="download";
  if (phase==="download") {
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
    title="Preparing this tab";
    detail="Checking storage and loading the IPFS software.";
  }
  $("sessionPanel").classList.toggle("connected",phase==="network" && event.announced>0);
  $("sessionTitle").textContent=title;
  $("sessionDetail").textContent=detail;
  $("sessionLink").textContent=title+" · View session";
}

// This document grants no external fetch or WebSocket access. Only create
// the isolated network frame after a click. Its lifetime bounds all peer work.
function session(items,bytes,signal) {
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
      if (data.phase==="failed") return finish(data.message);
      if (data.phase==="ready") clearTimeout(timeout);
      describe(data,bytes);
    };
    frame.onload=()=>{
      if (signal.aborted || done) return finish();
      frame.contentWindow.postMessage({type:"opw-host",items},location.origin,[port2]);
    };
    frame.src="host-session.html";
    document.body.append(frame);
  });
}

export function browserHost(entries) {
  let running=null,selection=[],total=0;
  const result=$("sessionResult");
  const supported=isSupported();
  function message(text,bad=false) {
    result.hidden=!text;
    result.classList.toggle("problem",bad);
    result.textContent=text;
  }
  function busy(active) {
    $("budgetControls").inert=$("selectionPanel").inert=active;
    $("setupHost").hidden=active;
    $("sessionPanel").hidden=$("sessionNotice").hidden=!active;
    $("quickStop").disabled=$("stopHost").disabled=false;
    $("stopHost").textContent="Stop & clear files";
  }
  function stop() {
    if (!running) return;
    $("quickStop").disabled=$("stopHost").disabled=true;
    $("stopHost").textContent="Clearing files…";
    running.abort();
  }
  $("stopHost").onclick=$("quickStop").onclick=stop;
  window.addEventListener("pagehide",stop);
  // A tab crash may have prevented deletion. Never touch a live session.
  if (supported) {
    navigator.locks.request(lock,{ifAvailable:true},async lease=>{
      if (lease) await clearDatabase();
    }).catch(()=>message("Browser storage is unavailable. Try a regular window or use Kubo.",true));
  }
  $("startHost").onclick=async event=>{
    if (!event.isTrusted || running || $("startHost").disabled || !selection.length) return;
    if (top!==self) return message("Open this site in its own tab to host files.",true);
    const items=selection,bytes=total;
    running=new AbortController();
    const {signal}=running;
    busy(true);
    describe({},bytes);
    try {
      await navigator.locks.request(lock,{ifAvailable:true},async lease=>{
        if (!lease) throw new Error("Another tab is hosting. Stop that session before starting a new one.");
        await clearDatabase();
        await capacity(bytes);
        if (signal.aborted) return;
        try { await session(items,bytes,signal); }
        finally { await clearDatabase(); }
      });
      message("Stopped. Temporary hosting files cleared.");
    } catch (error) {
      message(error.message || "Hosting stopped. Check available browser storage and retry.",true);
    } finally {
      running=null;
      busy(false);
    }
  };
  function update(selected,bytes,valid) {
    if (running) return;
    const folders=new Set([...selected].map(item=>item.folder));
    selection=entries.filter(item=>item.folder && folders.has(item.folder))
      .map(item=>({...item,selected:selected.has(item)}));
    total=bytes;
    $("startLabel").textContent=bytes?"Start hosting · "+amount(bytes):"Select a model to host";
    $("startHost").disabled=!valid || !supported;
    $("selectionTitle").textContent=(selected.size===1?[...selected][0].title:selected.size+" builds")+
      " · Files and licenses";
    $("selectionDetails").hidden=!selected.size;
    $("selectionSources").replaceChildren(...selection.map(e=>{
      const license=e.licenseUrl?link(e.licenseUrl,e.license):e.license;
      return el("p","",link(e.url,e.name)," · ",license,e.selected?"":" · Included in shared folder");
    }));
    message("");
    if (!supported) message("This browser lacks a required hosting feature. Try a current desktop browser or use Kubo.",true);
    // Conditional builds can share a folder. Require an authorized entry
    // covering every file before staging any part of that folder.
    for (const folder of folders) {
      const siblings=selection.filter(e=>e.folder===folder);
      const sizes=new Map(siblings.flatMap(e=>e.files.map(f=>[f.path,f.bytes])));
      if ([...sizes.values()].reduce((a,b)=>a+b,0)!==siblings[0].folderBytes) {
        $("startHost").disabled=true;
        message("This shared folder includes other builds. Review their licenses and enter their IDs before using browser hosting.",true);
        break;
      }
    }
  }
  return {update,active:()=>!!running};
}
