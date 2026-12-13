import { $ } from "./ui.js";
import { amount } from "./archive.js";
import { describe, isSupported, ownSession } from "./host-runtime.js?v=10";

// A link, reload, restored session or embedded page must never start hosting.
// Accept one live handoff from the exact catalog window. No URL or saved IDs.
function catalog(opener) {
  if (!opener || top!==self) return false;
  try {
    const url=new URL(opener.location.href);
    return url.origin===location.origin &&
      [new URL("./",location.href).pathname,new URL("index.html",location.href).pathname].includes(url.pathname);
  } catch { return false; }
}

function result(message,bad=false) {
  $("sessionPanel").hidden=true;
  $("sessionResult").hidden=false;
  $("sessionResult").classList.toggle("problem",bad);
  $("sessionResult").textContent=message;
  $("closeWindow").hidden=false;
  document.title="Hosting stopped · repo.ing";
}

async function host({items,bytes,light,pool=false,pilot=false,limits},port) {
  const send=event=>port.postMessage(event);
  const control=new AbortController();
  const stop=()=>{
    if (control.signal.aborted) return;
    $("stopHost").disabled=true;
    $("stopHost").textContent="Clearing files…";
    control.abort();
    send({phase:"stopping"});
  };
  const leaving=()=>{
    send({phase:"gone"});
    stop();
  };
  try {
    if (!isSupported() || !Number.isSafeInteger(bytes) || bytes<=0 ||
        !Array.isArray(items) || !items.length || (!pool && !items.some(e=>e.selected))) {
      throw new Error("Unable to start. Check your selection and browser support.");
    }
    const selected=items.filter(e=>e.selected);
    document.documentElement.classList.toggle("light",light===true);
    $("windowModel").textContent=pool?"Volunteer storage":selected.length===1?selected[0].title || selected[0].name:selected.length+" models";
    $("windowBytes").textContent=amount(bytes);
    $("sessionResult").hidden=true;
    $("sessionPanel").hidden=false;
    $("stopHost").onclick=stop;
    port.onmessage=({data})=>{ if (data==="stop") stop(); };
    window.addEventListener("pagehide",leaving,{once:true});
    describe({},bytes);
    let actual=bytes,exhausted=false;
    const update=event=>{
      if (event.phase==="quota") exhausted=true;
      if (event.phase==="matched") {
        $("hostWarning").hidden=!event.risk;
        $("hostWarning").textContent=event.risk || "";
        actual=event.bytes;
        $("windowModel").textContent=event.label;
        $("windowBytes").textContent=amount(actual);
      }
      if (event.phase==="owned") $("sessionInfo").textContent=
        "You can close the catalog tab and minimize this window. Keep your device awake. Browsers may pause sharing in the background.";
      const title=describe(event,actual);
      document.title=title+" · repo.ing";
      send({...event,title});
    };
    if (pool) {
      const {volunteer}=await import("./pool-volunteer.js?v=10");
      await volunteer(items,bytes,control.signal,update,pilot,limits);
    } else await ownSession(items,bytes,control.signal,update,limits);
    result((exhausted?"Upload limit reached.":"Stopped.")+" Temporary hosting files cleared.");
    send({phase:"closed"});
  } catch (error) {
    const message=error.message || "Hosting stopped. Check browser storage and try again.";
    result(message,true);
    send({phase:"failed",message});
  } finally {
    window.removeEventListener("pagehide",leaving);
    port.close();
  }
}

function idle() {
  window.removeEventListener("message",connect);
  $("sessionResult").textContent="No active session. Start a new one from Help host.";
  $("backToHost").hidden=false;
}
function connect(event) {
  if (event.origin!==location.origin || event.source!==window.opener || !catalog(event.source) ||
      event.data?.type!=="repo.ing.host.start" || event.ports.length!==1) return;
  window.removeEventListener("message",connect);
  clearTimeout(expiry);
  window.opener=null;
  host(event.data,event.ports[0]);
}
let expiry;
$("closeWindow").onclick=()=>window.close();
if (catalog(window.opener)) {
  window.addEventListener("message",connect);
  expiry=setTimeout(idle,20000);
  window.opener.postMessage({type:"repo.ing.host.ready"},location.origin);
} else idle();
