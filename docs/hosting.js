import { invite } from "./seeding.js";
import { $, icon, el, link, show, copyLine } from "./ui.js";
import { amount, format, mark, matcher } from "./archive.js";
import { browserHost } from "./tab-host.js?v=10";
import { flagFolders, scriptRisk } from "./script-risk.js";

// Pinning a folder also pins files from sibling variants. Charge each CID once.
function plan(items) {
  const pins=new Map();
  for (const item of items) {
    pins.set(item.folder,item.folderBytes);
    pins.set(item.manifest,item.manifestBytes);
  }
  return {pins,used:Array.from(pins.values()).reduce((a,b)=>a+b,0)};
}

function selectionRisk(items) {
  const warnings=[];
  if (items.some(item=>item.folderScripts)) warnings.push("Selected folders include scripts.");
  if (items.some(item=>item.folderPatches)) warnings.push("Selected folders include code patches.");
  if (items.some(item=>item.code)) warnings.push("Some models require custom code.");
  if (warnings.length) warnings.push("Hosting stores and shares files without running them. Review any code before use.");
  return warnings.join(" ");
}

export function buildPlanner(entries,open,authorize) {
  const browser=browserHost(entries,exportList);
  const warning=el("p","scriptRisk");
  warning.id="selectionRisk";
  warning.setAttribute("aria-live","polite");
  $("shareWarning").after(warning);
  for (const id of ["startHost","review"]) {
    const button=$(id);
    button.setAttribute("aria-describedby",((button.getAttribute("aria-describedby")||"")+" "+warning.id).trim());
  }
  const budgets=[1,10,100,1000,6000];
  const selected=new Set(),matchesTorrent=new Set();
  const rows=new Map();
  const sorted=entries.slice().sort((a,b)=>a.folderBytes-b.folderBytes || a.name.localeCompare(b.name));
  function updateList() {
    const matches=matcher($("hostQuery").value),filter=$("hostFilter").value;
    let count=0;
    for (const [item,row] of rows) {
      const match=!filter || (filter==="selected"?selected.has(item):(filter==="conditional")===item.conditional);
      row.hidden=!match || !matches(item);
      if (!row.hidden) count++;
    }
    $("hostEmpty").hidden=count>0;
  }
  function refresh() {
    const budget=$("customGB").valueAsNumber*1e9;
    const {used,pins}=plan(selected),left=budget-used;
    $("pinCount").textContent=pins.size+" items";
    const valid=Number.isFinite(budget) && $("customGB").validity.valid;
    for (const b of $("budgets").children) b.setAttribute("aria-pressed",valid && Number(b.value)*1e9===budget);
    $("usage").classList.toggle("over",!valid || left<0);
    $("used").textContent=amount(used);
    $("limit").textContent=valid?"of "+amount(budget):"";
    $("bar").max=valid?budget:1;
    $("bar").value=valid?Math.min(budget,used):0;
    $("hostStatus").textContent=selected.size+(selected.size===1?" entry":" entries")+" selected · "+
      (valid?amount(Math.abs(left))+(left<0?" over budget":" left"):"Enter a whole GB limit");
    $("review").disabled=!valid || !used || left<0;
    warning.textContent=selectionRisk([...selected]);
    warning.hidden=!warning.textContent;
    browser.update(selected,used,!$("review").disabled);
    $("clearBundles").disabled=!used;
    updateInvite();
    updateList();
  }
  function updateInvite() {
    const single=selected.size===1 && [...selected][0];
    $("hostInvite").replaceChildren();
    if (!single || single.conditional) return;
    $("hostInvite").append(invite(single));
    if (matchesTorrent.has(single.name)) {
      const torrent=el("a","","Torrent option",icon("arrow"));
      torrent.href="#seed/"+single.name;
      $("hostInvite").append(torrent);
    }
  }
  function updateSelection() {
    for (const [item,row] of rows) {
      const input=row.querySelector("input");
      if (input) input.checked=selected.has(item);
    }
    refresh();
  }
  function fit(gb) {
    selected.clear();
    $("customGB").value=gb;
    const seen=new Set();
    let remaining=gb*1e9;
    for (const item of sorted) {
      if (item.conditional) continue;
      const needed=(seen.has(item.folder)?0:item.folderBytes)+item.manifestBytes;
      if (needed>remaining) continue;
      selected.add(item);
      seen.add(item.folder);
      remaining-=needed;
    }
    updateSelection();
  }
  function choose(item) {
    if (browser.active()) return;
    selected.clear();
    selected.add(item);
    $("customGB").value=Math.ceil((item.folderBytes+item.manifestBytes)/1e9);
    $("hostQuery").value="";
    $("hostFilter").value="selected";
    updateSelection();
  }
  function fillRow(item,row) {
    const name=el("span","bundleName",item.title,
      el("small","",format(item)+(item.folderBytes>item.size?" · Shared folder":"")));
    const risk=scriptRisk(item);
    if (risk) name.append(el("small","scriptRisk",risk));
    const size=el("span","bundleSize",amount(item.folderBytes+item.manifestBytes));
    if (item.folder) {
      const input=el("input");
      input.type="checkbox";
      input.onchange=()=>{
        if (input.checked) selected.add(item); else selected.delete(item);
        refresh();
      };
      const info=el("button","rowInfo",icon("cube"));
      info.title="View files and license for "+item.name;
      info.setAttribute("aria-label",info.title);
      info.onclick=()=>open(item);
      row.replaceChildren(el("label","",input,mark(item),name,size),info);
    } else {
      const review=el("button","requestPair",icon("book"),name,el("span","bundleSize","Review"));
      review.onclick=()=>authorize(item,()=>{choose(item);$("modal").close();window.scrollTo(0,0);});
      row.replaceChildren(review);
    }
  }
  for (const item of sorted) {
    const row=el("div","bundle");
    row.dataset.name=item.name;
    rows.set(item,row);
    fillRow(item,row);
    $("bundles").append(row);
  }
  $("hostQuery").oninput=updateList;
  $("hostFilter").onchange=updateList;
  $("hostModes").onchange=refresh;
  $("customGB").oninput=refresh;
  for (const gb of budgets) {
    const b=el("button","",gb>=1000?(gb/1000)+" TB":gb+" GB");
    b.value=gb;
    b.onclick=()=>fit(gb);
    $("budgets").append(b);
  }
  $("allPublic").onclick=()=>{
    $("hostQuery").value="";
    $("hostFilter").value="selected";
    fit(6000);
  };
  $("clearBundles").onclick=()=>{
    selected.clear();
    if ($("hostFilter").value==="selected") $("hostFilter").value="";
    updateSelection();
  };
  $("review").onclick=()=>{
    if (!$("review").disabled) review([...selected]);
  };
  // Keep the first click small. Filling a larger budget is an explicit choice.
  $("customGB").value=1;
  selected.add(sorted.find(e=>!e.conditional));
  updateSelection();
  return {
    choose,
    torrents(names){for (const name of names) matchesTorrent.add(name); updateInvite();},
    unlock(item) {
      flagFolders(entries);
      for (const [sibling,row] of rows) if (sibling.folder===item.folder) fillRow(sibling,row);
      updateSelection();
    }
  };
}

// WebUI bulk import accepts one CID per line. Never send reviewed IDs to
// a remote pinning service or attempt to access a local node from this site.
function exportList(items) {
  const {pins}=plan(items);
  const url=URL.createObjectURL(new Blob([[...pins.keys()].join("\n")],{type:"text/plain;charset=utf-8"}));
  const download=el("a");
  download.href=url;
  download.download="repo-ing-ipfs.txt";
  document.body.append(download);
  download.click();
  download.remove();
  setTimeout(()=>URL.revokeObjectURL(url),30000);
}

function review(items) {
  const {pins,used}=plan(items);
  const warning=selectionRisk(items);
  const title=el("h2","","Review pin commands");
  title.id="modalTitle";
  const sources=el("details","sources",el("summary","","Review sources and licenses ("+items.length+")"));
  for (const item of items) {
    const license=item.licenseUrl?link(item.licenseUrl,item.license):item.license;
    const source=el("div","",link(item.url,item.name)," · ",license);
    const risk=scriptRisk(item);
    if (risk) source.append(el("small","scriptRisk"," · "+risk));
    sources.append(source);
  }
  const commands=Array.from(pins.keys(),cid=>"ipfs pin add "+cid).join("\n");
  const output=copyLine("pin commands",commands);
  output.classList.add("pinCommands");
  output.querySelector("button").append("Copy commands");
  show(title,
    ...(warning?[el("p","scriptRisk",warning)]:[]),
    el("p","",amount(used)+" before overhead · "+pins.size+" pins. Each shared folder downloads once, including any other builds in it. Each build also has a separate manifest."),
    el("p","note","Hosting uses upload bandwidth. Your IP address, peer ID and shared content IDs can be ",
      link("https://docs.ipfs.tech/concepts/privacy-and-encryption/","publicly visible"),"."),
    el("p","note",link("https://docs.ipfs.tech/install/command-line/","Set up Kubo")," and start the IPFS daemon. Check the license and keep required notices. Run the commands in a second terminal. Leave the daemon running to share."),
    sources,output,el("p","note","Availability depends on peers. ",link("https://docs.ipfs.tech/reference/kubo/cli/#ipfs-pin-ls","Check your pins")));
}
