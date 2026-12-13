"use strict";

const $ = id => document.getElementById(id);
const paths = {
  search: "M17 17l4 4M19 11a8 8 0 1 1-16 0 8 8 0 0 1 16 0",
  bookmark: "M6 3h12a1 1 0 0 1 1 1v17l-7-4-7 4V4a1 1 0 0 1 1-1Z",
  book: "M12 6C9 4 6 4 2 4v15c4-1 7 0 10 1 3-1 6-2 10-1V4c-4 0-7 0-10 2v14",
  github: "M12 2.5a9.7 9.7 0 0 0-3.1 18.9c.5.1.7-.2.7-.5v-1.8c-2.7.6-3.3-1.1-3.3-1.1-.5-1.1-1.1-1.4-1.1-1.4-.9-.6.1-.6.1-.6 1 0 1.5 1 1.5 1 .9 1.5 2.3 1.1 2.9.9a2 2 0 0 1 .6-1.3c-2.2-.3-4.5-1.1-4.5-4.9 0-1.1.4-2 1-2.7-.1-.2-.4-1.2.1-2.6 0 0 .9-.3 2.8 1A10 10 0 0 1 12 7a10 10 0 0 1 2.5.4c1.9-1.3 2.7-1 2.7-1 .6 1.4.2 2.4.1 2.6.7.7 1.1 1.6 1.1 2.7 0 3.8-2.3 4.6-4.5 4.9.4.3.7.9.7 1.8v2.5c0 .3.2.6.7.5A9.7 9.7 0 0 0 12 2.5Z",
  sun: "M16 12a4 4 0 1 1-8 0 4 4 0 0 1 8 0M12 2v2m0 16v2M2 12h2m16 0h2M5 5l1.4 1.4m11.2 11.2L19 19M5 19l1.4-1.4M17.6 6.4 19 5",
  moon: "M21 13a9 9 0 0 1-10-10 9 9 0 1 0 10 10Z",
  external: "M6 18 18 6M6 6h12v12",
  close: "M6 6l12 12M6 18 18 6",
  chat: "M21 11.5a8.75 8.75 0 0 1-9 8.5c-1.6 0-3-.3-4.2-1L3 20.5l1.4-4.6A8 8 0 0 1 3 11.5a9 8.5 0 1 1 18 0Z",
  brain: "M12 6a3.4 3.4 0 1 0-6.8 0A4 4 0 0 0 3 12a4 4 0 0 0 2.1 6 3.5 3.5 0 0 0 6.9 0V6Zm0 0a3.4 3.4 0 1 1 6.8 0 4 4 0 0 1 2.2 6 4 4 0 0 1-2.1 6 3.5 3.5 0 0 1-6.9 0M8 9c0 2-1 3-3 3m11-3c0 2 1 3 3 3m-7 4-3-2m3 2 3-2",
  code: "m7 6-5 6 5 6m10-12 5 6-5 6M14 3l-4 18",
  layers: "m12 3 10 5-10 5L2 8Zm10 9-10 5-10-5m20 4-10 5-10-5",
  down: "m6 9 6 6 6-6",
  drive: "M5 4h14l3 10H2Zm-3 10v5q0 1 1 1h18q1 0 1-1v-5m-16 3h.1m3.9 0h.1",
  sort: "M7 20V4l-4 4m4-4 4 4m6-4v16l4-4m-4 4-4-4",
  grid: "M3 3h7v7H3Zm11 0h7v7h-7ZM3 14h7v7H3Zm11 0h7v7h-7Z",
  list: "M4 5h1m4 0h11M4 12h1m4 0h11M4 19h1m4 0h11",
  download: "M12 3v12m-5-5 5 5 5-5M3 15v4q0 2 2 2h14q2 0 2-2v-4",
  copy: "M10 8h9q2 0 2 2v9q0 2-2 2h-9q-2 0-2-2v-9q0-2 2-2Zm5-4q0-1-1-1H5q-2 0-2 2v9q0 1 1 1",
  arrow:"M4 12h16M14 6l6 6-6 6",
  check:"m4 12 5 5L20 6"
};

function icon(name) {
  const ns = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(ns,"svg");
  svg.setAttribute("viewBox","0 0 24 24");
  svg.setAttribute("aria-hidden","true");
  const path = document.createElementNS(ns,"path");
  path.setAttribute("d",paths[name]);
  if (name==="github") {
    path.setAttribute("fill","currentColor");
    path.setAttribute("stroke","none");
  }
  svg.append(path);
  return svg;
}
function icons(parent) {
  parent.querySelectorAll("i[data-icon]").forEach(item => item.replaceWith(icon(item.dataset.icon)));
}
icons(document);
function el(tag,cls,...content) {
  const node = document.createElement(tag);
  if (cls) node.className = cls;
  node.append(...content);
  return node;
}
function link(href,label) {
  const a=el("a","",label,icon("external"));
  a.href=href;
  a.target="_blank";
  a.rel="noopener noreferrer";
  return a;
}
function button(label, symbol, fn) {
  const b=el("button","symbol",icon(symbol));
  b.title=label;
  b.setAttribute("aria-label",label);
  b.type="button";
  b.addEventListener("click",fn);
  return b;
}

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

const logos={"Google":"google","OpenAI":"openai","Qwen":"qwen","Mistral AI":"mistral",
  "NVIDIA":"nvidia","DeepSeek":"deepseek","Hugging Face":"huggingface",
  "IBM":"ibm","Microsoft":"microsoft","Liquid AI":"liquid","AI2":"ai2"};
function logo(model) {
  const img=el("img");
  const code=logos[model.publisher];
  img.src="assets/icons/"+code+".svg";
  img.alt="";
  img.width=32; img.height=32;
  return el("span","logo "+code,img);
}
function fileSize(n) {
  return n<1e9 ? Math.ceil(n/1e6)+" MB" : (n/1e9).toFixed(2).replace(/\.?0+$/,"")+" GB";
}
function fileURL(model,file) {
  return "https://huggingface.co/"+model.repo+"/resolve/"+model.revision+"/"+encodeURIComponent(file.name)+"?download=true";
}
function eligible(model) {
  const max=Number($("size").value);
  return model.files.filter(f=>!max || f.bytes<=max*1e9);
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
  const download=el("a","download",icon("download"),"Download",el("span","filesize",fileSize(file.bytes)));
  download.href=fileURL(model,file);
  download.referrerPolicy="no-referrer";
  download.title=file.name+" from "+model.repo+" on Hugging Face";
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
  $("all").setAttribute("aria-pressed",!onlySaved);
  $("saved").setAttribute("aria-pressed",onlySaved);
  for (const b of $("kinds").children) b.setAttribute("aria-pressed",b.dataset.kind===kind);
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
function reset(only=onlySaved) {
  onlySaved=only;
  kind="";
  $("query").value="";
  $("size").value="0";
  render();
}
$("query").oninput=render;
$("clear").onclick=()=>{$("query").value=""; render(); $("query").focus();};
$("size").onchange=$("sort").onchange=render;
$("empty").querySelector("button").onclick=()=>reset(onlySaved && saved.size>0);
$("reset").onclick=()=>reset();
$("all").onclick=()=>reset(false);
$("saved").onclick=()=>reset(!onlySaved);
for (const b of $("kinds").children) b.onclick=()=>{kind=b.dataset.kind;render();};
for (const id of ["grid","list"]) $(id).onclick=()=>{view=id;storage.write("view",id);render();};
document.addEventListener("keydown",e=>{
  if (e.key==="/" && !e.ctrlKey && !e.metaKey && !e.altKey && !$("modal").open && e.target!==$("query")) {
    e.preventDefault(); $("query").focus();
  }
});

function show(...nodes) {
  $("panelBody").replaceChildren(...nodes);
  if (!$("modal").open) $("modal").showModal();
}
function copyLine(label,text) {
  const field=el("code","",text);
  const copy=button("Copy "+label,"copy",async()=>{
    try {
      await navigator.clipboard.writeText(text);
      copy.replaceChildren(icon("check"));
      copy.setAttribute("aria-label","Copied");
      setTimeout(()=>{copy.replaceChildren(icon("copy"));copy.setAttribute("aria-label","Copy "+label);},1800);
    } catch {
      const range=document.createRange();
      range.selectNodeContents(field);
      window.getSelection().removeAllRanges();
      window.getSelection().addRange(range);
    }
  });
  return el("div","copyLine",field,copy);
}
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
  const controls=downloads(m,f,eligible(m),next=>{
    selections.set(m.id,next.name);
    render(); openDetails(m); $("modal").querySelector("select")?.focus({preventScroll:true});
  });
  show(header,el("p","",m.summary),info,controls,
    el("h3","","File on Hugging Face"),copyLine("filename",f.name),
    el("h3","","Direct download link"),copyLine("link",fileURL(m,f)),
    el("h3","","SHA-256"),copyLine("SHA-256",f.sha256),
    el("h3","","Download with curl"),copyLine("download command",'curl -fL -C - -o "'+f.name+'" "'+fileURL(m,f)+'"'),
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
    const r=await fetch("./models.json",{credentials:"omit",redirect:"error"});
    if (!r.ok) throw new Error("Catalog unavailable");
    const items=await r.json();
    if (!Array.isArray(items) || !items.length) throw new Error("Empty catalog");
    models=items;
    for (const id of saved) if (!models.some(m=>m.id===id)) saved.delete(id);
    render();
  } catch {
    const retry=el("button","","Try again");
    retry.onclick=load;
    $("cards").setAttribute("aria-busy","false");
    $("cards").replaceChildren(el("p","loadError","Couldn’t load the model library. ",retry));
  }
}
load();
