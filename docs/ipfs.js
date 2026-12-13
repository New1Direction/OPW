import { $, icon, el, link, logo, fileSize, fileURL, show, copyLine } from "./ui.js";

const registry="https://github.com/6529-Collections/6529-ai/blob/9f785a1f8e05595afb31355590e784da61d1c5ec/pins/registry/manifests/";
const setup="https://docs.ipfs.tech/install/command-line/";
const mirrors=new Map();
export const mirrorFor=file=>mirrors.get(file);

export async function prepareIPFS(models) {
  const response=await fetch("./ipfs.json",{
    credentials:"omit",redirect:"error",
    integrity:"sha256-k1cWdwbUoga0cMPWy7V+6Lf6BkWW8JKsUjSbDPZedIs="
  });
  if (!response.ok) throw new Error("IPFS metadata unavailable");
  const rows=await response.json();
  // An optional mirror must match this exact GGUF, even after a catalog update.
  const bundles=[];
  for (const p of rows) {
    const model=models.find(m=>m.id===p.id);
    const file=model?.files.find(f=>f.sha256===p.sha256 && f.bytes===p.bytes);
    if (!file || model.license!=="Apache 2.0" || !/^[\w-][\w.-]*\.gguf$/.test(file.name) ||
        ![p.cid,p.folder].every(id=>/^bafybei[a-z2-7]{52}$/.test(id)) ||
        !/^bafkrei[a-z2-7]{52}$/.test(p.manifest) || !/^[a-z0-9.-]+$/.test(p.name) ||
        !Number.isSafeInteger(p.total) || p.total<=file.bytes) continue;
    bundles.push({...p,model,file,url:registry+p.name+".json"});
  }
  if (!bundles.length) throw new Error("No matching bundles");
  buildPlanner(bundles);
  for (const item of bundles) mirrors.set(item.file,item);
  $("ipfsFilter").hidden=false;
  $("hostError").hidden=true;
  $("planner").hidden=false;
}

export function ipfsButton(file,primary=false) {
  const item=mirrorFor(file);
  const button=el("button",primary?"download ipfs":"ipfs",icon("cube"),primary?"Get via IPFS":"IPFS");
  if (primary) button.append(el("span","filesize",fileSize(file.bytes)));
  button.type="button";
  button.title="Download "+item.model.name+" "+file.quant+" via IPFS";
  button.setAttribute("aria-label",button.title);
  button.setAttribute("aria-haspopup","dialog");
  button.onclick=()=>openMirror(item);
  return button;
}

function openMirror({model,file,cid,url,choose}) {
  const title=el("h2","","Download via IPFS");
  title.id="modalTitle";
  const header=el("div","identity",logo(model),el("div","titles",title,
    el("p","author",model.name+" · "+file.quant)));
  const gateway=link("https://ipfs.filebase.io/ipfs/"+cid+"?download=true&filename="+encodeURIComponent(file.name),"Download via IPFS");
  gateway.className="gateway download";
  gateway.replaceChildren(icon("download"),"Download via IPFS",el("span","filesize",fileSize(file.bytes)));
  const help=el("a","","Help host this file");
  help.href="#host";
  help.onclick=()=>{choose(); $("modal").close();};
  show(header,
    el("p","note","The public Filebase gateway can see your IP address and requested file. Availability depends on peers and gateway limits."),
    gateway,
    el("p","note","If the gateway stalls, ",link(fileURL(model,file),"use Hugging Face"),"."),
    el("h3","","IPFS content ID (CID)"),copyLine("CID",cid),
    el("h3","","Get this file with ",link(setup,"Kubo")),
    copyLine("IPFS command",'ipfs get -o "'+file.name+'" /ipfs/'+cid),
    el("h3","","SHA-256"),copyLine("SHA-256",file.sha256),
    el("p","note","Compare the downloaded file’s checksum before use. ",link(url,"6529 manifest")," · ",link(model.licenseUrl,"License")),
    el("p","note",help));
  $("modal").querySelector(".close").focus({preventScroll:true});
}

function amount(n) {
  return n>0 && n<1e9 ? (n/1e6).toFixed(1)+" MB" : fileSize(n);
}

function buildPlanner(bundles) {
  const budgets=[1,5,10,20,40];
  const choices=bundles.map(item=>{
    const input=el("input");
    input.type="checkbox";
    input.onchange=refresh;
    item.choose=()=>fit(budgets.find(gb=>item.total<=gb*1e9),item);
    const name=el("span","bundleName",item.model.name,
      el("small","",item.model.publisher+" · "+item.file.quant));
    const label=el("label","",input,logo(item.model),name,el("span","bundleSize",amount(item.total)));
    const source=link(item.url,"");
    source.title="View "+item.model.name+" manifest";
    source.setAttribute("aria-label",source.title);
    $("bundles").append(el("div","bundle",label,source));
    return input;
  });
  let budget;
  const selected=()=>bundles.filter((item,i)=>choices[i].checked);
  const total=items=>items.reduce((sum,item)=>sum+item.total,0);
  function refresh() {
    const items=selected(),used=total(items),left=budget-used;
    $("usage").classList.toggle("over",left<0);
    $("used").textContent=amount(used);
    $("limit").textContent="of "+amount(budget);
    $("bar").max=budget;
    $("bar").value=Math.min(budget,used);
    $("hostStatus").textContent=items.length+(items.length===1?" model":" models")+" selected · "+
      amount(Math.abs(left))+(left<0?" over budget":" left");
    $("review").disabled=!used || left<0;
    $("clearBundles").disabled=!used;
  }
  function fit(gb,requested) {
    budget=gb*1e9;
    let remaining=budget;
    for (const button of $("budgets").children) button.setAttribute("aria-pressed",button.value===String(gb));
    choices.forEach((input,i)=>{
      input.checked=requested ? requested===bundles[i] : bundles[i].total<=remaining;
      if (input.checked) remaining-=bundles[i].total;
    });
    refresh();
  }
  for (const gb of budgets) {
    const button=el("button","",gb+" GB");
    button.type="button";
    button.value=gb;
    button.onclick=()=>fit(gb);
    $("budgets").append(button);
  }
  $("clearBundles").onclick=()=>{choices.forEach(input=>input.checked=false);refresh();};
  $("review").onclick=()=>{
    const items=selected();
    if (items.length && total(items)<=budget) review(items,amount(total(items)));
  };
  fit(1);
}

function review(items,size) {
  const title=el("h2","","Review pin commands");
  title.id="modalTitle";
  const sources=el("div","sources");
  for (const item of items) {
    sources.append(el("div","",link(item.url,item.model.name)," · ",link(item.model.licenseUrl,"License")));
  }
  const commands=items.map(item=>"ipfs pin add "+item.folder+"\nipfs pin add "+item.manifest).join("\n\n");
  const output=copyLine("pin commands",commands);
  output.classList.add("pinCommands");
  output.querySelector("button").append("Copy commands");
  show(title,
    el("p","","About "+size+" before IPFS overhead. Each pair of commands downloads and keeps a model folder with its license, plus a separate manifest."),
    el("p","note","Hosting uses upload bandwidth. Your IP address, peer ID and shared content IDs can be ",
      link("https://docs.ipfs.tech/concepts/privacy-and-encryption/","publicly visible"),"."),
    el("p","note",link(setup,"Set up Kubo")," on the host and start the IPFS daemon. Review each manifest and license, then run the commands in a second terminal. Leave the daemon running to share."),
    sources,output,
    el("p","note","Availability depends on peers. ",link("https://docs.ipfs.tech/reference/kubo/cli/#ipfs-pin-ls","Check your pins")));
}
