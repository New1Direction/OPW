import { downloadButton } from "./verified-download.js";
import { setupPool } from "./pool.js?v=10";
import { setupSeeding } from "./seeding.js";
import { $, icon, el, link, show, copyLine, fileURL } from "./ui.js";
import { amount, mark, format, indexEntry, buildArchive } from "./archive.js";
import { buildPlanner } from "./hosting.js?v=10";
import { flagFolders, scriptFile, scriptRisk } from "./script-risk.js";

const registry="https://github.com/6529-Collections/6529-ai/blob/9f785a1f8e05595afb31355590e784da61d1c5ec/pins/registry/manifests/";
const pinned="https://6529.io/ai/models/pinned";
const setup="https://docs.ipfs.tech/install/command-line/";
const mirrors=new Map();
const folderID=/^bafybei[a-z2-7]{52}$/;
const manifestID=/^bafkrei[a-z2-7]{52}$/;
let planner,renderArchive;

export function mirrorFor(file) {
  const hit=mirrors.get(file.sha256);
  return hit && hit.file.bytes===file.bytes && hit.file.path===file.name ? hit : null;
}
export function ipfsButton(file,model) {
  const {item,file:match}=mirrorFor(file);
  const button=el("button","ipfs",icon("cube"),"IPFS");
  button.title="Download "+item.title+" via IPFS";
  button.setAttribute("aria-label",button.title);
  button.setAttribute("aria-haspopup","dialog");
  button.onclick=()=>openFiles(item,match,fileURL(model,file));
  return button;
}

export async function prepareIPFS() {
  const response=await fetch("./ipfs.json?v=3",{
    credentials:"omit",redirect:"error",
    integrity:"sha256-bq7UlJN7fLuwX/jTml/moBWbkVdyDUcjASKaX0VjEVU="
  });
  if (!response.ok) throw new Error("IPFS metadata unavailable");
  const rows=await response.json();
  if (rows.length!==297) throw new Error("Incomplete IPFS snapshot");
  for (const e of rows) {
    if (!/^[a-z0-9][a-z0-9_.-]*$/.test(e.name) ||
        !(e.conditional ? !e.folder && !e.manifest && /^[a-f0-9]{64}$/.test(e.pairHash)
          : folderID.test(e.folder) && manifestID.test(e.manifest)) ||
        !e.files.every(f=>/^[a-zA-Z0-9_][a-zA-Z0-9_ .-]*$/.test(f.path) &&
          (e.conditional ? !f.cid : folderID.test(f.cid)||manifestID.test(f.cid)))) {
      throw new Error("Invalid IPFS metadata");
    }
    e.url=e.conditional?pinned:registry+e.name+".json";
    indexEntry(e);
  }
  flagFolders(rows);
  planner=buildPlanner(rows,openFiles,authorize);
  renderArchive=buildArchive(rows,openFiles,host);
  for (const item of rows) {
    if (item.conditional || item.format!=="GGUF") continue;
    for (const file of item.files) {
      if (file.role==="weights") mirrors.set(file.sha256,{item,file});
    }
  }
  $("hostError").hidden=$("archiveError").hidden=true;
  $("planner").hidden=$("archiveData").hidden=false;
  setupSeeding(rows,planner);
  setupPool(rows);
}

function precautions(item) {
  const risk=scriptRisk(item);
  return risk?[el("p","scriptRisk",risk+". Review any code before use. A matching checksum only confirms the file matches the catalog.")]:[];
}

function heading(item,title) {
  const h=el("h2","",title);
  h.id="modalTitle";
  return el("div","identity",mark(item),el("div","titles",h,el("p","author",item.title+" · "+format(item))));
}

function host(item) {
  if (!item.folder) return authorize(item,()=>host(item));
  planner.choose(item);
  $("modal").close();
  if (location.hash!=="#host") location.hash="host";
  else window.scrollTo(0,0);
}

// Conditional identifiers never enter localStorage or the URL. The hash binds
// the two IDs to a single registry row. It cannot attest to a user's rights.
function authorize(item,done) {
  if (item.folder) return done();
  const field=(label,id)=>{
    const input=el("input");
    input.id=id;
    input.autocomplete="off";
    input.autocapitalize="off";
    input.spellcheck=false;
    input.maxLength=90;
    return el("label","pairField",label,input);
  };
  const folder=field("Folder CID","folderInput"),manifest=field("Manifest CID","manifestInput");
  const confirm=el("input");
  confirm.type="checkbox";
  const status=el("p","note");
  status.setAttribute("role","status");
  const check=el("button","download","Check IDs and continue");
  check.id="checkPair";
  check.onclick=async()=>{
    const a=folder.querySelector("input").value.trim(),b=manifest.querySelector("input").value.trim();
    if (!folderID.test(a) || !manifestID.test(b)) {
      status.textContent="Paste the folder and manifest IDs from the same 6529 entry.";
      return;
    }
    const data=new TextEncoder().encode(a+"\n"+b);
    const digest=await crypto.subtle.digest("SHA-256",data);
    const hash=Array.from(new Uint8Array(digest),x=>x.toString(16).padStart(2,"0")).join("");
    if (hash!==item.pairHash) {
      status.textContent="Those IDs do not match this build. Check the name and version on 6529.";
      return;
    }
    if (!confirm.checked) {
      status.textContent="Confirm you have reviewed the license and are eligible to continue.";
      return;
    }
    if (!check.isConnected || !$("modal").open) return;
    item.folder=a;item.manifest=b;
    planner.unlock(item);
    renderArchive();
    done();
  };
  show(heading(item,"License review"),
    ...precautions(item),
    el("p","note",el("strong","",item.license)," · ",item.summary),
    el("p","note","Search for this exact name on ",link(pinned,"6529’s pinning page"),
      ". Open the row and review the terms. If 6529 offers access and you qualify, accept there and copy both IDs."),
    copyLine("registry name",item.name),
    folder,manifest,
    el("label","confirm",confirm,"I’ve accepted the terms and can use this build for my intended purpose."),
    status,check,
    el("p","note","The pair is checked locally for this page session. Some licenses restrict territories. If 6529 withholds access, choose a different build."));
}

function openFiles(item,initial,hf) {
  if (!item.folder) return authorize(item,()=>openFiles(item));
  const files=[...item.files].sort((a,b)=>Number(b.role==="weights")-Number(a.role==="weights"));
  const weights=files.filter(f=>f.role==="weights").length;
  const pick=el("select");
  pick.id="filePick";
  pick.setAttribute("aria-label","Choose a file");
  for (const f of files) pick.append(new Option(f.path+" · "+amount(f.bytes),f.path));
  if (initial) pick.value=initial.path;
  const view=el("div","chosenFile");
  function select() {
    const f=files[pick.selectedIndex],name=encodeURIComponent(f.path);
    const path=f.cid || item.folder+"/"+name;
    const warningText=scriptRisk(item);
    const gateway=downloadButton("https://ipfs.filebase.io/ipfs/"+path+"?download=true&filename="+name,f,warningText);
    gateway.className="gateway download";
    gateway.replaceChildren(icon("download"),"Download via IPFS",el("span","filesize",amount(f.bytes)));
    const alt=el("p","note","The gateway sees your IP address and requested file. SHA-256 is checked before saving.");
    function alternative(url,text) {
      const button=downloadButton(url,f,warningText);
      button.className="alternativeSource";
      button.textContent=text;
      return button;
    }
    if (f.bytes<50e9) alt.append(" ",alternative("https://ipfs.6529.io/ipfs/"+item.folder+"/"+name+"?download=true","Try 6529 instead"));
    if (hf && f===initial) alt.append(" · ",alternative(hf,"Hugging Face"));
    const filePath=f.cid || item.folder+"/"+f.path;
    const kind=scriptFile(f.path);
    const warning=kind?el("p","scriptRisk",kind==="script"?
      "This file is a script. Review its contents before running it.":
      "This file is a code patch. Review its changes before applying it."):null;
    view.replaceChildren(el("p","fileLabel",f.role+" · "+f.path),...(warning?[warning]:[]),gateway,alt,
      el("h3","","SHA-256 · expected checksum"),copyLine("SHA-256",f.sha256),
      el("h3","",f.cid?"IPFS file CID":"IPFS file path"),copyLine("IPFS path",filePath),
      el("h3","","Get this file with ",link(setup,"Kubo")),
      copyLine("IPFS command",'ipfs get -o "'+f.path+'" "/ipfs/'+filePath+'"'));
  }
  pick.onchange=select;
  select();
  const all=el("details","folderDetails",
    el("summary","","Get the whole folder · "+amount(item.folderBytes)),
    el("p","note","Use Kubo to retrieve all files."+(item.folderBytes>item.size?" This shared folder also contains other versions.":"")),
    copyLine("folder command",'ipfs get -o "'+item.name+'" /ipfs/'+item.folder));
  const help=el("a","","Help host this build");
  help.href="#host";
  help.onclick=event=>{event.preventDefault();host(item);};
  const info=el("p","note",link(item.url,item.conditional?"6529 license review":"6529 manifest")," · ",
    item.licenseUrl?link(item.licenseUrl,item.license):item.license);
  if (!item.conditional) {
    const request=el("a","","Request preservation");
    request.href="#pool/"+item.name;
    info.append(" · ",request);
  }
  if (item.repo) info.append(" · ",link("https://huggingface.co/"+item.repo,"Source"));
  const detail=el("p","note",files.length+(files.length===1?" file":" files")+" · "+amount(item.size)+" · "+
    item.engines.join(", ")+(weights>1?". Get all "+weights+" weight files for this build.":""));
  show(heading(item,"Download via IPFS"),detail,...precautions(item),el("div","filePicker",pick,help),view,all,info);
  $("modal").querySelector(".close").focus({preventScroll:true});
}
