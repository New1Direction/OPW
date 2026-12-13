import { el, icon, link } from "./ui.js";
import { amount } from "./archive.js";
import { verifyDownload, verifyFile } from "./download.min.js?v=10";

const small=32*1024*1024;
const stageName="repo.ing-download-stage-v1";
const storageError=()=>Object.assign(new Error("No temporary space is available. Check a local file instead."),{code:"storage"});

async function clearPartial(directory) {
  try { await directory.removeEntry("partial"); }
  catch (error) { if (error.name!=="NotFoundError") throw error; }
}

// Recover scratch space after a crash without touching another tab's file.
// Storage may be disabled. Normal picker and small-file downloads still work.
if (self===top && navigator.storage?.getDirectory && navigator.locks) {
  navigator.locks.request(stageName,{ifAvailable:true},async lock=>{
    if (!lock) return;
    const root=await navigator.storage.getDirectory();
    await clearPartial(await root.getDirectoryHandle(stageName));
  }).catch(()=>{});
}

// Prefer a transactional file writer. Without a native picker keep only small
// files in memory. Larger transfers use a private temporary file, never a
// multi-gigabyte array. The lock lasts until the verified save link closes.
async function stage(bytes,signal) {
  if (bytes<=small) {
    let parts=[],blob;
    return {
      writer:{write:chunk=>parts.push(chunk.slice()),close(){blob=new Blob(parts,{type:"application/octet-stream"});parts=[];},abort(){parts=[];}},
      result:()=>blob,clear(){parts=[];blob=null;}
    };
  }
  if (!navigator.storage?.getDirectory || !navigator.locks || !navigator.storage.estimate) throw storageError();
  let release;
  const held=new Promise(resolve=>{release=resolve;});
  return new Promise((resolve,reject)=>{
    navigator.locks.request(stageName,{ifAvailable:true},async lock=>{
      if (!lock) throw storageError();
      const root=await navigator.storage.getDirectory();
      const dir=await root.getDirectoryHandle(stageName,{create:true});
      try {
        // A crash can leave our previous scratch file. Never touch user files.
        await clearPartial(dir);
        const {quota,usage}=await navigator.storage.estimate();
        if (!(quota-usage>bytes+small)) throw storageError();
        signal.throwIfAborted();
        const handle=await dir.getFileHandle("partial",{create:true});
        const writer=await handle.createWritable();
        resolve({writer,result:()=>handle.getFile(),clear:release});
        await held;
      } finally { await clearPartial(dir); }
    }).catch(reject);
  });
}

export function downloadButton(url,file,warning="") {
  const control=el("button","download");
  control.type="button";
  control.dataset.source=url;
  control.setAttribute("aria-haspopup","dialog");
  control.onclick=event=>{
    if (event.isTrusted && self===top && !document.getElementById("verifyDialog"))
      openVerification(url,file,warning);
  };
  return control;
}

function openVerification(url,file,warning) {
  const filename=file.name || file.path;
  const picker=typeof window.showSaveFilePicker==="function";
  const part=(tag,id,cls,...nodes)=>Object.assign(el(tag,cls,...nodes),{id});
  const heading=part("h2","verifyTitle","","Download & verify");
  const dialog=part("dialog","verifyDialog","");
  dialog.setAttribute("aria-labelledby","verifyTitle");
  const dismiss=el("button","close",icon("close"));
  dismiss.setAttribute("aria-label","Close verification");
  const privacy=el("p","note","Downloading shares your IP and request with "+new URL(url).hostname+
    ". We check file size and SHA-256 on this device before saving. A match cannot guarantee safe code.");
  const status=part("p","verifyStatus","note",picker?"Choose a save location to begin.":
    "This browser needs temporary space. Save the verified file before closing this window.");
  status.setAttribute("role","status");
  const progress=el("progress");
  progress.setAttribute("aria-label","Bytes checked");
  progress.max=file.bytes;
  const start=part("button","verifyStart","download",icon("download"),"Download & verify");
  const cancel=part("button","verifyCancel","verifySecondary","Cancel");
  const external=link(url,"Open source without verification");
  external.id="externalSource";
  const save=part("a","verifiedSave","download",icon("download"),"Save verified file");
  save.download=filename;
  const input=part("input","verifyLocal","");
  input.type="file";
  input.hidden=true;
  const local=el("button","verifySecondary","Check a local file");
  const line=el("div","verifyActions",start,cancel,save,local,input);
  const fileLabel=el("p","verifyName",filename,el("span","",amount(file.bytes)));
  dialog.append(el("div","panel",dismiss,heading,fileLabel,
    ...(warning?[el("p","scriptRisk",warning+". Review code before running it.")]:[]),
    privacy,el("h3","","Expected SHA-256"),el("code","expectedHash",file.sha256),progress,status,line,external,
    el("p","note","Already have the file? Check a local copy here. It stays on your device.")));
  document.body.append(dialog);
  let active,objectURL,temporary,committing=false;

  function discard() {
    if (objectURL) URL.revokeObjectURL(objectURL);
    objectURL=null;
    temporary?.clear();
    temporary=null;
    save.removeAttribute("href");
    save.hidden=true;
  }
  function cleanup() {
    // A running transfer releases its lock in finally, after writer.abort().
    if (active) active.abort();
    else discard();
    dialog.remove();
    window.removeEventListener("pagehide",cleanup);
    window.removeEventListener("hashchange",close);
  }
  function close() {
    if (committing) return;
    active?.abort();
    dialog.close();
  }
  dismiss.onclick=close;
  dialog.oncancel=event=>{event.preventDefault();close();};
  dialog.onclose=cleanup;
  window.addEventListener("pagehide",cleanup,{once:true});
  window.addEventListener("hashchange",close);
  progress.hidden=external.hidden=cancel.hidden=save.hidden=true;
  cancel.onclick=()=>active?.abort();
  local.onclick=()=>input.click();
  input.onchange=()=>{
    const [blob]=input.files;
    input.value="";
    if (blob) run(blob);
  };
  start.onclick=event=>{if (event.isTrusted) run();};
  dialog.showModal();

  async function run(blob) {
    if (active || !dialog.open) return;
    discard();
    active=new AbortController();
    const {signal}=active;
    start.hidden=local.hidden=external.hidden=true;
    progress.hidden=cancel.hidden=false;
    progress.value=0;
    status.className="note";
    status.textContent=blob?"Checking this file locally…":"Preparing download…";
    let last=-Infinity,ok=false,destination;
    const onProgress=n=>{
      if (performance.now()-last<150 && n!==file.bytes) return;
      last=performance.now();
      progress.value=n;
      status.textContent=(blob?"Checking ":"Downloading and checking ")+amount(n)+" of "+amount(file.bytes);
    };
    try {
      if (blob) {
        await verifyFile({blob,file,signal,onProgress});
      } else {
        if (picker) {
          const handle=await window.showSaveFilePicker({suggestedName:filename});
          signal.throwIfAborted();
          destination=await handle.createWritable();
        } else {
          temporary=await stage(file.bytes,signal);
          destination=temporary.writer;
        }
        const writer={
          write:chunk=>destination.write(chunk),
          abort:()=>destination.abort(),
          close:()=>{
            committing=dismiss.disabled=cancel.disabled=true;
            status.textContent="Checksum matched. Finishing the write…";
            return destination.close();
          }
        };
        await verifyDownload({url,file,writer,signal,onProgress});
        if (!picker && !signal.aborted) {
          const result=await temporary.result();
          signal.throwIfAborted();
          objectURL=URL.createObjectURL(result);
          save.href=objectURL;
          save.hidden=false;
        }
      }
      ok=true;
      status.className="verified";
      status.textContent=blob?"Verified · The selected file matches the catalog.":picker?
        "Verified · File saved.":"Verified · Save the file before closing. Keep this window open until saving finishes.";
    } catch (error) {
      discard();
      const canceled=signal.aborted || error.name==="AbortError";
      status.className=canceled?"note":"verifyError";
      status.textContent=canceled?"Verification canceled.":(["network","storage","integrity","invalid"].includes(error.code)?
        error.message:"Could not prepare storage. Check permissions and free space.");
      external.hidden=blob || canceled || ["integrity","invalid"].includes(error.code);
    } finally {
      if (signal.aborted || !dialog.open) discard();
      active=null;
      committing=dismiss.disabled=cancel.disabled=false;
      progress.hidden=cancel.hidden=true;
      start.hidden=local.hidden=ok;
    }
  }
}
