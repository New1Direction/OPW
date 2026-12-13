import { $, el, icon, link, copyLine, show } from "./ui.js";
import { amount, mark, format } from "./archive.js";
import { scriptRisk } from "./script-risk.js";

const provider="https://pirateface.co/";
const tracker="udp://tracker.pirateface.co:6969/announce";

// Never copy query parameters, account identifiers, external links or CIDs
// into invitations. A link preselects a public build and nothing else.
export function invite(item,mode="host") {
  if (item.conditional) return null;
  const url=new URL("./",location.href);
  url.hash=mode+"/"+item.name;
  const b=el("button","invite",icon("copy"),"Copy invite");
  b.type="button";
  b.title="Copy a link inviting someone to host "+item.name;
  b.setAttribute("aria-label",b.title);
  b.onclick=async()=>{
    try {
      await navigator.clipboard.writeText(url.href);
      b.replaceChildren(icon("check"),"Link copied");
      setTimeout(()=>b.replaceChildren(icon("copy"),"Copy invite"),2000);
    } catch {
      const title=el("h2","","Invite a host");
      title.id="modalTitle";
      show(title,el("p","",item.title+" · Opening this link won’t download files."),copyLine("invitation",url.href));
    }
  };
  return b;
}

async function snapshot(entries) {
  const response=await fetch("./torrents.json?v=1",{
    credentials:"omit",redirect:"error",
    integrity:"sha256-Sjx2BOrAbazKpEee6gir6bfvZVlt18hy6likcUKemTk="
  });
  if (!response.ok) throw new Error("No snapshot");
  const {observed,builds}=await response.json();
  const seen=new Set();
  if (!/^\d{4}-\d{2}-\d{2}$/.test(observed) || !builds.length) throw new Error("Invalid snapshot");
  const records=builds.map(b=>{
    const item=entries.find(e=>e.name===b.name);
    const repo=/^[a-z0-9_-][a-z0-9_.-]*\/[a-z0-9_-][a-z0-9_.-]*$/i;
    if (!item || item.conditional || item.code || seen.has(item.name) ||
        !repo.test(item.repo) || !repo.test(b.source) ||
        !/^[0-9a-f]{40}$/.test(b.v1) || !/^[0-9a-f]{40}$/.test(b.revision) ||
        !(b.v2===null || /^[0-9a-f]{64}$/.test(b.v2)) || typeof b.webseed!=="boolean" ||
        !Number.isSafeInteger(b.seeds) || b.seeds<0) throw new Error("Invalid torrent record");
    seen.add(item.name);
    return {...b,item};
  });
  return {observed,records};
}

// Construct links from a reviewed snapshot. Accept no tracker, web seed,
// peer address, magnet or payload path from the URL or third-party markup.
function magnet({item,v1,v2,revision,webseed}) {
  let href="magnet:?xt=urn:btih:"+v1;
  if (v2) href+="&xt=urn:btmh:1220"+v2;
  href+="&dn="+encodeURIComponent(item.name)+"&tr="+encodeURIComponent(tracker);
  if (webseed) href+="&ws="+encodeURIComponent(provider+"api/ws/"+item.repo+"/"+revision+"/");
  return href;
}

function card(record) {
  const {item,seeds,source,revision}=record;
  const name=el("h3","",item.title);
  const info=el("div","seedIdentity",mark(item),el("div","",name,
    el("small","",item.publisher+" · "+format(item)+" · "+item.license)));
  const risk=scriptRisk(item);
  if (risk) info.lastElementChild.append(el("small","scriptRisk",risk+". Review code before use."));
  const count=el("span","seedCount",seeds+(seeds===1?" seeder":" seeders"));
  const size=el("div","seedSize",el("strong","",amount(item.size)),count);
  const open=el("a","download magnet",icon("external"),"Open magnet");
  open.href=magnet(record);
  open.setAttribute("aria-label","Open magnet for "+item.name+" · "+amount(item.size));
  open.setAttribute("aria-describedby","seedPrivacy");
  const actions=el("div","seedActions",invite(item,"seed"),open);
  const ipfs=el("a","","Host via IPFS");
  ipfs.href="#host/"+item.name;
  const details=el("details","seedDetails",
    el("summary","","Files, sources and magnet"),
    el("p","",link(provider+item.repo,"Pirate Face")," · ",
      link("https://huggingface.co/"+source+"/tree/"+revision,"Pinned source")," · ",
      link(item.url,"6529 manifest")," · ",ipfs),
    el("p","","Review the license and keep required notices. Compare SHA-256 checksums before loading files. If your app didn’t open, copy the magnet into it."),
    copyLine("magnet",open.href));
  for (const file of item.files) {
    details.append(el("p","",file.path+" · "+amount(file.bytes)),copyLine("SHA-256 for "+file.path,file.sha256));
  }
  const row=el("article","seedRow",info,size,actions,details);
  row.dataset.name=item.name;
  return row;
}

export function setupSeeding(entries,planner) {
  let records=null,failed=false;
  const state=$("seedState");
  function render() {
    const [section,name,...extra]=location.hash.split("/");
    if (section==="#host") {
      const requested=entries.find(e=>!e.conditional && e.name===name);
      const invalid=name!==undefined && (!requested || extra.length>0);
      $("inviteError").hidden=!invalid;
      $("planner").hidden=invalid;
      if (!invalid && requested) planner.choose(requested);
      return;
    }
    if (section!=="#seed" || failed || !records) return;
    const visible=name===undefined?records.slice():records.filter(r=>!extra.length && r.name===name);
    const small=(a,b)=>a.item.size-b.item.size;
    visible.sort($("seedOrder").value==="fewest"?(a,b)=>a.seeds-b.seeds || small(a,b):small);
    $("seedOrder").hidden=name!==undefined;
    $("allSeeds").hidden=name===undefined;
    $("seedCount").textContent=visible.length===1?"1 matching build":visible.length+" matching builds";
    $("seedList").replaceChildren(...visible.map(card));
    $("seedList").hidden=!visible.length;
    state.hidden=!!visible.length;
    state.textContent=visible.length?"":"No reviewed torrent matches this invitation.";
  }
  $("seedOrder").onchange=render;
  window.addEventListener("hashchange",render);
  render();
  snapshot(entries).then(data=>{
    records=data.records;
    $("seedDate").dateTime=data.observed;
    $("seedDate").textContent=new Date(data.observed).toLocaleDateString("en-US",
      {day:"numeric",month:"short",year:"numeric",timeZone:"UTC"});
    planner.torrents(records.map(r=>r.name));
    $("seedTools").hidden=false;
    $("seedTotal").textContent=String(records.length);
    $("seedTotal").hidden=false;
    if (location.hash.split("/")[0]==="#seed") render();
  }).catch(()=>{
    failed=true;
    state.hidden=false;
    state.textContent="Torrent listings are unavailable. Use IPFS hosting or try again later.";
  });
}
