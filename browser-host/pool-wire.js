import { schnorr } from "@noble/curves/secp256k1.js";
import { sha256 } from "@noble/hashes/sha2.js";
import { bytesToHex, hexToBytes } from "@noble/hashes/utils.js";

const relays=["wss://relay.damus.io","wss://relay.primal.net","wss://nos.lol"];
const kind=39429, topic="repo-ing-pool-v1", day=86400, lease=300;
const encoder=new TextEncoder();
const hex64=/^[a-f0-9]{64}$/;
const hash=e=>sha256(encoder.encode(JSON.stringify([0,e.pubkey,e.created_at,kind,e.tags,e.content])));

// NIP-01 addressable events. A key may request each public build once and
// replace its one current volunteer report. "stopped" is a short tombstone.
function payload(state,name,created) {
  const request=state==="request";
  const address=topic+(request?":request:"+name:":host");
  return {
    kind,created_at:created,content:JSON.stringify([state,name]),
    tags:[["d",address],["t",topic],["expiration",String(created+(request?day:lease))]]
  };
}
function valid(names,state,name) {
  if (state==="waiting" || state==="stopped") return name==="";
  return ["request","copying","verified","sharing"].includes(state) && names.has(name);
}

// Relay data is untrusted. The only payload a client may act on is a
// canonical operation over a locally approved model identifier.
function parse(e,names,now) {
  if (e?.kind!==kind || typeof e.content!=="string" || e.content.length>160 ||
      !Number.isSafeInteger(e.created_at) || e.created_at>now+30 ||
      typeof e.id!=="string" || !hex64.test(e.id) ||
      typeof e.pubkey!=="string" || !hex64.test(e.pubkey) ||
      typeof e.sig!=="string" || !/^[a-f0-9]{128}$/.test(e.sig)) return;
  const [state,name]=JSON.parse(e.content);
  if (!valid(names,state,name)) return;
  const expected=payload(state,name,e.created_at);
  if (e.content!==expected.content || JSON.stringify(e.tags)!==JSON.stringify(expected.tags) ||
      e.created_at+(state==="request"?day:lease)<=now) return;
  const digest=hash(e);
  if (bytesToHex(digest)!==e.id || !schnorr.verify(hexToBytes(e.sig),digest,hexToBytes(e.pubkey))) return;
  return {state,name,pubkey:e.pubkey,created:e.created_at,id:e.id};
}

export function connectPool(names,onChange,options={}) {
  const Socket=options.WebSocket ?? WebSocket;
  const now=options.now ?? (()=>Math.floor(Date.now()/1000));
  const allowed=new Set(names.filter(n=>typeof n==="string" && /^[a-z0-9][a-z0-9_.-]{0,127}$/.test(n)));
  const secret=schnorr.utils.randomSecretKey();
  const pubkey=bytesToHex(schnorr.getPublicKey(secret));
  const requests=new Map(), reports=new Map(), pending=new Map(), confirmed=new Map();
  const slots=relays.map(url=>({url,failures:0}));
  let closed=false,notifyTimer,lastReport=0;

  function prune() {
    const t=now();
    let changed=false;
    for (const map of [requests,reports,confirmed]) {
      for (const [key,row] of map) {
        if (row.created+(row.state==="request"?day:lease)<=t) {
          map.delete(key);
          changed=true;
        }
      }
    }
    return changed;
  }
  function changed() {
    // Batch bursts of history into a single render.
    if (notifyTimer!=null || closed) return;
    notifyTimer=setTimeout(()=>{
      notifyTimer=null;
      prune();
      onChange({
        online:slots.filter(s=>s.online).length,ready:slots.filter(s=>s.ready).length,
        requests:[...requests.values()].map(({name,created})=>({name,created}))
          .sort((a,b)=>a.created-b.created || a.name.localeCompare(b.name)),
        reports:[...reports.values()].filter(e=>e.state!=="stopped")
          .map(({name,state,created,pubkey})=>({name,state,created,pubkey}))
      });
    },30);
  }
  const expiry=setInterval(()=>{ if (prune()) changed(); },5000);
  function accept(row) {
    const request=row.state==="request";
    const map=request?requests:reports, key=request?row.name:row.pubkey;
    const old=map.get(key);
    // Lower ID wins NIP-01 equal-time conflicts, independent of relay order.
    if (old && (old.created>row.created || (old.created===row.created && old.id<=row.id))) return;
    if (!request && !old && reports.size>=500 && key!==pubkey) return;
    map.set(key,row);
    changed();
  }

  function transmit(job,socket) {
    if (job.sent.has(socket)) return;
    job.sent.add(socket);
    try { socket.send(job.message); } catch { job.sent.delete(socket); }
  }
  function receive(slot,data) {
    if (typeof data!=="string" || data.length>2048) return;
    const frame=JSON.parse(data);
    if (!Array.isArray(frame)) return;
    const [type,id,value]=frame;
    if (type==="OK") {
      const job=pending.get(id);
      if (typeof value!=="boolean" || !job?.sent.has(slot.socket) || job.replies.has(slot)) return;
      job.replies.add(slot);
      if (value) {
        job.acks++;
        if (job.acks===1) {
          clearTimeout(job.timer);
          job.timer=setTimeout(job.finish,150);
        }
      }
      if (job.replies.size===slots.length) job.finish();
      return;
    }
    if (id!=="pool") return;
    if (type==="EOSE") {
      clearTimeout(slot.timer);
      slot.ready=true;
      slot.failures=0;
      changed();
    } else if (type==="CLOSED") {
      slot.socket.close();
    } else if (type==="EVENT" && value?.pubkey!==pubkey) {
      // Own events enter the local queue only through a matching positive OK.
      // Bound expensive signature checks, including on malicious relay input.
      const t=now();
      slot.budget=Math.min(500,slot.budget+Math.max(0,t-slot.refill)*5);
      slot.refill=t;
      if (slot.budget<1) return;
      slot.budget--;
      const row=parse(value,allowed,t);
      if (row) accept(row);
    }
  }

  function connect(slot) {
    let socket;
    function disconnect() {
      if (closed || slot.socket!==socket) return;
      slot.socket=null;
      slot.online=slot.ready=false;
      clearTimeout(slot.timer);
      socket?.close();
      const delay=Math.min(60000,(options.retryMs ?? 1000)*2**Math.min(6,slot.failures++));
      slot.timer=setTimeout(()=>connect(slot),delay+Math.random()*delay/4);
      changed();
    }
    try { socket=new Socket(slot.url); }
    catch { slot.socket=undefined; disconnect(); return; }
    slot.socket=socket;
    slot.timer=setTimeout(disconnect,12000);
    socket.onclose=socket.onerror=disconnect;
    socket.onopen=()=>{
      if (closed || slot.socket!==socket) return;
      slot.online=true;
      slot.refill=now();
      slot.budget=500;
      try {
        socket.send(JSON.stringify(["REQ","pool",{kinds:[kind],"#t":[topic],since:now()-day,limit:500}]));
      } catch { disconnect(); return; }
      for (const job of pending.values()) transmit(job,socket);
      changed();
    };
    socket.onmessage=event=>{
      if (closed || slot.socket!==socket) return;
      try { receive(slot,event.data); } catch { /* Ignore malformed envelopes. */ }
    };
  }

  function publish(state,name) {
    if (closed || !valid(allowed,state,name)) return Promise.reject(new Error("Invalid or closed pool operation."));
    const request=state==="request",key=request?name:"";
    const t=now(), prior=confirmed.get(key);
    const existing=[...pending.values()].find(job=>job.key===key);
    if (existing) {
      if (existing.row.state===state && existing.row.name===name) return existing.promise;
      // Prevent a stale volunteer operation from being retried on reconnect.
      existing.finish();
    } else if (prior && prior.state===state && prior.name===name &&
               t-prior.created<(request?day:30)) return Promise.resolve(prior.acks);
    const created=request?t:Math.max(t,lastReport+1);
    if (created>t+30 || (request && pending.size>=6)) {
      return Promise.reject(new Error("Too many updates. Try again shortly."));
    }
    if (!request) lastReport=created;
    const event={pubkey,...payload(state,name,created)};
    const digest=hash(event);
    event.id=bytesToHex(digest);
    event.sig=bytesToHex(schnorr.sign(digest,secret));
    const row={pubkey,name,state,created,id:event.id};
    const job={key,row,message:JSON.stringify(["EVENT",event]),sent:new Set(),replies:new Set(),acks:0};
    job.promise=new Promise((resolve,reject)=>{
      job.finish=()=>{
        if (!pending.delete(event.id)) return;
        clearTimeout(job.timer);
        if (!job.acks) {
          reject(new Error(closed?"Pool closed.":"No relay confirmed this update. Try again."));
          return;
        }
        confirmed.set(key,{...row,acks:job.acks});
        accept(row);
        resolve(job.acks);
      };
    });
    pending.set(event.id,job);
    job.timer=setTimeout(job.finish,options.timeoutMs ?? 8000);
    for (const slot of slots) if (slot.online) transmit(job,slot.socket);
    return job.promise;
  }
  function close() {
    if (closed) return;
    closed=true;
    clearTimeout(notifyTimer);
    clearInterval(expiry);
    for (const slot of slots) {
      clearTimeout(slot.timer);
      slot.socket?.close();
    }
    for (const job of pending.values()) job.finish();
    secret.fill(0);
  }
  slots.forEach(connect);
  changed();
  return {
    pubkey,request:name=>publish("request",name),
    report:(state,name="")=>state==="request"?Promise.reject(new Error("Invalid report.")):publish(state,name),
    close
  };
}
