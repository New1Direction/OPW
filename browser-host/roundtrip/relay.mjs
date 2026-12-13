// Loopback-only NIP-01 subset for the browser integration test. The clients
// still validate application payloads, decrypt signaling and verify receipts.
import { WebSocket, WebSocketServer } from "ws";
import { authentic, day, keyID, kind, topic } from "../proof.js";

const rtc="repo-ing-rtc-v1";
const loopback=new Set(["127.0.0.1","::1"]);
const maxEvents=256;

function validate(e,now) {
  if (!e || Object.keys(e).length!==7 || e.kind!==kind ||
      typeof e.content!=="string" || !Number.isSafeInteger(e.created_at) ||
      e.created_at>now+30 || e.created_at+day<=now || !Array.isArray(e.tags)) return;
  const address=e.tags[0]?.[1],channel=e.tags[1]?.[1];
  if (typeof address!=="string" || address.length>256) return;
  const tags=[["d",address],["t",channel]];
  let ttl;
  if (channel===topic) {
    if (e.content.length>800) return;
    if (address===topic+":host") ttl=300;
    else if (address.startsWith(topic+":request:") || address.startsWith(topic+":check:")) ttl=day;
    else return;
  } else if (channel===rtc) {
    const to=e.tags[2]?.[1];
    if (!keyID(to) || address!==rtc+":"+to || e.content.length>16384 ||
        !/^[a-zA-Z0-9+/]+={0,2}$/.test(e.content)) return;
    tags.push(["p",to]);
    ttl=60;
  } else return;
  const expires=e.created_at+ttl;
  tags.push(["expiration",String(expires)]);
  if (expires>now && authentic(e,{kind,tags,content:e.content}))
    return {key:e.pubkey+":"+address,expires};
}

// Only the two single-filter subscriptions from pool-wire and mailbox are needed.
function filter(f) {
  const list=(v,test)=>Array.isArray(v) && v.length>0 && v.length<=8 && v.every(test);
  if (!f || Object.keys(f).some(k=>!["kinds","#t","#p","since","limit"].includes(k)) ||
      !list(f.kinds,Number.isSafeInteger) || !list(f["#t"],v=>v===topic || v===rtc) ||
      (f["#p"]!==undefined && !list(f["#p"],keyID)) ||
      (f.since!==undefined && !Number.isSafeInteger(f.since)) ||
      (f.limit!==undefined && (!Number.isSafeInteger(f.limit) || f.limit<0))) return;
  return e=>f.kinds.includes(e.kind) && e.created_at>=(f.since??0) &&
    f["#t"].includes(e.tags[1][1]) && (!f["#p"] ||
      (e.tags[2][0]==="p" && f["#p"].includes(e.tags[2][1])));
}

function send(ws,...frame) {
  if (ws.readyState!==WebSocket.OPEN) return;
  if (ws.bufferedAmount>512*1024) return ws.terminate();
  ws.send(JSON.stringify(frame));
}

// Newest first. At equal timestamps NIP-01 retains the lowest event ID.
const compare=(a,b)=>b.created_at-a.created_at || (a.id<b.id?-1:a.id>b.id?1:0);

export function attachRelay(server,allowedOrigin) {
  if (!loopback.has(server.address()?.address) || !allowedOrigin || typeof allowedOrigin!=="string")
    throw new Error("Expected a listening loopback server and explicit origin.");
  const wss=new WebSocketServer({noServer:true,perMessageDeflate:false,maxPayload:19000});
  const rooms=Array.from({length:3},()=>({current:new Map(),clients:new Map(),accepted:new Set()}));
  // Test evidence only. The three replay stores never read each other's data.
  const history=new Map();

  function route({current,clients,accepted},ws,subscriptions,frame) {
    if (!Array.isArray(frame)) return;
    const [type,id,f]=frame,now=Math.floor(Date.now()/1000);
    for (const [key,row] of current) if (row.expires<=now) current.delete(key);
    if (type==="EVENT") {
      const e=id, meta=validate(e,now);
      if (!meta) return send(ws,"OK",keyID(e?.id)?e.id:"",false,"invalid: event");
      const old=current.get(meta.key)?.event;
      if (old?.id===e.id) return send(ws,"OK",e.id,true,"duplicate: already stored");
      if (old && compare(old,e)<0) return send(ws,"OK",e.id,false,"invalid: superseded");
      if (!accepted.has(e.id) && accepted.size>=maxEvents)
        return send(ws,"OK",e.id,false,"restricted: event limit");
      current.set(meta.key,{event:e,expires:meta.expires});
      accepted.add(e.id);
      history.set(e.id,e);
      send(ws,"OK",e.id,true,"");
      for (const [client,subs] of clients) {
        for (const [name,matches] of subs) if (matches(e)) send(client,"EVENT",name,e);
      }
    } else if (typeof id==="string" && id.length>0 && id.length<=64) {
      if (type==="CLOSE") return subscriptions.delete(id);
      if (type!=="REQ") return;
      subscriptions.delete(id);
      const matches=frame.length===3 && filter(f);
      if (!matches || subscriptions.size>=8) return send(ws,"CLOSED",id,"invalid: subscription");
      subscriptions.set(id,matches);
      const rows=Array.from(current.values(),row=>row.event).filter(matches).sort(compare);
      for (const e of rows.slice(0,f.limit??maxEvents)) send(ws,"EVENT",id,e);
      send(ws,"EOSE",id);
    }
  }

  function upgrade(req,socket,head) {
    const match=/^\/relay\/([012])$/.exec(req.url);
    if (!match || req.headers.origin!==allowedOrigin || !loopback.has(socket.remoteAddress) ||
        wss.clients.size>=32) return socket.destroy();
    const room=rooms[Number(match[1])];
    wss.handleUpgrade(req,socket,head,ws=>{
      const subscriptions=new Map();
      room.clients.set(ws,subscriptions);
      ws.on("close",()=>room.clients.delete(ws));
      ws.on("error",()=>ws.terminate());
      ws.on("message",(data,binary)=>{
        if (binary) return ws.close(1003);
        try { route(room,ws,subscriptions,JSON.parse(data.toString())); }
        catch { send(ws,"NOTICE","invalid: message"); }
      });
    });
  }
  server.on("upgrade",upgrade);
  return {
    events:()=>structuredClone([...history.values()]),
    close() {
      server.off("upgrade",upgrade);
      for (const ws of wss.clients) ws.terminate();
      wss.close();
      for (const room of rooms) room.current.clear();
    }
  };
}
