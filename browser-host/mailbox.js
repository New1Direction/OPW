import { secp256k1 } from "@noble/curves/secp256k1.js";
import { hexToBytes } from "@noble/hashes/utils.js";
import { kind, sign, authentic, keyID } from "./proof.js";

const topic="repo-ing-rtc-v1",ttl=60;
const encode=s=>new TextEncoder().encode(s);
const asBytes=b64=>Uint8Array.from(atob(b64),c=>c.charCodeAt(0));

// Keep WebRTC addresses out of public relay logs. Only the addressed session
// can decrypt an offer/answer. Participant keys and timing remain public.
export function mailbox({secret,pubkey,now,broadcast}) {
  let listener=null;
  const seen=new Map();
  async function cipher(peer,from,to,created,iv) {
    const point=secp256k1.getSharedSecret(secret,hexToBytes("02"+peer)).subarray(1);
    const shared=await crypto.subtle.importKey("raw",point,"HKDF",false,["deriveKey"]);
    point.fill(0);
    const additionalData=encode(JSON.stringify([topic,from,to,created]));
    const key=await crypto.subtle.deriveKey({name:"HKDF",salt:iv,info:additionalData,hash:"SHA-256"},
      shared,{name:"AES-GCM",length:256},false,["encrypt","decrypt"]);
    return [{name:"AES-GCM",iv,additionalData},key];
  }
  function fields(to,created,content) {
    return {kind,created_at:created,content,tags:[["d",topic+":"+to],["t",topic],["p",to],
      ["expiration",String(created+ttl)]]};
  }
  function listen(socket) {
    if (listener) socket.send(JSON.stringify(["REQ","rtc",{kinds:[kind],"#t":[topic],
      "#p":[pubkey],since:now()-ttl,limit:10}]));
  }
  return {
    listen,
    onSignal(fn) {
      listener=fn;
      broadcast(fn?listen:s=>s.send(JSON.stringify(["CLOSE","rtc"])));
    },
    async sendSignal(peer,data) {
      if (!keyID(peer) || peer===pubkey) throw new Error("Invalid peer.");
      const iv=crypto.getRandomValues(new Uint8Array(12)),created=now();
      const plaintext=encode(JSON.stringify(data));
      if (plaintext.length>12000) throw new Error("Connection details too large.");
      const [params,key]=await cipher(peer,pubkey,peer,created,iv);
      const encrypted=await crypto.subtle.encrypt(params,key,plaintext);
      const content=btoa(String.fromCharCode(...iv,...new Uint8Array(encrypted)));
      const event=sign(secret,pubkey,fields(peer,created,content));
      const msg=JSON.stringify(["EVENT",event]);
      broadcast(s=>s.send(msg));
    },
    async receive(e) {
      if (!listener || !e || e.pubkey===pubkey || seen.has(e.id) ||
          typeof e.content!=="string" || e.content.length>16384 ||
          !Number.isSafeInteger(e.created_at) || e.created_at>now()+30 || e.created_at+ttl<=now() ||
          !authentic(e,fields(pubkey,e.created_at,e.content))) return;
      seen.set(e.id,true);
      if (seen.size>128) seen.delete(seen.keys().next().value);
      const body=asBytes(e.content);
      const [params,key]=await cipher(e.pubkey,e.pubkey,pubkey,e.created_at,body.subarray(0,12));
      const decoded=await crypto.subtle.decrypt(params,key,body.subarray(12));
      if (e.created_at+ttl>now()) listener?.(e.pubkey,JSON.parse(new TextDecoder().decode(decoded)));
    }
  };
}
