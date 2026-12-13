import { $, el, link } from "./ui.js";
import { setupLimits } from "./limits-ui.js";
import { amount } from "./archive.js";
import { isSupported, cleanIdle, describe, ownSession } from "./host-runtime.js?v=10";

const windowInfo="You can close this catalog tab. Keep the host window open and your device awake.";
const tabInfo="Keep this tab open to share. Closing it ends the session.";

// The pilot has a single fixed public target. Reject a changed catalog
// instead of letting an invitation silently opt into the general queue.
export const pilotUntil=Date.UTC(2026,11,14,19,19,7);
export const isPilotBuild=item=>item?.name==="yolos-tiny" && item.conditional===false &&
  item.folderBytes===25_999_288 && item.manifestBytes===2396 &&
  item.folder==="bafybeie5racfgp5j4aludzjhxm534ycbtutm7jw3zt2k2imlu2odqra22i" &&
  item.manifest==="bafkreibrmjbz2fufuha4zjk5ut4gog65o4ht6rp26wcc3pwwqpokprxari";

// The small window owns the network frame, storage lock and cancellation.
// The catalog is only a remote control. Losing the port must never stop it.
function separateSession(child,items,bytes,signal,report,limits,pool=false,pilot=false) {
  return new Promise((resolve,reject)=>{
    let port,finished=false;
    const url=new URL(pool?"host-window.html?v=10":"host-window.html",location.href);
    function finish(error) {
      if (finished) return;
      finished=true;
      clearTimeout(timer);
      clearInterval(check);
      window.removeEventListener("message",connect);
      signal.removeEventListener("abort",stop);
      port?.close();
      if (error) reject(new Error(error)); else resolve();
    }
    function gone() {
      finish("Host window closed or reloaded. Sharing ended.");
      cleanIdle().catch(()=>{});
    }
    function stop() {
      if (port) port.postMessage("stop");
      else {
        // The window has no selection yet. Do not send data after cancellation.
        finish("Stopped before any files were requested.");
        if (!child.closed) child.close();
      }
    }
    function connect(event) {
      if (event.origin!==url.origin || event.source!==child ||
          event.data?.type!=="repo.ing.host.ready" || port || finished) return;
      try {
        if (child.location.href!==url.href) return;
        const {port1,port2}=new MessageChannel();
        port=port1;
        port.onmessage=({data})=>{
          if (data.phase==="gone") return gone();
          if (data.phase==="closed") return finish();
          if (data.phase==="failed") return finish(data.message);
          report(data);
        };
        child.postMessage({type:"repo.ing.host.start",items,bytes,pool,pilot,limits,
          light:document.documentElement.classList.contains("light")},url.origin,[port2]);
        clearTimeout(timer);
        window.removeEventListener("message",connect);
      } catch {
        finish("Could not connect to the host window. Try again or choose This tab.");
      }
    }
    const timer=setTimeout(()=>finish("The host window did not load. Try again or choose This tab."),20000);
    const check=setInterval(()=>{ if (child.closed) gone(); },800);
    window.addEventListener("message",connect);
    signal.addEventListener("abort",stop,{once:true});
  });
}

export function openVolunteer(items,bytes,signal,report,pilot,limits) {
  const child=window.open("host-window.html?v=10","_blank","popup,width=445,height=580,resizable=yes,scrollbars=yes");
  if (!child) throw new Error("Host window blocked. Allow pop-ups for this site and try again.");
  return {focus:()=>child.focus(),finished:separateSession(child,items,bytes,signal,report,limits,true,pilot)};
}

export function browserHost(entries,exportList) {
  let running=null,selection=[],total=0;
  const result=$("sessionResult");
  const limits=setupLimits("host");
  const supported=isSupported();
  const mode=()=>$("appHost").checked?"app":$("inlineHost").checked?"tab":"window";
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
    $("showWindow").hidden=!running?.child;
  }
  function stopping() {
    $("quickStop").disabled=$("stopHost").disabled=true;
    $("stopHost").textContent="Clearing files…";
  }
  function stop() {
    if (!running) return;
    stopping();
    running.control.abort();
  }
  $("stopHost").onclick=$("quickStop").onclick=stop;
  $("showWindow").onclick=()=>running?.child?.focus();
  window.addEventListener("pagehide",()=>{ if (!running?.child) stop(); });
  const cleanup=supported && cleanIdle().catch(()=>{
    message("Browser storage is unavailable. Try a regular window or use your IPFS app.",true);
  });
  $("startHost").onclick=async event=>{
    if (!event.isTrusted || running || $("startHost").disabled || !selection.length) return;
    if (top!==self) return message("Open this site in its own tab to host files.",true);
    const items=selection,bytes=total;
    if (mode()==="app") {
      exportList(items.filter(item=>item.selected));
      return;
    }
    let child=null;
    if (mode()==="window") {
      // Open synchronously in this click. Never implicitly start a different mode.
      try { child=window.open("host-window.html","_blank","popup,width=430,height=460,resizable=yes,scrollbars=yes"); }
      catch { /* Some browser policies throw instead of returning null. */ }
      if (!child) return message("Host window blocked. Allow pop-ups for this site or choose This tab.",true);
    }
    const control=new AbortController();
    let exhausted=false;
    $("uploadMeter").hidden=true;
    running={control,child};
    busy(true);
    describe({},bytes);
    $("sessionInfo").textContent=child?"Keep this tab open until the host window is ready.":tabInfo;
    const report=event=>{
      if (event.phase==="quota") exhausted=true;
      if (event.phase==="stopping") return stopping();
      if (event.phase==="owned" && child) $("sessionInfo").textContent=windowInfo;
      describe(event,bytes);
    };
    try {
      if (child) await separateSession(child,items,bytes,control.signal,report,limits.read());
      else {
        await cleanup;
        if (!control.signal.aborted) await ownSession(items,bytes,control.signal,report,limits.read());
      }
      message((exhausted?"Upload limit reached.":"Stopped.")+" Temporary hosting files cleared.");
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
    const app=mode()==="app";
    $("hostLimits").hidden=app;
    limits.update(bytes);
    $("modeInfo").textContent=app?
      "Already run an IPFS node? Import this list and pin the files to keep sharing after you quit your browser.":
      mode()==="window"?"Close this tab once the host window is ready. Leave the host window open.":"Share here until you close this tab.";
    $("startLabel").textContent=!bytes?"Select a model to host":app?"Download IPFS list":"Start hosting · "+amount(bytes);
    $("startHost").disabled=!valid || (!app && !supported);
    $("appGuide").hidden=!app;
    $("shareWarning").textContent=app?
      "The list contains IDs only. Pinning downloads the files and uses upload bandwidth. Your IP address and IDs may be public.":
      "Peers can see your IP address and the content IDs you host. Sharing uses disk space and upload bandwidth.";
    $("selectionTitle").textContent=(selected.size===1?[...selected][0].title:selected.size+" builds")+
      " · Files and licenses";
    $("selectionDetails").hidden=!selected.size;
    $("selectionSources").replaceChildren(...selection.map(e=>{
      const license=e.licenseUrl?link(e.licenseUrl,e.license):e.license;
      return el("p","",link(e.url,e.name)," · ",license,e.selected?"":" · Included in shared folder");
    }));
    message("");
    if (!app && !supported) message("This browser lacks a required hosting feature. Try a current desktop browser or use Kubo.",true);
    // Conditional builds can share a folder. Require an authorized entry
    // covering every file before staging any part of that folder.
    for (const folder of folders) {
      const siblings=selection.filter(e=>e.folder===folder);
      const sizes=new Map(siblings.flatMap(e=>e.files.map(f=>[f.path,f.bytes])));
      if ([...sizes.values()].reduce((a,b)=>a+b,0)!==siblings[0].folderBytes) {
        $("startHost").disabled=true;
        message("This shared folder includes other builds. Review their licenses and enter their IDs before hosting.",true);
        break;
      }
    }
  }
  return {update,active:()=>!!running};
}
