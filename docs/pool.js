import { $, el, link } from "./ui.js";
import { amount, mark, format } from "./archive.js";
import { isSupported } from "./host-runtime.js?v=7";
import { openVolunteer } from "./tab-host.js?v=7";
import { eligible, budgets, sizeOf } from "./pool-plan.js";

const inPool=()=>location.hash.split("/")[0]==="#pool";
const plural=(n,what)=>n+" "+what+(n===1?"":"s");
const modelLink=item=>{
  const a=el("a","",item.title);
  a.href="#host/"+item.name;
  return a;
};

function result(id,message,bad=false) {
  const p=$(id);
  p.hidden=!message;
  p.textContent=message;
  p.classList.toggle("problem",bad);
}

function renderQueue({online,ready,requests,reports},items) {
  const status=$("poolStatus"),queue=$("poolQueue");
  status.classList.toggle("online",ready>0);
  status.textContent=ready?plural(ready,"relay")+" connected":online?"Syncing queue…":"Connecting to relays…";
  $("poolStats").hidden=!ready;
  $("poolStats").textContent=plural(requests.length,"request")+" · "+plural(reports.length,"volunteer session");
  const groups=new Map();
  for (const report of reports) {
    if (report.state==="waiting") continue;
    if (!groups.has(report.name)) groups.set(report.name,[]);
    groups.get(report.name).push(report.state);
  }
  const names=new Set([...requests.map(r=>r.name),...groups.keys()]);
  const rows=[];
  for (const name of names) {
    const item=items.get(name);
    if (!item) continue;
    const states=groups.get(name) || [];
    const label=states.includes("sharing")?"Sharing reported":states.includes("verified")?
      "Files checked locally":states.length?"Downloading":"Needs a host";
    const title=el("div","",modelLink(item),el("small","",item.publisher+" · "+format(item)));
    const row=el("article","poolRow",el("div","poolIdentity",mark(item),title),
      el("span","poolSize",amount(sizeOf(item))),el("span","poolLabel",label));
    row.dataset.name=name;
    rows.push(row);
  }
  queue.hidden=!ready || !rows.length;
  queue.replaceChildren(...rows);
  result("poolState",!ready?"Waiting for a relay to sync. Retrying automatically.":
    rows.length?"":"No active requests here yet. Request a model above or volunteer while you wait.");
}

export function setupPool(entries) {
  const catalog=eligible(entries).sort((a,b)=>sizeOf(a)-sizeOf(b) || a.name.localeCompare(b.name));
  const items=new Map(catalog.map(e=>[e.name,e]));
  const model=$("poolModel"),request=$("requestModel"),budget=$("poolBudget"),join=$("volunteerStorage");
  let wire,starting=false,pending=false,host,controller;
  for (const e of catalog) model.add(new Option(e.title+" · "+format(e)+" · "+amount(sizeOf(e)),e.name));
  for (const bytes of budgets) budget.add(new Option(amount(bytes),String(bytes)));
  model.disabled=budget.disabled=false;
  function selectModel() {
    const item=items.get(model.value);
    request.disabled=!item || pending || !wire;
    result("requestResult","");
    if (!item) return result("requestInfo","Choose a public build. This link didn’t match the catalog.",true);
    result("requestInfo",item.publisher+" · "+item.license+" · "+amount(sizeOf(item))+
      (item.folderBytes>item.size?" shared folder":" with manifest"));
  }
  function updateLimit() {
    const limit=Number(budget.value);
    const choices=catalog.filter(item=>sizeOf(item)<=limit);
    $("eligibleCount").textContent=choices.length+" eligible builds · View licenses";
    $("eligibleModels").replaceChildren(...choices.map(e=>el("p","",link(e.url,e.name)," · "+amount(sizeOf(e))+
      " · ",e.licenseUrl?link(e.licenseUrl,e.license):e.license)));
    join.disabled=!isSupported() || !choices.length || !budgets.includes(limit);
    join.textContent="Volunteer up to "+amount(limit);
    if (!isSupported()) result("volunteerResult","Open a current desktop browser to volunteer.",true);
  }
  model.onchange=selectModel;
  budget.onchange=updateLimit;
  updateLimit();
  async function route() {
    if (!inPool()) {
      if (!pending) { wire?.close(); wire=null; }
      return;
    }
    const [,name,...extra]=location.hash.split("/");
    if (name!==undefined) model.value=extra.length?"":name;
    else if (!model.value) model.selectedIndex=0;
    if (!pending) selectModel();
    if (wire || starting) return;
    starting=true;
    try {
      const {connectPool}=await import("./pool-wire.min.js");
      if (!inPool()) return;
      wire=connectPool([...items.keys()],snapshot=>renderQueue(snapshot,items));
      request.disabled=!items.has(model.value);
    } catch {
      $("poolStatus").textContent="Unavailable";
      result("poolState","Couldn’t load the pool. Refresh to retry or use IPFS hosting.",true);
    } finally {starting=false;}
  }
  window.addEventListener("hashchange",route);
  window.addEventListener("pagehide",()=>{wire?.close();wire=null;});
  window.addEventListener("pageshow",event=>{if (event.persisted) route();});
  route();

  request.onclick=async event=>{
    if (!event.isTrusted || top!==self || !inPool() || pending || !wire || !items.has(model.value)) return;
    const item=items.get(model.value);
    pending=model.disabled=request.disabled=true;
    result("requestResult","Waiting for a relay to confirm…");
    try {
      const count=await wire.request(item.name);
      result("requestResult","Request published for "+item.title+". "+plural(count,"relay")+
        " confirmed. A volunteer still needs to host it.");
    } catch {
      result("requestResult","No relay confirmed your request. Try again or copy an invite from IPFS hosting.",true);
    } finally {
      pending=model.disabled=false;
      request.disabled=!items.has(model.value) || !wire;
      if (!inPool()) {wire?.close();wire=null;}
    }
  };

  $("poolFocus").onclick=()=>host?.focus();
  $("poolQuickStop").onclick=$("poolStop").onclick=()=>{
    $("poolQuickStop").disabled=$("poolStop").disabled=true;
    controller?.abort();
  };
  join.onclick=async event=>{
    if (!event.isTrusted || top!==self || !inPool() || host || join.disabled) return;
    const bytes=Number(budget.value);
    if (!budgets.includes(bytes)) return;
    controller=new AbortController();
    let selected="";
    try {
      host=openVolunteer(catalog,bytes,controller.signal,event=>{
        if (event.phase==="matched") selected=event.label+" · ";
        if (event.phase==="stopping") $("poolStop").disabled=true;
        result("volunteerResult",selected+(event.title || "Stopping…"));
      });
      result("volunteerResult","Keep this page open until the host window is ready.");
      $("poolNotice").hidden=$("poolSession").hidden=$("poolQuickStop").disabled=$("poolStop").disabled=false;
      join.hidden=budget.disabled=true;
      await host.finished;
      result("volunteerResult","Stopped. Temporary hosting files cleared.");
    } catch (error) {
      result("volunteerResult",error.message || "Could not open the host window.",true);
    } finally {
      host=controller=null;
      $("poolNotice").hidden=$("poolSession").hidden=true;
      join.hidden=budget.disabled=false;
    }
  };
}
