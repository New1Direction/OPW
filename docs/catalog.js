import { downloadButton } from "./verified-download.js";
import { $, icon, icons, el, link, button, logo, fileSize, fileURL, show, copyLine } from "./ui.js";
import { prepareIPFS, ipfsButton, mirrorFor } from "./ipfs.js?v=10";

icons(document);
const storage = {
  read(key, fallback) {
    try { return JSON.parse(localStorage.getItem("opw."+key)) ?? fallback; }
    catch { return fallback; }
  },
  write(key,val) {
    try { localStorage.setItem("opw."+key,JSON.stringify(val)); return true; }
    catch { return false; }
  }
};
const savedIds=storage.read("saved",[]);
const saved=new Set(Array.isArray(savedIds)?savedIds:[]);
const selections=new Map();
let models=[], kind="", onlySaved=false, view=storage.read("view","grid");
let noticeTimer;
function notify(msg) {
  $("toast").textContent=msg;
  $("toast").hidden=false;
  clearTimeout(noticeTimer);
  noticeTimer=setTimeout(()=>$("toast").hidden=true,2200);
}
function theme(light) {
  document.documentElement.classList.toggle("light",light);
  $("theme").replaceChildren(icon(light?"moon":"sun"));
  $("theme").setAttribute("aria-label",light?"Switch to dark mode":"Switch to light mode");
}
theme(storage.read("light",false)===true);
$("theme").onclick=()=>{
  const light=!document.documentElement.classList.contains("light");
  theme(light);
  storage.write("light",light);
};

function eligible(model) {
  const max=Number($("size").value);
  return model.files.filter(f=>(!max || f.bytes<=max*1e9));
}
function choice(model) {
  const options=eligible(model);
  return options.find(f=>f.name===selections.get(model.id)) || options[0] || model.files[0];
}
function downloads(model,file,options,change) {
  let selector;
  if (options.length===1) {
    selector=el("span","precision single",file.quant);
    selector.title="GGUF quantization";
  } else {
    const select=el("select");
    select.setAttribute("aria-label","Quantization for "+model.name);
    for (const f of options) select.append(new Option(f.quant+" · "+fileSize(f.bytes),f.name));
    select.value=file.name;
    select.onchange=()=>change(options.find(f=>f.name===select.value));
    selector=el("label","select precision",select,el("span","",file.quant),icon("down"));
  }
  const download=downloadButton(fileURL(model,file),file);
  download.append(icon("download"),"Download",el("span","filesize",fileSize(file.bytes)));
  download.title="Download and verify "+file.name+" from "+model.repo+" on Hugging Face";
  download.setAttribute("aria-label","Download "+model.name+" "+file.quant+" · "+fileSize(file.bytes));
  return el("div","actions",selector,download);
}

function updateSaved() {
  $("savedCount").textContent=saved.size;
  $("savedCount").hidden=!saved.size;
}
function card(model) {
  const file=choice(model);
  const article=el("article","card");
  article.dataset.model=model.id;
  const title=el("button","modelName",model.name);
  title.setAttribute("aria-label","View "+model.name+" file details");
  title.onclick=()=>openDetails(model);
  const uploader=model.repo.split("/")[0];
  const by=model.publisher+(uploader.toLowerCase()===model.source.split("/")[0].toLowerCase()?"":" · GGUF by "+uploader);
  const head=el("div","identity",logo(model),
    el("div","titles",el("h2","",title),el("p","author",by)));
  const label=()=> (saved.has(model.id)?"Unsave ":"Save ")+model.name;
  const save=button(label(),"bookmark",()=>{
    if (saved.has(model.id)) saved.delete(model.id); else saved.add(model.id);
    const persisted=storage.write("saved",[...saved]);
    updateSaved();
    save.setAttribute("aria-pressed",saved.has(model.id));
    save.setAttribute("aria-label",label());
    save.title=label();
    if (onlySaved) render();
    const action=saved.has(model.id)?"Saved on this device":"Removed from saved models";
    notify(persisted?action:"Browser storage unavailable. This change lasts until you reload.");
  });
  save.classList.add("save");
  save.setAttribute("aria-pressed",saved.has(model.id));
  const tags=el("div","tags",el("span","",model.params),el("span","",model.kind),el("span","",model.license));
  if (mirrorFor(file)) tags.append(ipfsButton(file,model));
  const controls=downloads(model,file,eligible(model),f=>{
    selections.set(model.id,f.name);
    render();
    document.querySelector('[data-model="'+model.id+'"] select')?.focus({preventScroll:true});
  });
  article.append(head,save,el("p","summary",model.summary),tags,controls);
  return article;
}
function render() {
  const q=$("query").value.trim().toLowerCase().split(/\s+/).filter(Boolean);
  const order=$("sort").value;
  const pool=models.filter(m=>!onlySaved || saved.has(m.id));
  const filtered=pool.filter(m=>{
    const terms=[m.name,m.publisher,m.repo,m.kind,m.params,m.license,m.summary].join(" ").toLowerCase();
    return (!kind || m.kind===kind) && q.every(word=>terms.includes(word)) && eligible(m).length;
  });
  if (order==="name") filtered.sort((a,b)=>a.name.localeCompare(b.name));
  if (order==="asc" || order==="desc") filtered.sort((a,b)=>(choice(a).bytes-choice(b).bytes)*(order==="asc"?1:-1));
  const total=filtered.length+" model"+(filtered.length===1?"":"s");
  $("count").textContent=pool.length;
  $("status").textContent=total+" shown";
  $("resultText").textContent=(onlySaved?"Saved · ":"")+total;
  $("active").hidden=!filtered.length || !(q.length || $("size").value!=="0" || kind);
  $("clear").hidden=!$("query").value;
  document.querySelector("kbd").hidden=!$("clear").hidden;
  $("all").setAttribute("aria-pressed",!onlySaved && !$("library").hidden);
  $("saved").setAttribute("aria-pressed",onlySaved && !$("library").hidden);
  for (const b of $("kinds").querySelectorAll("[data-kind]")) b.setAttribute("aria-pressed",b.dataset.kind===kind);
  for (const id of ["grid","list"]) $(id).setAttribute("aria-pressed",view===id);
  for (const id of ["sort","size"]) $(id).nextElementSibling.textContent=$(id).selectedOptions[0].text;
  $("cards").className=view==="list"?"list":"grid";
  $("cards").replaceChildren(...filtered.map(card));
  $("cards").setAttribute("aria-busy","false");
  const empty=$("empty");
  empty.hidden=filtered.length>0;
  if (!filtered.length) {
    const noSaved=onlySaved && !pool.length;
    empty.querySelector("h2").textContent=noSaved?"No saved models yet":"No matching models";
    empty.querySelector("p").textContent=noSaved?"Use a bookmark to save a model on this device.":"Try another name, category or file size.";
    empty.querySelector("button").textContent=noSaved?"Browse models":"Clear filters";
  }
  updateSaved();
}
function route() {
  const section=location.hash.split("/")[0];
  const dashboard=section==="#preservation",invited=location.hash==="#pool/yolos-tiny";
  const pool=section==="#pool",seeding=section==="#seed",hosting=section==="#host" || seeding || pool || dashboard,archive=location.hash==="#ipfs";
  $("relayPrivacy").hidden=!pool && !dashboard;
  $("poolPanel").hidden=!pool;
  $("preservationPanel").hidden=!dashboard;
  $("seedPanel").hidden=!seeding;
  $("ipfsPanel").hidden=seeding || pool || dashboard;
  for (const tab of ["torrentTab","ipfsTab","poolTab","preservationTab"]) $(tab).removeAttribute("aria-current");
  $(dashboard?"preservationTab":pool?"poolTab":seeding?"torrentTab":"ipfsTab").setAttribute("aria-current","page");
  $("hostTitle").replaceChildren(dashboard?"Preservation ":pool?"Community ":"Keep models ",el("span","",dashboard?"dashboard.":pool?"pool.":"online."));
  $("hostSubtitle").textContent=dashboard?"See which models the community has retrieved in full.":
    invited?"Share YOLOS Tiny from your browser. Choose Host YOLOS Tiny below to start. No GPU or account needed.":
    pool?"Request a model or lend storage to keep a copy online. No account or GPU needed.":
    "Share models over IPFS from your browser or seed them with a torrent app. No account or GPU needed.";
  $("modal").close();
  $("hosting").hidden=!hosting;
  $("library").hidden=hosting || archive;
  $("archive").hidden=!archive;
  const skip=document.querySelector(".skip");
  skip.textContent=dashboard?"Skip to preservation":hosting?"Skip to bundles":"Skip to models";
  skip.onclick=event=>{
    event.preventDefault();
    const target=hosting?$("hosting"):archive?$("archive"):$("models");
    target.tabIndex=-1;
    target.focus();
    target.scrollIntoView();
  };
  if (hosting) $("helpHost").setAttribute("aria-current","page");
  else $("helpHost").removeAttribute("aria-current");
  if (archive) $("archiveNav").setAttribute("aria-current","page");
  else $("archiveNav").removeAttribute("aria-current");
  document.title=(invited?"Host YOLOS Tiny":dashboard?"Preservation dashboard":pool?"Community pool":seeding?"Torrent seeding":hosting?"Help host":archive?"IPFS archive":"Open weights")+" · repo.ing";
  if (models.length) render();
  if (location.hash!=="#models") window.scrollTo(0,0);
}
window.addEventListener("hashchange",route);
function reset(only=onlySaved) {
  kind="";
  onlySaved=only;
  $("query").value="";
  $("size").value="0";
  if ($("library").hidden) {
    history.pushState(null,"",location.pathname+location.search);
    window.dispatchEvent(new Event("libraryreset"));
  }
  route();
}
$("query").oninput=render;
$("clear").onclick=()=>{$("query").value=""; render(); $("query").focus();};
$("size").onchange=$("sort").onchange=render;
$("empty").querySelector("button").onclick=()=>reset(onlySaved && saved.size>0);
$("reset").onclick=()=>reset();
$("all").onclick=()=>reset(false);
$("saved").onclick=()=>reset(!onlySaved);
for (const b of $("kinds").querySelectorAll("[data-kind]")) b.onclick=()=>{
  kind=b.dataset.kind;
  render();
};
$("ipfsFilter").onclick=()=>location.hash="ipfs";
for (const id of ["grid","list"]) $(id).onclick=()=>{view=id;storage.write("view",id);render();};
document.addEventListener("keydown",e=>{
  if (e.key==="/" && !e.ctrlKey && !e.metaKey && !e.altKey && !$("modal").open && e.target.tagName!=="INPUT") {
    e.preventDefault();
    if (!$("preservationPanel").hidden) return $("preservationSearch")?.focus();
    if (!$("hosting").hidden && !$("seedPanel").hidden) return;
    if (!$("hosting").hidden && !$("poolPanel").hidden) return $("poolModel").focus();
    $(!$("library").hidden?"query":!$("archive").hidden?"archiveQuery":"hostQuery").focus();
  }
});

function openDetails(m) {
  const f=choice(m);
  const title=el("h2","",m.name); title.id="modalTitle";
  const header=el("div","identity",logo(m),el("div","titles",title,el("p","author",m.publisher+" · "+m.params+" · "+m.kind)));
  const info=el("dl");
  const uploader=m.repo.split("/")[0];
  const community=uploader.toLowerCase()!==m.source.split("/")[0].toLowerCase();
  const desc=(key,value)=>info.append(el("dt","",key),el("dd","",value));
  desc("Original model",link("https://huggingface.co/"+m.source,m.source));
  desc("GGUF source",link("https://huggingface.co/"+m.repo+"/tree/"+m.revision,uploader+(community?" · Community build":" · Publisher build")));
  desc("License",link(m.licenseUrl,m.license));
  if (mirrorFor(f)) desc("Also available",ipfsButton(f,m));
  const controls=downloads(m,f,eligible(m),next=>{
    selections.set(m.id,next.name);
    render(); openDetails(m); $("modal").querySelector("select")?.focus({preventScroll:true});
  });
  show(header,el("p","",m.summary),info,controls,
    el("h3","","File on Hugging Face"),copyLine("filename",f.name),
    el("h3","","Direct download link"),copyLine("link",fileURL(m,f)),
    el("h3","","SHA-256"),copyLine("SHA-256",f.sha256),
    el("h3","","Download with curl"),el("p","note","External tools skip the browser check. Verify the SHA-256 before use."),copyLine("download command",'curl -fL -C - -o "'+f.name+'" "'+fileURL(m,f)+'"'),
    el("p","note","Check that your runtime supports this model, then compare the downloaded file’s SHA-256 checksum with the value above."));
}
$("guide").onclick=()=>{
  const content=$("guideBody").content.cloneNode(true);
  icons(content);show(content);
};
$("modal").querySelector(".close").onclick=()=>$("modal").close();
$("modal").onclick=e=>{if(e.target===$("modal")) $("modal").close();};

async function load() {
  try {
    const r=await fetch("./models.json",{credentials:"omit",redirect:"error",
      integrity:"sha256-2cmx+AQwHVZ8PXIBqGbXqUPdyhUalG/yHxhoZulp2RA="});
    if (!r.ok) throw new Error("Catalog unavailable");
    const items=await r.json();
    if (!Array.isArray(items) || !items.length) throw new Error("Empty catalog");
    for (const m of items) {
      if (!/^[\w-]+\/[\w-][\w.-]*$/.test(m.repo) || !/^[0-9a-f]{40}$/.test(m.revision) ||
          !m.files?.length || !m.files.every(f=>/^[\w-][\w.-]*\.gguf$/.test(f.name) &&
            /^[0-9a-f]{64}$/.test(f.sha256) && Number.isSafeInteger(f.bytes) && f.bytes>0))
        throw new Error("Invalid file listing.");
    }
    models=items;
    for (const id of saved) if (!models.some(m=>m.id===id)) saved.delete(id);
  } catch {
    const retry=el("button","","Try again");
    retry.onclick=load;
    $("cards").setAttribute("aria-busy","false");
    $("cards").replaceChildren(el("p","loadError","Couldn’t load the model library. ",retry));
    return;
  }
  render();
}
route();
load();
prepareIPFS().then(()=>{
  if (models.length) render();
}).catch(()=>{
  $("preservationPanel").textContent="Registry unavailable. Refresh to try again.";
  $("poolState").textContent="Registry unavailable. Refresh to try again.";
  $("seedState").textContent="Registry unavailable. Refresh to try again.";
  for (const id of ["hostError","archiveError"]) {
    $(id).textContent="IPFS metadata unavailable. Refresh to retry, or browse Models for direct downloads.";
  }
});
