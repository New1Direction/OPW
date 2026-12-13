import { schnorr } from "@noble/curves/secp256k1.js";
import { bytesToHex } from "@noble/hashes/utils.js";
import { topic, kind, day, pilotName, sign, authentic, finishToken, receipt, withCounts } from "./proof.js";
import { mailbox } from "./mailbox.js";

const relays=["wss://relay.damus.io","wss://relay.primal.net","wss://nos.lol"];
const lease=300;

// NIP-01 addressable events. A key may request each public build once and
// replace its one current volunteer report. "stopped" is a short tombstone.
function payload(state,name,created,checkable=false,pilot=false) {
  const request=state==="request";
  const address=topic+(request?":request:"+name:":host");
  // A distinct signed capability keeps generic sharing separate from
  // permission to run the YOLOS Tiny automated retrieval test.
  const content=[state,name];
  if (checkable) content.push(pilot?"rtc1-pilot":"rtc1");
  return {
    kind,created_at:created,content:JSON.stringify(content),
    tags:[["d",address],["t",topic],["expiration",String(created+(request?day:lease))]]
  };
}
function valid(names,state,name) {
  if (state==="waiting" || state==="stopped") return name==="";
  return ["request","copying","verified","sharing"].includes(state) && names.has(name);
}

// Relay data is untrusted. The only payload a client may act on is a
// canonical operation over a locally approved model identifier.
function parse(e,names,items,now) {
  if (typeof e?.content!=="string" || e.content.length>800 ||
      !Number.isSafeInteger(e.created_at) || e.created_at>now+30 || e.created_at+day<=now) return;
  const [state,name,host,,,nonce,bytes,blocks,sig,run]=JSON.parse(e.content);
  if (state==="checked") {
    const result={bytes,blocks,token:JSON.stringify([e.created_at,sig])};
    const {fields,row}=receipt(items.get(name),host,e.pubkey,nonce,result,now,run);
    if (authentic(e,fields)) return {...row,id:e.id};
    return;
  }
  if (!valid(names,state,name) || e.created_at+(state==="request"?day:lease)<=now) return;
  const pilot=host==="rtc1-pilot" && name===pilotName;
  const checkable=(host==="rtc1" || pilot) && (state==="verified" || state==="sharing");
  if (!authentic(e,payload(state,name,e.created_at,checkable,pilot))) return;
  return {state,name,pubkey:e.pubkey,created:e.created_at,id:e.id,checkable,pilot};
}

export function connectPool(names,onChange,options={}) {
  const Socket=options.WebSocket ?? WebSocket;
  const now=options.now ?? (()=>Math.floor(Date.now()/1000));
  const allowed=new Set(names.filter(n=>typeof n==="string" && /^[a-z0-9][a-z0-9_.-]{0,127}$/.test(n)));
  const items=withCounts((options.catalog || []).filter(e=>allowed.has(e.name) && e.conditional===false));
  const checks=new Map();
  const secret=schnorr.utils.randomSecretKey();
  const pubkey=bytesToHex(schnorr.getPublicKey(secret));
  const requests=new Map(), reports=new Map(), pending=new Map(), confirmed=new Map();
  const slots=relays.map(url=>({url,failures:0}));
  let closed=false,notifyTimer,lastReport=0;

  const mail=mailbox({secret,pubkey,now,broadcast(fn) {
    if (closed) return;
    for (const slot of slots) if (slot.online) {
      try { fn(slot.socket); } catch { /* Other relays can still carry the handshake. */ }
    }
  }});
  function active(name,host,pilot=false) {
    const r=reports.get(host);
    return !closed && !!r && r.name===name && r.checkable && (!pilot || r.pilot) && r.created+lease>now();
  }
  function current(row) {
    return row && row.created+day>now() && active(row.name,row.host,row.run!==undefined);
  }
  function readReceipt(name,host) {
    const row=checks.get(name+":"+host);
    return current(row)?{...row}:undefined;
  }
  function prune() {
    const t=now();
    let changed=false;
    for (const map of [requests,reports,confirmed,checks]) {
      for (const [key,row] of map) {
        if (row.created+(row.state==="request" || row.state==="checked"?day:lease)<=t) {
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
        ...(items.size?{receipts:[...checks.values()].filter(current).map(r=>({...r}))}:{}),
        requests:[...requests.values()].map(({name,created})=>({name,created}))
          .sort((a,b)=>a.created-b.created || a.name.localeCompare(b.name)),
        reports:[...reports.values()].filter(e=>e.state!=="stopped")
          .map(({name,state,created,pubkey,checkable,pilot})=>({name,state,created,pubkey,
            ...(checkable?{checkable}:{}),...(pilot?{pilot}:{})}))
      });
    },30);
  }
  const expiry=setInterval(()=>{ if (prune()) changed(); },5000);
  function accept(row) {
    if (row.state==="checked") {
      const key=row.name+":"+row.host,old=checks.get(key);
      if (old && (old.created>row.created || (old.created===row.created && old.id<=row.id))) return;
      if (!old && checks.size>=1000) return;
      checks.set(key,row);
      changed();
      return;
    }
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
    if (typeof data!=="string" || data.length>19000) return;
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
    if (id==="rtc" && type==="EVENT") {
      const t=now();
      slot.rtc=Math.min(12,slot.rtc+Math.max(0,t-slot.rtcTime));
      slot.rtcTime=t;
      if (slot.rtc>=1) { slot.rtc--; mail.receive(value).catch(()=>{}); }
      return;
    }
    if (id!=="pool" || data.length>2048) return;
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
      const row=parse(value,allowed,items,t);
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
      slot.rtcTime=now();
      slot.rtc=12;
      slot.budget=500;
      try {
        socket.send(JSON.stringify(["REQ","pool",{kinds:[kind],"#t":[topic],since:now()-day,limit:500}]));
        mail.listen(socket);
      } catch { disconnect(); return; }
      for (const job of pending.values()) transmit(job,socket);
      changed();
    };
    socket.onmessage=event=>{
      if (closed || slot.socket!==socket) return;
      try { receive(slot,event.data); } catch { /* Ignore malformed envelopes. */ }
    };
  }

  function publish(state,name,checkable=false,pilot=false) {
    if (closed || !valid(allowed,state,name)) return Promise.reject(new Error("Invalid or closed pool operation."));
    const request=state==="request",key=request?name:"";
    const t=now(), prior=confirmed.get(key);
    const existing=[...pending.values()].find(job=>job.key===key);
    const same=row=>row.state===state && row.name===name && row.checkable===checkable && row.pilot===pilot;
    if (existing) {
      if (same(existing.row)) return existing.promise;
      // Prevent a stale volunteer operation from being retried on reconnect.
      existing.finish();
    } else if (prior && same(prior) && t-prior.created<(request?day:30)) return Promise.resolve(prior.acks);
    const created=request?t:Math.max(t,lastReport+1);
    if (created>t+30 || (request && pending.size>=6)) {
      return Promise.reject(new Error("Too many updates. Try again shortly."));
    }
    if (!request) lastReport=created;
    return submit(key,payload(state,name,created,checkable,pilot),{pubkey,name,state,created,checkable,pilot});
  }

  function submit(key,fields,data) {
    const event=sign(secret,pubkey,fields);
    if (pending.has(event.id)) return pending.get(event.id).promise;
    const row={...data,id:event.id};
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
    report(state,name="",canCheck=false,pilot=false) {
      if (state==="request") return Promise.reject(new Error("Invalid report."));
      const checkable=!!canCheck && items.has(name) && ["verified","sharing"].includes(state);
      return publish(state,name,checkable,checkable && canCheck===true && pilot===true && name===pilotName);
    },
    onSignal:mail.onSignal,
    sendSignal:mail.sendSignal,
    active,
    receipt:readReceipt,
    finish(name,verifier,nonce,result) {
      if (closed || !active(name,pubkey)) throw new Error("Host session expired.");
      return finishToken(secret,items.get(name),pubkey,verifier,nonce,result,now());
    },
    async record(name,host,nonce,result,run) {
      if (!active(name,host,run!==undefined)) throw new Error("Host session expired or missing opt-in.");
      const {fields,row}=receipt(items.get(name),host,pubkey,nonce,result,now(),run);
      if (row.created<now()-90 || pending.size>=6) throw new Error("Transfer expired or busy.");
      return submit("check:"+host,fields,row);
    },
    close
  };
}
