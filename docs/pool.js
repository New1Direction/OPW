import { setupLimits, meter } from "./limits-ui.js";
import { scriptRisk } from "./script-risk.js";
import { $, el, link } from "./ui.js";
import { amount, mark, format } from "./archive.js";
import { isSupported } from "./host-runtime.js?v=10";
import { openVolunteer, isPilotBuild, pilotUntil } from "./tab-host.js?v=10";
import { eligible, budgets, sizeOf } from "./pool-plan.js";

import { createDashboard } from "./preservation-view.js?v=10";
import { inspectPeer } from "./check-dialog.js?v=10";

const dashboard=()=>location.hash.split("/")[0]==="#preservation";
const inPool=()=>location.hash.split("/")[0]==="#pool";
const invited=()=>location.hash==="#pool/yolos-tiny";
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

function renderQueue({online,ready,requests,reports,receipts=[]},items) {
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
    const checks=receipts.filter(r=>r.name===name);
    if (checks.length || reports.some(r=>r.name===name && r.checkable)) {
      const action=el("a","",checks.length?plural(checks.length,"checked host")+" →":"Check host →");
      action.href="#preservation/"+name;
      title.append(action);
    }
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
  const target=items.get("yolos-tiny");
  const model=$("poolModel"),request=$("requestModel"),budget=$("poolBudget"),join=$("volunteerStorage");
  const limits=setupLimits("pool");
  let connected=false,wire,starting=false,pending=false,host,controller;
  const renderDashboard=createDashboard(catalog,(e,r)=>{if (wire && dashboard()) inspectPeer(catalog,e,r,wire);});
  const empty={online:0,ready:0,requests:[],reports:[],receipts:[]};
  let snapshot=empty;
  function render(data) {
    snapshot=data;
    if (dashboard()) renderDashboard(data,location.hash.split("/").slice(1).join("/"));
    if (inPool()) renderQueue(data,items);
  }
  function disconnect() {
    wire?.close();
    wire=null;
    snapshot=empty;
  }
  for (const e of catalog) model.add(new Option(e.title+" · "+format(e)+" · "+amount(sizeOf(e)),e.name));
  for (const bytes of budgets) budget.add(new Option(amount(bytes),String(bytes)));
  model.disabled=budget.disabled=false;
  function selectModel() {
    const item=items.get(model.value);
    request.disabled=!item || pending || !wire;
    result("requestResult","");
    $("requestRisk").textContent=item?scriptRisk(item):"";
    $("requestRisk").hidden=!$("requestRisk").textContent;
    if (!item) return result("requestInfo","Choose a public build. This link didn’t match the catalog.",true);
    result("requestInfo",item.publisher+" · "+item.license+" · "+amount(sizeOf(item))+
      (item.folderBytes>item.size?" shared folder":" with manifest"));
  }
  let pilot=false,expiry;
  function updateLimit() {
    pilot=invited();
    $("poolActions").classList.toggle("targeted",pilot);
    $("queueVolunteer").hidden=pilot;
    $("pilotVolunteer").hidden=!pilot;
    $("volunteerHeading").textContent=pilot?"Host YOLOS Tiny":"Volunteer storage";
    join.setAttribute("aria-describedby",pilot?"pilotVolunteer poolDisclosure":"poolDisclosure eligibleCount");
    clearTimeout(expiry);
    if (pilot) {
      limits.update(sizeOf(target));
      $("poolRisks").hidden=true;
      const remaining=pilotUntil-Date.now();
      $("pilotWindow").hidden=remaining<=0;
      if (remaining>0 && remaining<=2147483647) expiry=setTimeout(()=>$("pilotWindow").hidden=true,remaining);
      join.disabled=!isSupported() || !isPilotBuild(target);
      join.textContent="Host YOLOS Tiny";
      if (!isPilotBuild(target)) result("volunteerResult","This invitation no longer matches the public catalog.",true);
      else if (!isSupported()) result("volunteerResult","Open a current desktop browser to volunteer.",true);
      return;
    }
    const limit=Number(budget.value);
    const choices=catalog.filter(item=>sizeOf(item)<=limit);
    limits.update(limit);
    const flagged=choices.filter(scriptRisk);
    $("poolRisks").hidden=!flagged.length;
    $("poolRisks").textContent=flagged.length+" eligible "+(flagged.length===1?"folder has":"folders have")+" code warnings. Hosting shares the files without running them.";
    $("eligibleCount").textContent=choices.length+" eligible builds · View licenses";
    $("eligibleModels").replaceChildren(...choices.map(e=>el("p","",link(e.url,e.name)," · "+amount(sizeOf(e))+
      " · ",e.licenseUrl?link(e.licenseUrl,e.license):e.license,scriptRisk(e)?el("small","scriptRisk",scriptRisk(e)):"")));
    join.disabled=!isSupported() || !choices.length || !budgets.includes(limit);
    join.textContent="Volunteer up to "+amount(limit);
    if (!isSupported()) result("volunteerResult","Open a current desktop browser to volunteer.",true);
  }
  model.onchange=selectModel;
  budget.onchange=updateLimit;
  updateLimit();
  const toggle=$("relayToggle");
  toggle.disabled=false;
  toggle.onclick=event=>{
    if (!event.isTrusted || top!==self || pending || (!inPool() && !dashboard())) return;
    connected=!connected;
    if (!connected) disconnect();
    route(true);
  };
  async function route(keepSelection=false) {
    $("relayPrivacy").hidden=!inPool() && !dashboard();
    if (!inPool() && !dashboard()) {
      connected=false;
      disconnect();
      return;
    }
    render(snapshot);
    if (inPool()) {
      if (pilot!==invited()) {
        if (!host) result("volunteerResult","");
        updateLimit();
      }
      const [,name,...extra]=location.hash.split("/");
      if (keepSelection!==true) {
        if (name!==undefined) model.value=extra.length?"":name;
        else if (!model.value) model.selectedIndex=0;
      }
      if (!pending) selectModel();
    }
    toggle.textContent=connected?"Disconnect relays":"Connect to relays";
    if (!connected) {
      $("poolStatus").textContent=$("preservationStatus").textContent="Disconnected";
      result("poolState","Connect to relays to view public requests. Volunteering connects its own window.");
      return;
    }
    if (wire || starting) return;
    starting=true;
    try {
      const {connectPool}=await import("./pool-wire.min.js?v=10");
      if (!connected || (!inPool() && !dashboard())) return;
      wire=connectPool([...items.keys()],render,{catalog});
      request.disabled=!items.has(model.value);
    } catch {
      $("preservationStatus").textContent="Unavailable · Refresh to retry";
      $("poolStatus").textContent="Unavailable";
      result("poolState","Couldn’t load the pool. Refresh to retry or use IPFS hosting.",true);
    } finally {starting=false;}
  }
  window.addEventListener("hashchange",route);
  window.addEventListener("libraryreset",route);
  window.addEventListener("pagehide",()=>{connected=false;disconnect();});
  window.addEventListener("pageshow",event=>{if (event.persisted) route();});
  route();

  request.onclick=async event=>{
    if (!event.isTrusted || top!==self || !inPool() || pending || !wire || !items.has(model.value)) return;
    const item=items.get(model.value);
    toggle.disabled=pending=model.disabled=request.disabled=true;
    result("requestResult","Waiting for a relay to confirm…");
    try {
      const count=await wire.request(item.name);
      result("requestResult","Request published for "+item.title+". "+plural(count,"relay")+
        " confirmed. A volunteer still needs to host it.");
    } catch {
      result("requestResult","No relay confirmed your request. Try again or copy an invite from IPFS hosting.",true);
    } finally {
      toggle.disabled=pending=model.disabled=false;
      request.disabled=!items.has(model.value) || !wire;
      if (!inPool() && !dashboard()) disconnect();
    }
  };

  $("poolFocus").onclick=()=>host?.focus();
  $("poolQuickStop").onclick=$("poolStop").onclick=()=>{
    $("poolQuickStop").disabled=$("poolStop").disabled=true;
    controller?.abort();
  };
  join.onclick=async event=>{
    if (!event.isTrusted || top!==self || !inPool() || host || join.disabled) return;
    if (pilot!==invited() || (pilot && !isPilotBuild(target))) return;
    const bytes=pilot?sizeOf(target):Number(budget.value);
    if (!pilot && !budgets.includes(bytes)) return;
    controller=new AbortController();
    let selected="",exhausted=false;
    $("poolUpload").hidden=true;
    try {
      host=openVolunteer(pilot?[target]:catalog,bytes,controller.signal,event=>{
        if (event.phase==="upload" || event.phase==="quota") {
          if (event.phase==="quota") exhausted=true;
          meter(event,$("poolUpload"));
          return;
        }
        if (event.phase==="matched") selected=event.label+" · ";
        if (event.phase==="stopping") $("poolStop").disabled=true;
        result("volunteerResult",selected+(event.title || "Stopping…"));
      },pilot,limits.read());
      result("volunteerResult","Keep this page open until the host window is ready.");
      $("poolNotice").hidden=$("poolSession").hidden=$("poolQuickStop").disabled=$("poolStop").disabled=false;
      $("poolLimits").disabled=join.hidden=budget.disabled=true;
      await host.finished;
      result("volunteerResult",(exhausted?"Upload limit reached.":"Stopped.")+" Temporary hosting files cleared.");
    } catch (error) {
      result("volunteerResult",error.message || "Could not open the host window.",true);
    } finally {
      host=controller=null;
      $("poolNotice").hidden=$("poolSession").hidden=true;
      $("poolLimits").disabled=join.hidden=budget.disabled=false;
    }
  };
}
