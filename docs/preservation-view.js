import { scriptRisk } from "./script-risk.js";
import { $, el, icon, link } from "./ui.js";
import { amount, format, mark, matcher } from "./archive.js";
import { sizeOf } from "./pool-plan.js";

const levels=["At risk","Vulnerable","Replicated","Resilient"];
const pageSize=20;
const plural=(n,label)=>n+" "+label+(n===1?"":"s");
const stamp=new Intl.DateTimeFormat(undefined,{month:"short",day:"numeric",hour:"numeric",minute:"2-digit"});

function checkedAt(seconds) {
  const date=new Date(seconds*1000);
  const time=el("time","",stamp.format(date));
  time.dateTime=date.toISOString();
  time.title=date.toLocaleString();
  return time;
}

// Count a full retrieval once per active host, even if several verifiers
// retrieved the same copy or a receipt arrived through multiple relays.
function summarize(catalog,{ready,requests=[],reports=[],receipts=[]}) {
  const builds=new Map(catalog.map(item=>[item.name,{item,hosts:new Map(),checks:new Map()}]));
  if (ready) {
    for (const request of requests) {
      const build=builds.get(request.name);
      if (build) build.requested=true;
    }
    for (const report of reports) {
      if (["copying","verified","sharing"].includes(report.state))
        builds.get(report.name)?.hosts.set(report.pubkey,report);
    }
    for (const check of receipts) {
      const build=builds.get(check.name);
      const host=build?.hosts.get(check.host);
      if (!host?.checkable || host.state==="copying" || check.host===check.verifier) continue;
      const prior=build.checks.get(check.host);
      if (!prior || check.created>prior.created) build.checks.set(check.host,check);
    }
  }
  const rows=[...builds.values()];
  for (const row of rows) {
    row.level=ready?Math.min(3,row.checks.size):-1;
    row.peers=[...row.hosts.values()].filter(h=>h.checkable && h.state!=="copying")
      .sort((a,b)=>Number(row.checks.has(a.pubkey))-Number(row.checks.has(b.pubkey)));
    row.rank=row.peers.some(h=>!row.checks.has(h.pubkey))?0:row.requested?1:row.hosts.size?2:3;
  }
  return rows.sort((a,b)=>a.rank-b.rank);
}

function hostButton(item,host,inspect) {
  const button=el("button","checkPeer","Check host");
  button.dataset.host=host.pubkey;
  button.setAttribute("aria-haspopup","dialog");
  button.setAttribute("aria-label","Check host "+host.pubkey.slice(0,8)+" for "+item.name);
  button.onclick=event=>{
    if (event.isTrusted && self===top) inspect(item,host);
  };
  return button;
}

function evidence({item,checks,peers},inspect) {
  const details=el("details","checkEvidence",el("summary","","Hosts and receipts"));
  const proofs=el("div","preservationProofs");
  for (const host of peers) {
    const key=host.pubkey;
    const line=el("div","proofKey","Host ",el("code","",key));
    if (host!==peers[0]) line.append(hostButton(item,host,inspect));
    const entry=el("div","proofEntry",line);
    const check=checks.get(key);
    if (check) {
      entry.append(el("p","","Verifier ",el("code","",check.verifier)),
        el("p","","Full check · ",checkedAt(check.created)," · "+check.bytes.toLocaleString()+" bytes · "+
          plural(check.blocks,"block")));
      if (check.run) {
        const run=link("https://github.com/New1Direction/OPW/actions/runs/"+check.run,"View reported test run");
        entry.append(el("p","","Automated check · ",run),
          el("p","","Compare the receipt ID below with the GitHub run summary to confirm its origin."));
      } else entry.append(el("p","","Community check"));
      if (check.id) entry.append(el("p","","Receipt ID ",el("code","",check.id)));
    } else entry.append(el("p","","No recent full check for this host."));
    proofs.append(entry);
  }
  proofs.append(el("p","","Folder CID ",el("code","",item.folder)),
    el("p","","Manifest CID ",el("code","",item.manifest)));
  details.append(proofs);
  return details;
}

function buildRow(row,inspect) {
  const {item,level,checks,requested,hosts,peers}=row;
  const link=el("a","",item.title);
  link.href="#preservation/"+item.name;
  const name=el("div","titles",el("h3","",link),
    el("small","",[item.publisher,format(item),amount(sizeOf(item))].join(" · ")));
  if (scriptRisk(item)) name.append(el("small","scriptRisk",scriptRisk(item)));
  const label=el("span","preservationLevel",levels[level] || "Unavailable");
  label.dataset.level=level;
  const health=el("div","preservationHealth",label);
  if (level>=0) health.append(el("small","",plural(checks.size,"checked host")));
  const activity=el("div","preservationActivity");
  if (checks.size) {
    const latest=Math.max(...[...checks.values()].map(c=>c.created));
    const auto=[...checks.values()].some(c=>c.created===latest && c.run);
    activity.append(auto?"Automated check":"Last check",el("small","",checkedAt(latest)));
  } else if (peers.length) activity.append("Ready to check");
  else if (hosts.size) activity.append(plural(hosts.size,"host report"));
  else if (level>=0) activity.append("No host reports");
  const request=el("a","requestBuild",requested?"In queue":"Request",icon("arrow"));
  request.href="#pool/"+item.name;
  request.setAttribute("aria-label",(requested?"In queue · ":"Request preservation for ")+item.name);
  const actions=el("div","preservationActions",request);
  if (peers.length) actions.append(hostButton(item,peers[0],inspect));
  const article=el("article","preservationRow",el("div","identity",mark(item),name),health,activity,actions);
  article.dataset.name=item.name;
  if (checks.size || peers.length>1) article.append(evidence(row,inspect));
  return article;
}

export function createDashboard(catalog,inspect) {
  const node=(tag,id,...content)=>Object.assign(el(tag,"",...content),{id});
  const status=node("span","preservationStatus","Connecting…");
  status.setAttribute("role","status");
  const coverage=node("h2","preservationCoverage");
  const summary=node("div","preservationSummary");
  const metrics=levels.map((level,i)=>{
    const button=el("button","preservationMetric",el("span","",level),el("strong","","—"),
      el("small","",["0 checked hosts","1 checked host","2 checked hosts","3+ checked hosts"][i]));
    button.dataset.level=i;
    button.onclick=()=>{filter.value=filter.value===String(i)?"":String(i);resetPage();};
    summary.append(button);
    return button;
  });
  const about=el("details","preservationAbout",el("summary","",el("span","","How checks count"),
    " · Several host keys can belong to one person."),
    el("p","","Check host lets a separate browser download the full folder and manifest from one volunteer, verify file hashes and IPFS content IDs, then discard the data. The host and verifier sign a receipt. A host report alone adds no coverage."),
    el("p","","Each host key counts once per build for up to 24 hours. The host must renew its report every 5 minutes. A stop or expired report removes it from the count."),
    el("p","","These are signed community claims. They cannot prove independent ownership or future access. Counts cover the pool only. Public relays can return different results."));
  const search=node("input","preservationSearch");
  Object.assign(search,{type:"search",maxLength:150,placeholder:"Search public builds",autocomplete:"off"});
  search.setAttribute("aria-label","Search public builds");
  const filter=node("select","preservationFilter");
  filter.setAttribute("aria-label","Filter by preservation status");
  filter.append(new Option("All builds",""),new Option("Ready to check","checkable"),
    new Option("In queue","requested"),new Option("Checked","checked"),
    ...levels.map((s,i)=>new Option(s,String(i))));
  const controls=el("div","hostControls",el("div","search",icon("search"),search),filter);
  const count=node("span","preservationResults");
  count.setAttribute("role","status");
  const clear=el("button","","Clear filters");
  const list=node("div","preservationList");
  const prev=el("button","","← Previous"),next=el("button","","Next →"),position=el("span");
  const pages=el("div","preservationPages",prev,position,next);
  $("preservationPanel").replaceChildren(el("div","preservationHeading",coverage,status),summary,
    about,controls,el("div","preservationCount",count,clear),list,pages);

  let rows=[],page=0,routeName,exact,synced=false;
  function draw() {
    const query=matcher(search.value);
    const value=filter.value;
    for (const metric of metrics) metric.setAttribute("aria-pressed",metric.dataset.level===value);
    const matches=rows.filter(r=>(exact?r.item.name===exact:query(r.item)) &&
      (!value || (value==="checkable"?r.peers.length:value==="requested"?r.requested:
        value==="checked"?r.checks.size:String(r.level)===value)));
    const total=Math.ceil(matches.length/pageSize);
    page=Math.min(page,Math.max(0,total-1));
    const waiting=!synced && value;
    count.textContent=waiting?"Waiting for coverage data…":plural(matches.length,"public build");
    if (synced && !value && !search.value && !exact) {
      count.append(" · "+matches.filter(r=>r.requested).length+" in queue · "+
        matches.filter(r=>r.peers.length).length+" ready to check");
    }
    clear.hidden=!(search.value || value || exact);
    // Keep an open receipt and keyboard focus across incoming relay updates.
    const open=new Set([...list.querySelectorAll("details[open]")].map(d=>d.parentNode.dataset.name));
    const focus=document.activeElement;
    const prior=list.contains(focus) && focus.closest("article")?.dataset.name;
    let restore;
    const items=matches.slice(page*pageSize,(page+1)*pageSize).map(r=>{
      const article=buildRow(r,inspect);
      const details=article.querySelector("details");
      if (details && open.has(r.item.name)) details.open=true;
      if (prior===r.item.name) restore=[...article.querySelectorAll("a,summary,button")].find(n=>
        n.tagName===focus.tagName && n.className===focus.className && n.dataset.host===focus.dataset.host);
      return article;
    });
    if (!items.length) items.push(el("p","noResults",waiting?
      "Filter results will appear when a relay connects.":"No matching builds. Try another search or clear the filters."));
    list.replaceChildren(...items);
    restore?.focus({preventScroll:true});
    prev.disabled=!page;
    next.disabled=page+1>=total;
    pages.hidden=total<=1;
    position.textContent="Page "+(page+1)+" of "+total;
  }
  function resetPage() { page=0;draw(); }
  search.oninput=()=>{exact="";resetPage();};
  filter.onchange=resetPage;
  clear.onclick=()=>{exact=filter.value=search.value="";resetPage();search.focus();};
  for (const [button,by] of [[prev,-1],[next,1]]) {
    button.onclick=()=>{page+=by;draw();controls.scrollIntoView();};
  }
  return function render(snapshot,name) {
    const {ready,online}=snapshot;
    if (routeName!==name) {
      routeName=name;
      exact=name;
      search.value=catalog.find(e=>e.name===name)?.name || "";
      filter.value="";
      page=0;
    }
    synced=ready>0;
    rows=summarize(catalog,snapshot);
    status.textContent=ready?plural(ready,"relay")+" connected":online?"Syncing checks…":"Offline · Retrying…";
    status.classList.toggle("online",ready>0);
    const total=rows.filter(r=>r.checks.size).length;
    coverage.textContent=ready?total+" of "+catalog.length+" builds checked":"Coverage unavailable";
    for (const [i,metric] of metrics.entries()) {
      metric.disabled=!ready;
      metric.querySelector("strong").textContent=ready?rows.filter(r=>r.level===i).length:"—";
    }
    draw();
  };
}
