import { scriptRisk } from "./script-risk.js";
import { $, el, show, link } from "./ui.js";
import { amount, format } from "./archive.js";
import { sizeOf } from "./pool-plan.js";
import { checkLease } from "./host-runtime.js?v=10";

export function inspectPeer(catalog,item,host,wire) {
  const total=sizeOf(item);
  const items=catalog.filter(e=>e.folder===item.folder).map(e=>({...e,selected:e.name===item.name}));
  const modal=$("modal"),heading=el("h2","","Check this host");
  heading.id="modalTitle";
  const info=el("dl");
  const field=(key,text)=>info.append(el("dt","",key),el("dd","",text));
  field("Build",item.title+" · "+format(item));
  field("Host",host.pubkey.slice(0,16)+"…");
  field("Full transfer",amount(total)+" · "+total.toLocaleString()+" bytes before overhead");
  const licenses=el("details","checkLicenses",el("summary","","Included builds and licenses"),
    ...items.map(e=>el("p","note",link(e.url,e.name)," · ",e.licenseUrl?link(e.licenseUrl,e.license):e.license)));
  const risk=scriptRisk(item);
  if (risk) field("Code warning",el("span","scriptRisk",risk));
  const disclosure=el("p","","This downloads the full folder and manifest directly from the volunteer. Your browser checks every block and file, then discards the bytes. No gateway or local cache is used.");
  const privacy=el("p","note","The peer and network services can see your IP address. A successful check publishes the build, session keys, time and totals. Relays may keep these records. Close this dialog to stop a transfer.");
  const status=el("p","note"),progress=el("progress"),button=el("button","download","Download & check "+amount(total));
  status.id="checkResult";
  status.setAttribute("role","status");
  progress.id="checkProgress";
  progress.setAttribute("aria-label","Bytes checked");
  progress.max=total;
  progress.hidden=true;
  button.id="startCheck";
  const controller=new AbortController(),{signal}=controller;
  const cancel=()=>controller.abort();
  modal.addEventListener("close",cancel,{once:true});
  window.addEventListener("pagehide",cancel,{once:true,signal});
  const supported=window.isSecureContext && navigator.locks && window.RTCPeerConnection && window.AbortSignal?.any;
  if (!supported) {
    button.disabled=true;
    status.textContent="Open this page in a current browser with WebRTC to run a check.";
  }
  let started=false,posting=false;
  button.onclick=async event=>{
    if (!event.isTrusted || self!==top || !modal.open || signal.aborted || started ||
        location.hash.split("/")[0]!=="#preservation") return;
    started=true;
    button.textContent="Stop check";
    button.onclick=cancel;
    progress.hidden=false;
    status.textContent="Connecting directly to the volunteer…";
    try {
      const result=await checkLease(async()=>{
        const {checkHost}=await import("./direct.min.js?v=10");
        signal.throwIfAborted();
        return checkHost({wire,host:host.pubkey,items,signal,onProgress({bytes,label}){
          progress.value=bytes;
          status.textContent=amount(bytes)+" of "+amount(total)+" · "+label;
        },posting(){
          posting=true;
          button.disabled=true;
          button.textContent="Publishing…";
          status.textContent="All files passed. Waiting for a signed receipt…";
        }});
      });
      status.textContent="Retrieval verified. "+result.bytes.toLocaleString()+" bytes in "+
        result.blocks.toLocaleString()+" blocks. Receipt confirmed by "+result.acks+" relay"+(result.acks===1?"":"s")+".";
    } catch (error) {
      status.classList.add("problem");
      status.textContent=posting?"Files passed locally. A public receipt could not be confirmed.":
        signal.aborted?"Check stopped. No receipt published.":
        "No receipt published. "+(error.message || "Could not check the host.")+" Close and retry or select a different host.";
    } finally {
      progress.hidden=true;
      button.disabled=false;
      button.textContent="Done";
      button.onclick=()=>modal.close();
    }
  };
  show(heading,info,licenses,disclosure,privacy,progress,status,button);
}
