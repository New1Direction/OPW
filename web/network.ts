import {createClient} from "@connectrpc/connect";
import {createConnectTransport} from "@connectrpc/connect-web";
import {create} from "@bufbuild/protobuf";
import {Aes128Gcm,CipherSuite,DhkemX25519HkdfSha256,HkdfSha256} from "@hpke/core";
import {NetworkService,QuerySchema,type Query,type Registration,type Chunk} from "./gen/weightlink/v2/network_pb";

const version="weightlink/2", enc=new TextEncoder();
const bytes=(s:string)=>enc.encode(s);
const bit=(v:boolean)=>v?"1":"0";
const now=()=>Math.floor(Date.now()/1000);
const validLabel=(s:string,n:number)=>!!s&&s.trim()===s&&bytes(s).length<=n&&!/[^\p{L}\p{M}\p{N}\p{P}\p{S} ]/u.test(s);
const fail=():never=>{throw Error("Invalid or incomplete v2 response. No signed completion was accepted.")};
const suite=new CipherSuite({kem:new DhkemX25519HkdfSha256(),kdf:new HkdfSha256(),aead:new Aes128Gcm()});
let instance="";
export function setInstance(id:string){
 decode(id,16);
 if(instance&&instance!==id)throw Error("Gateway changed. Reload this tab.");
 instance=id;
}
function boundHeaders(init?:HeadersInit){
 if(!instance)throw Error("Missing gateway session. Reload this tab.");
 const h=new Headers(init);h.set("X-Weightlink-Instance",instance);return h;
}
function rpc(){
 return createClient(NetworkService,createConnectTransport({baseUrl:location.origin,useBinaryFormat:true,
  fetch:(input,init)=>fetch(input,{...init,headers:boundHeaders(init?.headers),credentials:"omit",redirect:"error",cache:"no-store"})}));
}
function frame(...fields:string[]){
 const data=fields.map(bytes),buf=new Uint8Array(data.reduce((n,v)=>n+4+v.length,0)),view=new DataView(buf.buffer);
 let off=0;for(const v of data){view.setUint32(off,v.length);buf.set(v,off+4);off+=4+v.length}
 return buf;
}
function b64(a:Uint8Array){
 let raw="";for(let i=0;i<a.length;i+=8192)raw+=String.fromCharCode(...a.subarray(i,i+8192));
 return btoa(raw).replaceAll("+","-").replaceAll("/","_").replaceAll("=","");
}
function decode(s:string,size:number){
 if(typeof s!=="string"||s.length!==Math.ceil(size*4/3)||!/^[\w-]+$/.test(s))fail();
 const a=Uint8Array.from(atob(s.replaceAll("-","+").replaceAll("_","/")),c=>c.charCodeAt(0));
 if(a.length!==size||b64(a)!==s)fail();
 return a;
}
const digest=async (...fields:string[])=>b64(new Uint8Array(await crypto.subtle.digest("SHA-256",frame(...fields))));
// Match protocol.ValidSigningKey for both provider and authority keys.
// Ignore the x sign when rejecting small-order points and y >= 2^255-19.
const weakY=new Set([
 "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA","AQAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
 "JuiVj8KyJ7BFw_SJ8u-Y8NXfrAXTxjM5sTgCiG1T_AU","xxdqcD1N2E-6PAt2DRBnDyogU_osOczGTsf9d5KsA3o",
]);
async function verify(pk:string,sig:string,...fields:string[]){
 const publicKey=decode(pk,32),y=publicKey.slice();
 y[31]&=127;
 if(weakY.has(b64(y))||(y[31]===127&&y[0]>=236&&y.subarray(1,31).every(b=>b===255)))throw Error("Invalid signing key.");
 const key=await crypto.subtle.importKey("raw",publicKey,"Ed25519",false,["verify"]);
 if(!await crypto.subtle.verify("Ed25519",key,decode(sig,64),frame(...fields)))throw Error("Invalid signature.");
}
type Policy={authority:string,image_sha256:string,weights_sha256:string}
type Offer={id:string,name:string,model:string,encryption_key:string,registration:Registration,available:number}
export async function listing(r:Registration,available:number,t=now()):Promise<Offer>{
 r={...r}; // Snapshot the scalar fields across asynchronous verification.
 if(r.$unknown?.length||!validLabel(r.name,96)||!validLabel(r.model,256)||r.contextTokens<1||r.contextTokens>16777216||
    r.concurrency<1||r.concurrency>128||available<0||available>r.concurrency||r.inputPrice>1000000000000n||r.outputPrice>1000000000000n||
    r.sequence<1n||r.sequence>9223372036854775807n||r.expires<=BigInt(t)||r.expires>BigInt(t+330))throw Error("Invalid or expired provider.");
 decode(r.encryptionKey,32);decode(r.weightsSha256,32);
 await verify(r.provider,r.signature,version+"/register",r.provider,r.name,r.encryptionKey,r.model,r.weightsSha256,
 String(r.contextTokens),String(r.concurrency),String(r.inputPrice),String(r.outputPrice),String(r.sequence),String(r.expires),bit(r.simulation));
 return {id:r.provider,name:r.name,model:r.model,encryption_key:r.encryptionKey,registration:r,available};
}
export async function discover(){
 if(!crypto?.subtle)throw Error("Open the installed client on loopback.");
 const {listings}=await rpc().list({},{timeoutMs:11000});
 if(listings.length>4096)throw Error("Oversized directory.");
 const checked=await Promise.allSettled(listings.filter(l=>l.available>0).map(l=>listing(l.registration!,l.available)));
 return checked.flatMap(x=>x.status==="fulfilled"?[x.value]:[]);
}
export async function checkApproval(offer:Offer,policy:Policy,finished?:number,signal?:AbortSignal){
 const {id,model,encryption_key,registration:r}=offer;
 const deny=()=>Error("No valid approval for this provider session.");
 if(!r||id!==r.provider||model!==r.model||encryption_key!==r.encryptionKey||
    r.simulation||r.weightsSha256!==policy.weights_sha256||id===policy.authority)throw deny();
 const q=new URLSearchParams({provider:id,encryption_key,model});
 if(finished!==undefined)q.set("finished",String(finished));
 const timeout=AbortSignal.timeout(8000);
 const res=await fetch("/v2/approval?"+q,{headers:boundHeaders(),signal:signal?AbortSignal.any([signal,timeout]):timeout,cache:"no-store",credentials:"omit",redirect:"error"});
 if(!res.ok)throw deny();
 const g=await res.json();
 const {authority,image_sha256,weights_sha256}=policy;
 if(g.provider!==id||g.model!==model||g.encryption_key!==encryption_key||g.weights_sha256!==weights_sha256||g.image_sha256!==image_sha256||
    !Number.isSafeInteger(g.from)||!Number.isSafeInteger(g.until)||g.from<1||g.until-g.from>600||
    (finished!==undefined&&(g.from>finished||g.until<=finished)))throw deny();
 decode(g.evidence_sha256,32);
 await verify(authority,g.signature,version+"/cpu-gpu-approval",id,encryption_key,model,image_sha256,weights_sha256,g.evidence_sha256,String(g.from),String(g.until));
 if(g.from>now()||g.until<=now())throw deny();
 return g;
}
export async function seal(r:Registration,clear:Uint8Array,t=now()){
 if(!clear.length||clear.length>320*1024)throw Error("Invalid query size.");
 r=(await listing(r,0,t)).registration;
 const id=b64(crypto.getRandomValues(new Uint8Array(16)));
 const info=frame(version+"/query",id,r.provider,r.encryptionKey,r.model,r.signature);
 const publicKey=await suite.kem.deserializePublicKey(decode(r.encryptionKey,32));
 const hpke=await suite.createSenderContext({recipientPublicKey:publicKey,info});
 const ciphertext=new Uint8Array(await hpke.seal(clear));
 const query=create(QuerySchema,{id,provider:r.provider,encryptionKey:r.encryptionKey,model:r.model,registrationSignature:r.signature,encapsulated:new Uint8Array(hpke.enc),ciphertext});
 const responseSecret=await hpke.export(bytes(version+"/response"),16);
 return {query,responseSecret};
}
// Each frame authenticates the index, final flag and full preceding chain.
// A signed final record, content comparison and clean EOF are all required.
export async function receive(r:Registration,q:Query,secret:ArrayBuffer,stream:AsyncIterable<Chunk>,limit:number,update?:(s:string)=>void,clock=now){
 if(q.provider!==r.provider||q.model!==r.model||q.encryptionKey!==r.encryptionKey||q.registrationSignature!==r.signature||
    !Number.isInteger(limit)||limit<1||limit>4096||limit>=r.contextTokens)fail();
 const input=await digest(version+"/input",q.id,q.provider,q.encryptionKey,q.model,q.registrationSignature,b64(q.encapsulated),b64(q.ciphertext));
 const key=await crypto.subtle.importKey("raw",secret,"AES-GCM",false,["decrypt"]);
 new Uint8Array(secret).fill(0);
 let prev=input,idx=0,content="",size=0;
 let answer;
 for await(const c of stream){
  if(answer||c.$unknown?.length||c.id!==q.id||c.index!==idx||c.final!==!!c.receipt||idx>8192)fail();
  const data=new Uint8Array(c.ciphertext),n=data.length-28;
  if(n<1||n>608*1024||(!c.final&&((size+=n)>98304||idx===8192)))fail();
  const additionalData=frame(version+"/chunk",q.id,String(idx),bit(c.final),prev);
  const plain=await crypto.subtle.decrypt({name:"AES-GCM",iv:data.subarray(0,12),additionalData},key,data.subarray(12));
  const text=new TextDecoder("utf-8",{fatal:true,ignoreBOM:true}).decode(plain);
  prev=await digest(version+"/output",prev,String(idx++),bit(c.final),b64(data));
  if(!c.final){content+=text;update?.(content);continue}
  const a=JSON.parse(text),rc=c.receipt!,u=a.usage,t=Number(rc.finished);
  if(!u||a.error||a.tool_calls||a.function_call||typeof a.content!=="string"||!a.content||bytes(a.content).length>98304||
    (idx>1&&content!==a.content)||!["length","stop"].includes(a.finish_reason)||rc.$unknown?.length||
    rc.id!==q.id||rc.provider!==r.provider||rc.encryptionKey!==r.encryptionKey||rc.model!==r.model||
    rc.simulation!==r.simulation||rc.inputHash!==input||rc.outputHash!==prev||t<clock()-60||t>clock()+30||
    rc.promptTokens+rc.completionTokens>r.contextTokens||rc.promptTokens<1||rc.promptTokens>131072||rc.completionTokens<1||rc.completionTokens>limit||rc.cachedTokens>rc.promptTokens||
    u.prompt_tokens!==rc.promptTokens||u.completion_tokens!==rc.completionTokens||u.cached_tokens!==rc.cachedTokens)fail();
  await verify(r.provider,rc.signature,version+"/receipt",q.id,r.provider,r.encryptionKey,r.model,input,prev,String(t),
   String(rc.promptTokens),String(rc.completionTokens),String(rc.cachedTokens),bit(rc.simulation));
  const usage={prompt_tokens:rc.promptTokens,completion_tokens:rc.completionTokens,cached_tokens:rc.cachedTokens};
  const receipt={id:q.id,provider:r.provider,encryption_key:r.encryptionKey,model:r.model,input_hash:input,output_hash:prev,finished:t,...usage,simulation:r.simulation,signature:rc.signature};
  answer={content:a.content as string,usage,receipt};
 }
 if(!answer)return fail();
 return answer;
}
type TextMessage={role:string,content:string}
type Options={temperature?:number,top_p?:number,policy?:Policy,update?:(s:string)=>void}
export async function ask(o:Offer,messages:TextMessage[],max_tokens:number,signal:AbortSignal,options:Options={}){
 const {id,name,model,encryption_key}=o,policy=options.policy?{...options.policy}:undefined;
 o=await listing(o.registration,o.available);
 if(id!==o.id||model!==o.model||name!==o.name||encryption_key!==o.encryption_key)throw Error("Provider selection changed.");
 const r=o.registration;
 if(!Number.isInteger(max_tokens)||max_tokens<1||max_tokens>4096||!messages.length||messages.length>64||
    messages.reduce((n,m)=>n+bytes(m.content).length,0)>49152||max_tokens>=r.contextTokens)throw Error("The request exceeds this provider’s limits.");
 if(policy)await checkApproval(o,policy,undefined,signal);
 const data=bytes(JSON.stringify({messages,max_tokens,temperature:options.temperature??undefined,top_p:options.top_p??undefined}));
 if(data.length>320*1024)throw Error("Message is too large.");
 const {query,responseSecret}=await seal(r,data).finally(()=>data.fill(0));
 // Start Connect only once receive is consuming the stream. A fast failure
 // must not reject unattended during the asynchronous hash and key import.
 async function* parts(){yield* rpc().generate(query,{signal,timeoutMs:250000})}
 // Under policy, withhold even provisional text until the grant is checked again.
 const done=await receive(r,query,responseSecret,parts(),max_tokens,policy?undefined:options.update);
 const approval=policy?await checkApproval(o,policy,done.receipt.finished,signal):undefined;
 signal.throwIfAborted();
 return {...done,approval};
}
