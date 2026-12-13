// Tab-scoped state helpers. A restored transcript has no authority to select a
// destination, suppress a confirmation, or attach a proof to a message.
export const defaults = () => ({system:"", tokens:1024, temperature:null, top_p:null});
export const freshChat = () => ({messages:[], title:"", settings:defaults(), temporary:false});
export const instructions = [
  ["Default", ""],
  ["Code review", "Review the code for correctness, security, and performance. Rank findings by impact. Include a focused fix and a test case for each issue. State what you could not verify."],
  ["Research", "Separate evidence from assumptions. Identify disagreements and missing information. Use the sources I give you and never invent citations."],
  ["Editor", "Preserve my meaning and voice. Improve clarity, trim repetition, and explain the most consequential edit in one sentence."],
];
export const same = (a,b) => Boolean(a && b && a.id===b.id && a.model===b.model);
export const sameSession = (a,b) => same(a,b) && Boolean(a.encryption_key) && a.encryption_key===b.encryption_key;
export const isCustom = s => Object.entries(defaults()).some(([k,v])=>s[k]!==v);

// The server chooses one random instance ID for the lifetime of its site.
// Never carry the tab's previous consent into a different loopback process.
const key32=s=>typeof s==="string"&&/^[\w-]{42}[AEIMQUYcgkosw048]$/.test(s);
const pins=["authority","weights_sha256","image_sha256"];
export function validConfig(c,previous){
  if(!c||c.version!==2||!["client","local"].includes(c.mode)||c.lab!==(c.mode==="local")||
     typeof c.instance!=="string"||!/^([\w-]{21})[AQgw]$/.test(c.instance)||
     (c.pin!==""&&!key32(c.pin)))return false;
  if("policy" in c&&(c.lab||!c.policy||!pins.every(k=>key32(c.policy[k]))))return false;
  return !previous||(c.instance===previous.instance&&c.mode===previous.mode&&c.pin===previous.pin&&
    pins.every(k=>c.policy?.[k]===previous.policy?.[k]));
}
export function validDestination(c,o){
  return !!o?.registration&&validConfig(c)&&(!c.pin||c.pin===o.id)&&
    (!c.lab||o.registration.simulation===true)&&(!c.policy||o.registration.simulation===false);
}

export function titleOf(c) {
  return c.title || [...(c.messages[0]?.content||"New chat").replace(/\s+/gu," ").trim()].slice(0,72).join("");
}
export function encryptedMessages(c) {
  const history=c.messages.map(({role,content})=>({role,content}));
  if(c.settings.system)history.unshift({role:"system",content:c.settings.system});
  return history;
}
export function chatSnapshot(chats) {
  return chats.filter(c=>!c.temporary && c.messages.length && c.messages.at(-1).role==="assistant")
    .map(c=>{
      const {id,name,model}=c.provider;
      const {system,tokens,temperature,top_p}=c.settings;
      return {
        provider:{id,name,model}, title:c.title || "",
        settings:{system,tokens,temperature,top_p},
        messages:c.messages.map(({role,content})=>({role,content}))
      };
    });
}
export function restoredChat(c) {
  const clean=chatSnapshot([c])[0];
  if(!clean)throw Error("Incomplete chat in backup.");
  for(const m of clean.messages)if(m.role==="assistant")m.restored=true;
  return {...clean, temporary:false, restored:true};
}
export function transcriptStatus(c,offer,local) {
  if (!offer) return "offline";
  if (c.restored) return "restore";
  if (c.provider && !same(c.provider,offer)) return "mismatch";
  if (!local && !sameSession(c.provider,offer)) return "confirm";
  return "ready";
}
export function auditLine(answer) {
  if (!answer.receipt) throw Error("A signed usage receipt is required.");
  const row={receipt:answer.receipt};
  if(answer.approval)row.endorsement=answer.approval;
  return JSON.stringify(row)+"\n";
}
export function routeLabel(config,selected) {
  if(config?.mode==="local")return "On this device";
  if(config?.mode==="client" && config.policy)return "Approval required";
  if(!selected)return "Privacy details";
  return "Encrypted relay";
}
