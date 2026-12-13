import {defaults,freshChat,instructions,same,titleOf,encryptedMessages,chatSnapshot,
  isCustom,restoredChat,transcriptStatus,auditLine,routeLabel,validConfig,validDestination} from "./studio.js";
import {PASS_MIN,FILE_LIMIT,lockChats,unlockChats} from "./backup.js";
import {discover,ask,checkApproval,setInstance} from "./network.ts";
import {plot} from "./art.js";

const $ = id => document.getElementById(id);
const input = $("prompt"), panel = $("panel"), body = $("panelBody"), thread = $("thread");
const icons = {
  moon:"M20.5 14A9 9 0 0 1 10 3.5 9 9 0 1 0 20.5 14Z",
  sun:"M12 2v2m0 16v2M2 12h2m16 0h2M5 5l1.5 1.5m11 11L19 19M5 19l1.5-1.5m11-11L19 5M17 12a5 5 0 1 0-10 0 5 5 0 1 0 10 0",
  shield:"M12 2 3.5 5.5v6C3.5 16.5 8 20 12 22c4-2 8.5-5.5 8.5-10.5v-6L12 2Zm-3.5 10 2 2.5 5-5",
  ghost:"M5 21V10a7 7 0 1 1 14 0v11l-3.5-2.5L12 21l-3.5-2.5L5 21Zm4-11v1m6-1v1",
  receipt:"M5 3l3 2 4-2 4 2 3-2v18l-3-2-4 2-4-2-3 2zm3 6h8m-8 4h6",
  history:"M3 12a9 9 0 1 0 3-6.7L3 8m0-5v5h5m4-1v5l3 2",
  plus:"M5 12h14M12 5v14",x:"M5 5l14 14M19 5 5 19",
  up:"M12 20V4m-7 7 7-7 7 7",down:"m6 9 6 6 6-6",
  layers:"m12 3 10 5-10 5L2 8zM2 12l10 5 10-5M2 16l10 5 10-5",
  settings:"M3 7h3m4 0h11M3 17h11m4 0h3M6 7a2 2 0 1 0 4 0 2 2 0 0 0-4 0m8 10a2 2 0 1 0 4 0 2 2 0 0 0-4 0",
  stop:"M6 6h12v12H6z",
  lock:"M7 10V7a5 5 0 0 1 10 0v3m-11 0h12a2 2 0 0 1 2 2v7a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2v-7a2 2 0 0 1 2-2m6 5v2",
  diagonal:"M5 19 19 5M7 5h12v12",
  bulb:"M9 17c0-3-4-3-4-8a7 7 0 0 1 14 0c0 5-4 5-4 8H9Zm1 4h4",
  code:"m7 7-5 5 5 5m10-10 5 5-5 5M14 4l-4 16",
  spark:"m10 4 1.6 5.4L17 11l-5.4 1.6L10 18l-1.6-5.4L3 11l5.4-1.6zM19 2v5m-2.5-2.5h5M18 16v5m-2.5-2.5h5",
  pen:"m4 16 12-12c2-2 6 2 4 4L8 20l-5 1zm10-9 4 4",
  check:"m4 12 5 5L20 6",
  copy:"M8 8h12v13H8zM15 5V3H3v13h2"
};
function icon(name) {
  const svg = document.createElementNS("http://www.w3.org/2000/svg","svg");
  svg.setAttribute("viewBox","0 0 24 24");
  svg.setAttribute("aria-hidden","true");
  const path = document.createElementNS(svg.namespaceURI,"path");
  path.setAttribute("d",icons[name]);
  svg.append(path);
  return svg;
}
document.querySelectorAll("[data-icon]").forEach(s=>s.append(icon(s.dataset.icon)));
plot($("art"));

let config, pin = "", offers = [], selected, problem = "", timer, pollSeq = 0;
const reloadMessage="The local client changed or its configuration is invalid. Save any chats you need, then reload this tab.";
let blocked=false;
function blockSite(){
  blocked=true;
  offers=[];
  selected=undefined;
  problem=reloadMessage;
  showError(problem);
  sync();
  throw Error(problem);
}
async function clientConfig(signal){
  const timeout=AbortSignal.timeout(8000);
  const resp=await fetch("/config.json",{credentials:"omit",cache:"no-store",redirect:"error",
    signal:signal?AbortSignal.any([signal,timeout]):timeout});
  if(!resp.ok)throw Error("Client configuration unavailable.");
  const settings=await resp.json();
  if(blocked||!validConfig(settings,config))blockSite();
  return settings;
}
let chats = [], chat = freshChat(), request, view = "";
const pretty = id => id==="sim/echo-v2"?"Echo simulator": id.startsWith("qwen3:") ? "Qwen3 " + id.slice(6).toUpperCase() : id;
const short = id => id.slice(0,7) + "…" + id.slice(-6);
const policy=()=>config?.mode==="client"?config.policy:undefined;
$("theme").onclick=()=>{
  const dark=document.documentElement.classList.toggle("dark");
  const b=$("theme");
  b.replaceChildren(icon(dark?"sun":"moon"));
  b.title="Switch to "+(dark?"light":"dark")+" mode";
  b.setAttribute("aria-label",b.title);
  document.querySelector("meta[name=theme-color]").content=dark?"#191918":"#faf9f6";
};
const local = () => config?.mode==="local";
function displayName(o){return o?o.registration?.simulation?o.name+" · Sim":pretty(o.model):""}
const usd=v=>"$"+(Number(v)/1e6).toLocaleString("en-US",{maximumFractionDigits:6});
function terms(o){
 const r=o.registration;
 return [o.available+"/"+r.concurrency+" free",r.contextTokens.toLocaleString()+" context",usd(r.inputPrice)+" in / "+usd(r.outputPrice)+" out per 1M"].join("  ·  ");
}
const el = (tag,text,cls) => {
  const node=document.createElement(tag);
  if (text) node.textContent=text;
  if (cls) node.className=cls;
  return node;
};
function button(text, handler, cls="secondary") {
  const b=el("button",text,cls);
  b.type="button";
  b.onclick=handler;
  return b;
}
function notify(text) {
  clearTimeout(timer);
  $("toast").textContent=text; $("toast").hidden=false;
  timer=setTimeout(()=>$("toast").hidden=true,2600);
}
async function copy(text,b) {
  try {
    await navigator.clipboard.writeText(text);
    if (!panel.open) return notify("Copied");
    const prev=b.textContent;b.textContent="Copied";
    setTimeout(()=>b.textContent=prev,1500);
  } catch { if (panel.open) body.append(el("code",text)); else notify("Select the text to copy it."); }
}
function copyButton(title,text) {
  const b=button(title,()=>copy(text,b));return b;
}
function showError(message="") {
  $("problem").hidden=!message;
  $("problem").textContent=message;
}
function sync() {
  const idle=offers.find(o=>same(o,selected));
  const count=offers.length;
  $("nodes").querySelector("i").classList.toggle("online",!!count || !!request);
  $("count").textContent=request?"Generating":count?count+" node"+(count===1?"":"s")+" online":problem?"Disconnected":"No idle nodes";
  $("model").textContent=selected?displayName(selected):pin?"Pinned provider":"Choose a model";
  $("choose").title=selected ? selected.name+" · "+selected.model+" · "+short(selected.id):"Find a provider";
  const label=config?.lab?"Simulation":routeLabel(config,selected);
  const tel=$("telemetry");
  tel.hidden=!config?.lab;
  if(config?.lab){
   const free=offers.reduce((a,v)=>a+v.available,0);
   tel.textContent=config.relays+" loopback relays   ·   "+free+" idle slots   ·   No real tokens or charges";
  }
  $("routeLabel").textContent=label;
  $("route").title=label+" · View privacy details";
  $("route").setAttribute("aria-label",$("route").title);
  $("adjust").classList.toggle("custom",isCustom(chat.settings));
  $("adjust").disabled=!!request;
  $("temporary").setAttribute("aria-pressed",String(chat.temporary));
  $("tempLabel").textContent=chat.temporary?"Temporary chat on":"Temporary chat";
  $("temporary").disabled=!!request;
  const banner=$("banner");
  banner.hidden=!chat.restored;
  banner.textContent=chat.restored?"Restored locally. Review instructions and choose a provider before continuing.":"";
  input.placeholder=config?.lab?"Send a test message…":chat.temporary?"Message without saving to history…":"Message the model…";
  $("send").disabled=!request && (!config||blocked||!input.value.trim());
  $("send").title=request?"Stop waiting":!idle?"Find a provider":"Send message";
  $("send").setAttribute("aria-label",$("send").title);
  $("send").replaceChildren(icon(request?"stop":"up"));
}
async function refresh() {
  if (!config || blocked || request) return;
  const seq=++pollSeq;
  try {
    await clientConfig();
    if(seq!==pollSeq||blocked)return;
    const items=await discover();
    if (seq!==pollSeq) return;
    if(blocked||items.some(o=>!validDestination(config,o)))blockSite();
    offers=items.filter(o=>!pin||o.id===pin);
    problem="";
    const current=offers.find(o=>same(o,selected));
    if (current) selected=current;
    else if (!selected && (offers.length===1||config.lab)){
      selected=offers.slice().sort((a,b)=>Number(a.registration.inputPrice-b.registration.inputPrice))[0];
    }
  } catch (e) {
    if (seq!==pollSeq) return;
    offers=[]; problem=blocked?reloadMessage:"Cannot reach the local client. Check that it is running and reload if it restarted.";
  }
  if (problem && !chat.messages.length) showError(problem);
  else if (!problem && $("problem").textContent===lastProblem) showError();
  lastProblem=problem;
  sync();
}
let lastProblem="";
function show(title,type) {
  view=type;
  panel.scrollTop=0;
  $("panelTitle").textContent=title;
  body.replaceChildren();
  if (!panel.open) panel.showModal();
}
function actions(...items) {
  const a=el("div","","actions");a.append(...items);body.append(a);
}
const para = text=>body.append(el("p",text));
const sub = text=>body.append(el("h3",text));
const close = () => panel.close();
$("close").onclick=close;
panel.onclick=e=>{if (e.target===panel && !panel.matches(":hover")) close()};
panel.onclose=()=>{if(!panel.open){view="";body.replaceChildren()}};
function option(title,detail,handler,current=false) {
  const b=button("",handler,"option"+(current?" current":""));
  const text=el("span");
  text.append(el("strong",title),el("small",detail));
  b.append(text);
  if(current)b.append(icon("check"));
  body.append(b);return b;
}
function showKey(o) {
  sub("Provider public key");
  body.append(el("code",o.id));
}
function field(text,control) {
  const wrap=el("label","","field");
  wrap.append(el("span",text),control);
  control.setAttribute("aria-label",text);
  return wrap;
}
function textField(type,placeholder="") {
  const control=el("input");
  control.type=type;control.placeholder=placeholder;
  control.autocomplete="off";control.spellcheck=false;
  return control;
}
function filterList(rows,placeholder) {
  if(!rows.length)return;
  const search=textField("search",placeholder);
  search.setAttribute("aria-label",placeholder);
  const empty=el("p","No matches.");
  empty.hidden=true;
  search.oninput=()=>{
    const q=search.value.trim().toLowerCase();
    for(const [row,key] of rows)row.hidden=!key.toLowerCase().includes(q);
    empty.hidden=rows.some(([row])=>!row.hidden);
  };
  rows[0][0].before(search);
  body.append(empty);
}
function showNodes() {
  if(!config||blocked)return showError(problem||reloadMessage);
  show("Model providers","nodes");
  para(config.lab?"These simulated providers run on your device. Each has a signed identity and one capacity limit across "+config.relays+" relays. Prices are examples.":policy()?"This client requires a verifier’s signed approval for the current session. The approved worker reads your chat.":"The relay handles encrypted messages. The provider reads your chat. Check the key before sending.");
  if (problem) para(problem);
  if (!offers.length && !problem) para(pin?"The pinned provider is busy, offline or unavailable under your policy.":"No providers are idle. Refresh to check again or connect a provider.");
  const rows=[];
  for (const o of offers) {
    const b=option(o.name+" · "+pretty(o.model)+(o.registration.simulation?"  ·  Test":""),terms(o),()=>{
      if(request){notify("Finish the current request first.");return}
      const choose=()=>{selected=o;showError();sync();close();input.focus()};
      if(chat.messages.length&&!chat.restored&&!same(o,chat.provider)){
        return leaveChat(()=>{loadChat(freshChat());choose()});
      }
      choose();
    },same(o,selected));
    rows.push([b,[o.name,o.model,pretty(o.model),o.id].join(" ")]);
  }
  if(rows.length>1)filterList(rows,"Find a model, provider or key");
  if (selected) {
    if(selected.registration){
      const r=selected.registration;
      sub("Signed registration");
      para(selected.name+" · "+r.model+" · Sequence "+String(r.sequence));
      detail("Weights digest",r.weightsSha256);
      detail("Session HPKE key",r.encryptionKey);
      detail("Signature",r.signature);
    }
    showKey(selected);
    const row=[copyButton("Copy key",selected.id)];
    if (!local())row.push(copyButton("Copy identity pin","--provider "+selected.id));
    actions(...row);
  } else if (pin) showKey({id:pin});
  if (!local() && !policy()) {
    para("For identity-only access, verify the key independently. Start the client with both --allow-unattested and --provider KEY. The operator can read and retain chats.");
    sub("Volunteer compute");
    para("All relay users can request inference. Set a positive limit on engine calls for this process, including failed attempts.");
    body.append(el("code","weightlink-v2 provide --relay RELAY_ORIGIN --model MODEL_ID --weights-sha256 DIGEST --max-attempts LIMIT"));
  }
  actions(button("Refresh",async()=>{
    await refresh();if(panel.open&&view==="nodes")showNodes();
  }),button("Done",close,"primary"));
}
$("nodes").onclick=$("choose").onclick=showNodes;
$("adjust").onclick=()=>{
  show("Chat settings","settings");
  const base=chat.settings;
  const system=el("textarea");
  system.value=base.system;system.maxLength=49152;
  system.placeholder="Tell the model how to respond…";
  system.rows=4;system.spellcheck=false;
  const presets=el("div","","presets");
  function mark(){
    [...presets.children].forEach((b,i)=>b.setAttribute("aria-pressed",String(system.value===instructions[i][1])));
  }
  for (const [name,text] of instructions) {
    const pick=button(name,()=>{system.value=text;mark()},"preset");
    presets.append(pick);
  }
  mark();system.oninput=mark;
  body.append(presets,field("System instructions",system));
  const tokenCount=el("select");
  for(const n of [...new Set([256,512,1024,2048,4096,base.tokens])].sort((a,b)=>a-b))
    tokenCount.add(new Option(n.toLocaleString()+" tokens",n,false,n===base.tokens));
  const knob=(v,max)=>{
    const i=textField("number","Model default");
    i.min="0";i.max=String(max);i.step="any";i.value=v??"";
    return i;
  };
  const temp=knob(base.temperature,2),top=knob(base.top_p,1);
  const cols=el("div","","cols");
  cols.append(field("Temperature · 0–2",temp),field("Top P · 0–1",top));
  body.append(cols,field("Maximum reply length",tokenCount));
  para("These settings apply only to this chat. Instructions go to the selected provider with each message.");
  actions(button("Reset",()=>{
    const d=defaults();system.value=d.system;tokenCount.value=d.tokens;
    temp.value=top.value="";mark();
  }),button("Save settings",()=>{
    if(!temp.reportValidity()||!top.reportValidity()||request)return;
    const number=i=>i.value===""?null:Number(i.value);
    if(new TextEncoder().encode(system.value.trim()).length>49152){
      system.setCustomValidity("Instructions exceed 48 KiB.");system.reportValidity();
      system.setCustomValidity("");return;
    }
    chat.settings={system:system.value.trim(),temperature:number(temp),top_p:number(top),tokens:Number(tokenCount.value)};
    sync();close();notify("Chat settings saved");
  },"primary"));
};
function detail(title,value) {
  const group=el("details");
  group.append(el("summary",title),el("code",value));
  body.append(group);
}
function download(filename,text) {
  const url=URL.createObjectURL(new Blob([text],{type:"application/octet-stream"}));
  const a=el("a");a.href=url;a.download=filename;
  document.body.append(a);a.click();a.remove();
  setTimeout(()=>URL.revokeObjectURL(url),60000);
}
function showApproval(g) {
  sub("External verifier");
  para("Signature checked for this session. Approval expires "+new Date(g.until*1000).toLocaleString()+".");
  detail("Verifier public key",policy().authority);
  detail("Application digest",g.image_sha256);
  detail("Model weights digest",g.weights_sha256);
  detail("Evidence digest",g.evidence_sha256);
}
function receiptPanel(m){
  const r=m.receipt;
  show("Usage receipt","receipt");
  const counts=el("div","","counts");
  for(const [name,n] of [["Input",r.prompt_tokens],["Output",r.completion_tokens],["Cached input",r.cached_tokens]]){
    const cell=el("div");cell.append(el("strong",n.toLocaleString()),el("small",name));counts.append(cell);
  }
  body.append(counts);
  sub(r.simulation?"Signed simulation · excluded from production":"Provider signature checked");
  para(pretty(r.model)+" · "+new Date(r.finished*1000).toLocaleString()+". Cached tokens are included in the input count.");
  if(m.approval)showApproval(m.approval);
  else para("This reply has no independent verifier approval.");
  para("The provider reports the counts. A signature alone cannot establish what hardware ran the model or how many tokens it processed.");
  detail("Provider public key",r.provider);
  detail("Request ID",r.id);
  detail("Signed metadata",JSON.stringify(JSON.parse(auditLine(m)),null,2));
  para("The receipt includes keys, time, counters and encrypted packet hashes. It omits message text.");
  actions(button("Save receipt",()=>download("weightlink-"+r.id+".jsonl",auditLine(m))),button("Done",close,"primary"));
}
function routeRow(name,note) {
  const row=el("div","","waypoint"), text=el("div");
  text.append(el("strong",name),el("small",note));
  row.append(el("i"),text);body.append(row);
}
async function privacyPanel(){
  if(!config||blocked)return showError(problem||reloadMessage);
  show("Your privacy","privacy");
  const o=selected;
  const mode=config.lab?"Local simulation":routeLabel(config,o);
  body.append(el("span",mode,"pill"));
  routeRow("Your browser",chat.temporary?"This chat is excluded from history and backups.":"Chats stay in this tab until reload. You can save an encrypted backup.");
  routeRow(local()?"Local relay":"Encrypted relay",local()?"The chat and model service connect over loopback.":"An encrypted packet travels through the relay. It sees connection details, model, timing, packet sizes and any signed counts.");
  routeRow(o?pretty(o.model):"Model provider",local()?"Only a local test worker reads the conversation. Every reply and token count is simulated.":policy()?"Your installed client requires current approval from your verifier. The approved worker reads your conversation in plaintext.":"The selected operator can read and retain the conversation, even with encryption in transit.");
  if(o)detail("Provider public key",o.id);
  if(policy()&&o){
    const result=el("p","Checking the current approval…");
    result.setAttribute("role","status");body.append(result);
    try {
      const grant=await checkApproval(o,policy());
      if(!result.isConnected || !panel.open)return;
      result.remove();showApproval(grant);
      para("The browser checks the verifier’s signature. The verifier is responsible for checking hardware evidence.");
    }catch{
      if(!result.isConnected || !panel.open)return;
      result.textContent="No current approval could be verified. Sending is blocked until a check succeeds.";
    }
  } else if(!policy()) {
    sub("No independent verifier");
    para("Signing a message proves control of a key. It cannot establish which GPU or weights processed it.");
  }
  detail("How the protocol works","Ed25519 authenticates listings and receipts. Each request uses HPKE with X25519, HKDF-SHA256 and AES-128-GCM. Ordered response chunks are bound to a final signed receipt. Anyone serving the page controls its JavaScript. For stronger checks, run the installed client with an independent policy.");
  actions(button("View providers",showNodes),button("Done",close,"primary"));
}
$("route").onclick=$("about").onclick=privacyPanel;

function leaveChat(next) {
  if(request){notify("Stop the current request first.");return}
  if(!chat.temporary||!chat.messages.length)return next();
  show("Discard temporary chat?","discard");
  para("This conversation will disappear when you leave. It is excluded from history and backups.");
  actions(button("Stay",close),button("Discard chat",next,"primary"));
}
function loadChat(c) {
  if(request)return;
  chat=c;
  if(c.restored)selected=offers.find(o=>same(o,c.provider)) || (offers.length===1?offers[0]:undefined);
  else if(c.provider)selected=c.provider;
  input.value="";showError();render();resize();sync();close();input.focus();refresh();
}
function newChat() {leaveChat(()=>loadChat(freshChat()))}
$("home").onclick=$("new").onclick=newChat;
$("temporary").onclick=()=>{
  if(request)return;
  if(chat.messages.length){
    if(chat.temporary)return newChat();
    show("Start a temporary chat?","temporary");
    para("Your current chat stays in this tab. The new conversation will stay out of history and encrypted backups. Provider visibility stays the same.");
    actions(button("Cancel",close),button("Start temporary chat",()=>loadChat({...freshChat(),temporary:true}),"primary"));
    return;
  }
  chat.temporary=!chat.temporary;sync();
  notify(chat.temporary?"Excluded from history and backups":"History stays in this tab");
};
function manage(c){
  show("Manage chat","manage");
  const name=textField("text",titleOf(c));name.value=c.title||"";name.maxLength=120;
  body.append(field("Chat title",name));
  actions(button("Delete",()=>{
    show("Delete chat?","delete");para("This removes the chat from this tab. Existing backup files stay unchanged.");
    actions(button("Cancel",historyPanel),button("Delete chat",()=>{
      chats=chats.filter(row=>row!==c);
      if(c===chat)loadChat(freshChat());
      else historyPanel();
    },"primary"));
  }),button("Back up chat",()=>backupPanel([c])),button("Save",()=>{c.title=name.value.trim();historyPanel()},"primary"));
}
function historyPanel(){
  show("Chat history","history");
  para(chats.length?"These chats disappear on reload. Back up the ones you want to keep.":"No chats saved in this tab. Reloading clears history.");
  if(!request)actions(...(chats.length?[button("Back up all",()=>backupPanel(chats),"primary")]:[]),button("Restore backup",()=>backupPanel(null)));
  const rows=[];
  for (const c of chats) {
    const row=el("div","","history-row");
    const title=titleOf(c);
    const choice=option(title,pretty(c.provider.model)+(c.restored?"  ·  Restored":"  ·  "+short(c.provider.id)),
      ()=>leaveChat(()=>loadChat(c)),c===chat);
    row.append(choice);
    if(!request){
      const more=button("",()=>manage(c),"square");
      more.append(icon("pen"));more.title="Manage chat";more.setAttribute("aria-label","Manage "+title);
      row.append(more);
    }
    body.append(row);
    rows.push([row,[title,c.provider.model,c.provider.name,c.provider.id].join(" ")]);
  }
  if(chats.length>1)filterList(rows,"Find a chat by title or model");
  if(chats.length&&!request)actions(button("Clear history",()=>{
    show("Clear all history?","clear");
    para("This removes saved chats from the tab. Downloaded backups and the active temporary chat are unaffected.");
    actions(button("Cancel",historyPanel),button("Clear history",()=>{
      chats=[];if(chat.temporary)close();else loadChat(freshChat());
    },"primary"));
  }));
}
$("history").onclick=historyPanel;

function backupPanel(list) {
  const saving=!!list;
  show(saving?"Encrypted backup":"Restore a backup","backup");
  const file=textField("file");
  file.accept=".weightlink,.json";
  if(saving){
    para("Save "+list.length+(list.length===1?" chat":" chats")+" as an encrypted file. Includes conversations, settings and provider labels. Temporary chats and receipts are excluded.");
  }else{
    para("Open a Weightlink file on this device. Restored chats are added to this tab. Nothing is sent to a model.");
    body.append(field("Encrypted file",file));
  }
  const password=textField("password","At least "+PASS_MIN+" characters");
  const repeat=textField("password","Repeat your passphrase");
  for(const input of [password, repeat]) input.maxLength=2048;
  password.autocomplete=saving?"new-password":"off";repeat.autocomplete="new-password";
  body.append(field("Passphrase",password));
  if(saving){
    body.append(field("Confirm passphrase",repeat));
    para("Choose a unique passphrase. There is no recovery if you lose it.");
  }
  const note=el("div","","feedback");
  note.setAttribute("role","alert");body.append(note);
  const back=button("Back",historyPanel);
  const run=button(saving?"Encrypt and save":"Unlock chats",async()=>{
    if(request||run.disabled)return;
    run.disabled=back.disabled=true;
    const active=()=>panel.open&&run.isConnected;
    try{
      if(saving){
        if(password.value!==repeat.value)throw Error("The passphrases don’t match.");
        note.textContent="Encrypting on this device…";
        const json=await lockChats(chatSnapshot(list),password.value);
        if(!active())return;
        download("weightlink-"+new Date().toISOString().slice(0,10)+".weightlink",json);
        close();notify("Encrypted file created");
      }else{
        const chosen=file.files[0];
        if(!chosen||!chosen.size||chosen.size>FILE_LIMIT)throw Error("Choose a Weightlink backup up to 8 MiB.");
        note.textContent="Checking the file…";
        const data=await chosen.text();
        if(!active())return;
        const items=(await unlockChats(data,password.value)).map(restoredChat);
        if(!active())return;
        if(items.length+chats.length>256)throw Error("This tab would exceed 256 chats. Restore in a fresh tab.");
        show("Add restored chats?","restore");
        para("Found "+items.length+(items.length===1?" chat":" chats")+". Check the titles below. Review imported instructions before continuing a conversation.");
        for(const c of items.slice(0,5))body.append(el("p",titleOf(c),"restored-title"));
        if(items.length>5)para("And "+(items.length-5)+" more.");
        actions(button("Cancel",historyPanel),button("Add to history",()=>{
          chats=[...items,...chats];historyPanel();
        },"primary"));
      }
    }catch(err){note.textContent=err.message||"Could not process the backup."}
    finally{password.value=repeat.value="";run.disabled=back.disabled=false}
  },"primary");
  actions(back,run);
}

function format(node,s) {
  // Never parse model output as HTML or load model-provided URLs.
  if (s.split("**",1025).length>1024 || s.split("```",129).length>128) {node.append(document.createTextNode(s));return}
  s.split("```").forEach((piece,index)=>{
    if(index%2) {
      const pre=el("pre");
      pre.append(el("code",piece.replace(/^[a-zA-Z0-9_.+-]*\n/,"").trimEnd()));
      node.append(pre);
    } else {
      for(const [i,t] of piece.split("**").entries())
        node.append(i%2 ? el("strong",t) : document.createTextNode(t));
    }
  });
}
function render() {
  const active=!!chat.messages.length;
  document.body.classList.toggle("chat",active);
  thread.hidden=!active;thread.replaceChildren();
  for(const m of chat.messages) {
    const turn=el("article","","turn "+m.role);
    if(m.role==="user") turn.textContent=m.content;
    else {
      const author=el("div","","author"), logo=el("img");
      logo.src="/mark.svg";logo.alt="";
      author.append(logo,m.restored?"Restored reply":pretty(chat.provider.model));turn.append(author);
      format(turn,m.content);
      const b=button("Copy",()=>copy(m.content,b),"copy");
      b.prepend(icon("copy"));
      const tools=el("div","","reply-actions"); tools.append(b);
      if(m.receipt){
        const fmt=n=>n.toLocaleString();
        const proof=button((m.receipt.simulation?"Test receipt":m.approval?"Verifier + receipt":"Signed receipt")+" · "+fmt(m.usage.prompt_tokens)+" in / "+fmt(m.usage.completion_tokens)+" out",()=>receiptPanel(m),"proof");
        proof.prepend(icon("receipt"));proof.title="Inspect signed usage";
        tools.append(proof);
      }
      turn.append(tools);
    }
    thread.append(turn);
  }
  if(request){
    const pending=el("div","Waiting for "+pretty(chat.provider.model)+"…","turn pending");
    pending.prepend(el("i","","dot"));thread.append(pending);
  }
  const main=document.querySelector("main");
  main.scrollTop=main.scrollHeight;
}
function resize(){
  input.style.height="";
  if(input.scrollHeight>input.clientHeight)input.style.height=input.scrollHeight+"px";
}
input.oninput=()=>{resize();sync()};
input.onkeydown=e=>{
  if(e.key==="Enter"&&!e.shiftKey&&!e.isComposing){
    e.preventDefault();
    if(!request)$("composer").requestSubmit();
  }
};
for(const b of document.querySelectorAll("[data-suggestion]")){
  b.onclick=()=>{input.value=b.dataset.suggestion;resize();sync();input.focus()};
}
function submit() {
  if(request){request.abort();return}
  if(!config||blocked)return showError(problem||reloadMessage);
  const prompt=input.value.trim();
  if(!prompt)return;
  const o=offers.find(item=>same(item,selected));
  const status=transcriptStatus(chat,o,local());
  if(status==="offline"||status==="mismatch"){showNodes();return}
  if(status==="confirm"||status==="restore"){
    show(status==="restore"?"Continue a restored chat?":"Send to this provider?","trust");
    sub(o.name+" · "+o.model);
    if(o.registration.simulation)para("This provider labels its responses and counts as simulated.");
    if(status==="restore"){
      para("This sends the entire restored conversation and its current instructions to the selected model. A backup cannot verify the original provider.");
      if(chat.settings.system){
        sub("Imported instructions");body.append(el("code",chat.settings.system));
      }
    }
    para(local()?"The local simulator receives this conversation.":policy()?"The approved worker reads the entire conversation in plaintext. This client checks your verifier’s signed approval for the session.":"The operator can read and retain this conversation. Check the public key independently.");
    showKey(o);
    actions(button("Cancel",close),button("Send message",()=>{close();send(o,prompt)},"primary"));
    return;
  }
  send(o,prompt);
}
async function send(o,prompt) {
  if(request||(!chat.restored&&chat.provider&&!same(o,chat.provider)))return;
  ++pollSeq;showError();
  request=new AbortController();
  const timeout=setTimeout(()=>request?.abort("timeout"),265000);
  const previous=chat.provider;
  chat.messages.push({role:"user",content:prompt});
  chat.provider=o;
  input.value="";input.readOnly=true;render();resize();sync();
  try {
    await clientConfig(request.signal);
    if(!validDestination(config,o))blockSite();
    request.signal.throwIfAborted();
    const {tokens,temperature,top_p}=chat.settings;
    const update=text=>{
      const item=thread.querySelector(".pending");
      if(item){item.classList.add("partial");item.textContent=text;}
    };
    const answer=await ask(o,encryptedMessages(chat),tokens,request.signal,{temperature,top_p,policy:policy(),update});
    if(answer.error)throw Error(answer.error);
    chat.messages.push({role:"assistant",content:answer.content,usage:answer.usage,
      receipt:answer.receipt,approval:answer.approval});
    chat.restored=false;
    if(!chat.temporary)chats=[chat,...chats.filter(c=>c!==chat)];
  } catch (err){
    chat.messages.pop();chat.provider=previous;
    if(!input.value)input.value=prompt;
    // Parser errors may contain fragments of an unverified answer.
    showError(blocked?reloadMessage:request.signal.aborted?(request.signal.reason==="timeout"?"The model timed out.":"Stopped waiting. The provider may still finish the request."):
      err.name==="OperationError"?"The reply could not be authenticated.":
      err.message==="The request exceeds this provider’s limits."?err.message:
      "No verified reply was received. Check the provider and approval. Reload if the local client restarted.");
  } finally {
    clearTimeout(timeout);request=null;input.readOnly=false;
    render();resize();sync();refresh();
  }
}
$("composer").onsubmit=e=>{e.preventDefault();submit()};
try {
  if(!["localhost","[::1]"].includes(location.hostname)&&!/^127(?:\.\d{1,3}){3}$/.test(location.hostname))blockSite();
  const settings=await clientConfig();
  const linked=location.hash.slice(1);
  if (!settings.pin && linked && !/^provider=[\w-]{43}$/.test(linked)) throw Error("Invalid provider link. Check the link and reload.");
  pin=settings.pin || linked.slice("provider=".length);
  if(pin&&!/^[\w-]{43}$/.test(pin))throw Error("Invalid provider key. Check the link and reload.");
  setInstance(settings.instance);
  config=settings;
  if(config.lab){
    document.querySelector("#welcome h1").textContent="Test the network";
    document.querySelector("#welcome p").textContent="Send a message through a local simulation. No models required.";
    $("suggestions").hidden=true;
    document.body.classList.add("lab");
  }
  window.addEventListener("hashchange",()=>location.reload());
  await refresh();
  setInterval(()=>{if(!document.hidden)refresh()},7000);
  document.addEventListener("visibilitychange",()=>{if(!document.hidden)refresh()});
} catch(e){problem=e.message;showError(problem);sync()}
