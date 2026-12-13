import { $, icon, el, logo } from "./ui.js";
import { scriptRisk } from "./script-risk.js";

const colors=["violet","jade","azure","amber"];
const logoNames=new Set(["Google","OpenAI","Qwen","Mistral AI","NVIDIA","DeepSeek","Hugging Face","IBM","Microsoft","Liquid AI","AI2"]);
const featured=["gemma-4-12b","gpt-oss-20b","smollm2-360m","whisper-tiny-f16","flux2-klein-4b","granite-4.2-8b","all-minilm-l6-v2-safetensors"];
const outputs={"embedding":"Embeddings","relevance-score":"Reranking","3d-object":"3D","robot-actions":"Robot actions","labels":"Classification"};
const taskName=key=>outputs[key] || (key?key[0].toUpperCase()+key.slice(1):"Other");
export const format=e=>[e.format,e.quant].filter(Boolean).join(" · ");
export function mark(e) {
  if (logoNames.has(e.publisher)) return logo(e);
  const name=e.publisher || e.title;
  const color=colors[name.codePointAt(0)%colors.length];
  const node=el("span","logo monogram "+color,name.slice(0,2).toUpperCase());
  node.setAttribute("aria-hidden","true");
  return node;
}
export function amount(bytes) {
  const unit=["B","KB","MB","GB","TB"];
  if (!bytes) return "0 GB";
  const index=Math.min(4,Math.floor(Math.log10(bytes)/3));
  return Number((bytes/1000**index).toFixed(index>=3?2:1))+" "+unit[index];
}
function normalize(value) {
  return value.toLowerCase().replace(/[^a-z0-9]+/g,"");
}
export function matcher(query) {
  const terms=query.trim().split(/\s+/).map(normalize);
  return e=>terms.every(t=>e.search.includes(t));
}
export function indexEntry(e) {
  e.task=taskName(e.outputs[0]);
  e.search=normalize([e.name,e.title,e.format,e.quant,e.publisher,e.repo,e.license,
    ...e.inputs,...e.outputs,...e.engines,e.task].join(" "));
}
export function buildArchive(entries,open,host) {
  let page=0,formatFilter="";
  const limit=24;
  const buttons=[];
  const tasks=[...new Set(entries.map(e=>e.task))].sort();
  for (const name of tasks) $("task").append(new Option(name,name));
  for (const name of ["","GGUF","safetensors","GGML"]) {
    const count=entries.filter(e=>!name || name===e.format).length;
    const b=el("button","",name || "All",el("span","",String(count)));
    b.onclick=()=>{formatFilter=name;resetPage();};
    buttons.push({b,name});
    $("formats").append(b);
  }
  function entry(e) {
    const get=el("button","getFiles"+(!e.folder?" restricted":""),icon(e.folder?"download":"book"),e.folder?"Get files":"Review");
    get.onclick=()=>open(e);
    get.setAttribute("aria-haspopup","dialog");
    get.setAttribute("aria-label",(e.folder?"Get files for ":"Review license for ")+e.name);
    const title=el("button","entryTitle",e.title);
    title.onclick=get.onclick;
    const by=[e.publisher,e.task,e.engines[0]].filter(Boolean).join(" · ");
    const titles=el("div","titles",title,el("small","",by));
    const risk=scriptRisk(e);
    if (risk) titles.append(el("small","scriptRisk",risk));
    const identity=el("div","identity",mark(e),titles);
    const spec=el("div","entrySpec",el("span","",format(e)),el("small","",e.conditional?"License review":e.license));
    const size=el("div","entrySize",amount(e.size),el("small","",e.files.length+(e.files.length===1?" file":" files")));
    const pin=el("button","pinOne",icon("drive"));
    pin.title="Help host "+e.name;
    pin.setAttribute("aria-label",pin.title);
    pin.onclick=()=>host(e);
    const row=el("article","entry",identity,spec,size,el("div","entryActions",get,pin));
    row.dataset.name=e.name;
    return row;
  }
  function render() {
    const query=$("archiveQuery").value;
    const matches=matcher(query);
    const access=$("access").value,task=$("task").value,order=$("order").value;
    const rows=entries.filter(e=>matches(e) && (!formatFilter || e.format===formatFilter) &&
      (!access || (access==="conditional")===e.conditional) && (!task || task===e.task));
    const rank=e=>featured.includes(e.name)?featured.indexOf(e.name):featured.length;
    const byName=(a,b)=>a.name.localeCompare(b.name);
    if (order==="featured") rows.sort((a,b)=>rank(a)-rank(b)||byName(a,b));
    else if (order==="name") rows.sort(byName);
    else rows.sort((a,b)=>(a.size-b.size)*(order==="asc"?1:-1)||byName(a,b));
    for (const {b,name} of buttons) b.setAttribute("aria-pressed",name===formatFilter);
    $("clearArchive").hidden=!query;
    $("resetArchive").hidden=!(query||formatFilter||access||task||order!=="featured");
    $("archiveCount").textContent=rows.length+(rows.length===1?" entry":" entries");
    const pages=Math.ceil(rows.length/limit);
    page=Math.min(page,Math.max(0,pages-1));
    $("entries").replaceChildren(...rows.slice(page*limit,(page+1)*limit).map(entry));
    if (!rows.length) $("entries").append(el("p","noResults","No matches. Try another search or clear the filters."));
    $("previous").disabled=!page;
    $("next").disabled=page+1>=pages;
    $("pageCount").textContent="Page "+(page+1)+" of "+pages;
    $("pages").hidden=pages<=1;
  }
  function resetPage() { page=0;render(); }
  $("archiveQuery").oninput=resetPage;
  $("clearArchive").onclick=()=>{$("archiveQuery").value="";resetPage();$("archiveQuery").focus();};
  for (const id of ["access","task","order"]) $(id).onchange=resetPage;
  $("resetArchive").onclick=()=>{
    formatFilter="";
    $("archiveQuery").value="";
    for (const id of ["access","task","order"]) $(id).selectedIndex=0;
    resetPage();
  };
  for (const [id,step] of [["previous",-1],["next",1]]) {
    $(id).onclick=()=>{page+=step;render();$("archiveData").scrollIntoView();};
  }
  render();
  return render;
}
