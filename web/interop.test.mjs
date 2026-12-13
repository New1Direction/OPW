import test from "node:test";
import assert from "node:assert/strict";
import {readFile,mkdtemp,rm} from "node:fs/promises";
import {execFileSync} from "node:child_process";
import {tmpdir} from "node:os";
import {join} from "node:path";
import {fromBinary,fromJson} from "@bufbuild/protobuf";
import {build} from "esbuild";
import {Aes128Gcm,CipherSuite,DhkemX25519HkdfSha256,HkdfSha256} from "@hpke/core";

async function browserVector() {
 const dir=await mkdtemp(join(tmpdir(),"opw-vector-"));
 try {
  execFileSync("go",["test","-count=1","-run","^TestBrowserVector$","./protocol"],
    {env:{...process.env,WEIGHTLINK_TEST_VECTOR_DIR:dir}});
  return JSON.parse(await readFile(join(dir,"vector.json"),"utf8"));
 } finally {
  await rm(dir,{recursive:true,force:true});
 }
}
const v=await browserVector();
const {outputFiles}=await build({stdin:{contents:'export * from "./web/network.ts";export * from "./web/gen/weightlink/v2/network_pb.ts"',resolveDir:process.cwd()},write:false,format:"esm",platform:"browser",bundle:true,external:["node:crypto"]});
const mod=await import("data:text/javascript;base64,"+Buffer.from(outputFiles[0].contents).toString("base64"));
const r=fromJson(mod.RegistrationSchema,v.registration);
const q=fromJson(mod.QuerySchema,v.query);
const chunks=()=>v.chunks.map(x=>fromJson(mod.ChunkSchema,x));
const raw=s=>Uint8Array.from(Buffer.from(s,"base64url"));
const verifyStream=(c=chunks(),cb)=>mod.receive(r,q,raw(v.response_key).buffer,c,v.chat.max_tokens,cb,()=>v.now);
function frame(...args){
 return Buffer.concat(args.flatMap(s=>{const b=Buffer.from(s),l=Buffer.alloc(4);l.writeUInt32BE(b.length);return [l,b]}))
}
const suite=new CipherSuite({kem:new DhkemX25519HkdfSha256(),kdf:new HkdfSha256(),aead:new Aes128Gcm()});
async function readQuery(req,expected=v.chat){
 const secret=await suite.kem.deserializePrivateKey(raw(v.provider_private));
 const info=frame("weightlink/2/query",req.id,req.provider,req.encryptionKey,req.model,req.registrationSignature);
 const receiver=await suite.createRecipientContext({recipientKey:secret,enc:req.encapsulated,info});
 const data=await receiver.open(req.ciphertext);
 assert.deepEqual(JSON.parse(Buffer.from(data).toString()),expected);
 return receiver.export(Buffer.from("weightlink/2/response"),16);
}
test("browser verifies Go registration including uint64 sequence, prices, flags and model",async()=>{
 assert.ok(r.sequence>2n**53n);
 await mod.listing(r,3,v.now);
 for(const patch of [{inputPrice:0n},{name:"Fake"},{sequence:r.sequence-1n},{simulation:false},{model:"other"}])
  await assert.rejects(mod.listing({...r,...patch},1,v.now));
 await assert.rejects(mod.listing(r,3,v.now+350));
});
test("WebCrypto opens the Go HPKE ciphertext and checks each ordered chunk",async()=>{
 const key=await readQuery(q);
 assert.equal(Buffer.from(key).toString("base64url"),v.response_key);
 let last="";
 const out=await verifyStream(chunks(),text=>{last=text});
 assert.equal(out.content,v.answer.content);
 assert.deepEqual(out.usage,v.answer.usage);
 assert.equal(last,out.content);
 assert.ok(out.receipt.simulation);
});
test("new client key, request identifier and exporter secret for every call",async()=>{
 const one=await mod.seal(r,Buffer.from(JSON.stringify(v.chat)),v.now);
 const two=await mod.seal(r,Buffer.from(JSON.stringify(v.chat)),v.now);
 assert.notEqual(one.query.id,two.query.id);
 assert.notDeepEqual(one.query.encapsulated,two.query.encapsulated);
 assert.notDeepEqual(one.responseSecret,two.responseSecret);
 assert.deepEqual(one.responseSecret,await readQuery(one.query));
});
test("sealing requires an unexpired signed registration and snapshots the verified fields",async()=>{
 const clear=Buffer.from(JSON.stringify(v.chat));
 await assert.rejects(mod.seal({...r,encryptionKey:r.weightsSha256},clear,v.now));
 await assert.rejects(mod.seal(r,clear,Number(r.expires)));
 const pending={...r},call=mod.seal(pending,clear,v.now);
 pending.encryptionKey=r.weightsSha256;
 const sealed=await call;
 assert.equal(sealed.query.encryptionKey,r.encryptionKey);
 assert.deepEqual(sealed.responseSecret,await readQuery(sealed.query));
 await assert.rejects(mod.receive({...r,signature:"changed"},q,raw(v.response_key).buffer,chunks(),16,undefined,()=>v.now));
});
test("browser sends only a sealed Connect request for the exact signed selection",async(t)=>{
 mod.setInstance(q.id);
 assert.throws(()=>mod.setInstance("AAAAAAAAAAAAAAAAAAAAAA"));
 const prompt="BROWSER_PROMPT_b7e785a435d5";
 const messages=[{role:"user",content:prompt}];
 const selected=await mod.listing(r,1,v.now);
 const ask=o=>mod.ask(o,messages,16,new AbortController().signal);
 t.mock.method(Date,"now",()=>v.now*1000);
 const oldLocation=Object.getOwnPropertyDescriptor(globalThis,"location");
 Object.defineProperty(globalThis,"location",{value:{origin:"http://127.0.0.1"},configurable:true});
 t.after(()=>{if(oldLocation)Object.defineProperty(globalThis,"location",oldLocation);else delete globalThis.location});
 const requests=[];
 t.mock.method(globalThis,"fetch",async(url,init)=>{
  requests.push(new Request(url,init));
  return new Response(null,{status:503});
 });
 for(const patch of [{id:r.encryptionKey},{model:"other"},{encryption_key:r.weightsSha256},{name:"changed"}]){
  await assert.rejects(ask({...selected,...patch}),/Provider selection changed/);
 }
 assert.equal(requests.length,0);
 await assert.rejects(ask(selected)); // Unavailable relay, no retry.
 assert.equal(requests.length,1);assert.equal(requests[0].headers.get("X-Weightlink-Instance"),q.id);
 const [request]=requests;
 assert.equal(request.credentials,"omit");
 assert.equal(request.redirect,"error");
 assert.equal(request.url,"http://127.0.0.1/weightlink.v2.NetworkService/Generate");
 assert.ok(!JSON.stringify([...request.headers]).includes(prompt));
 const body=Buffer.from(await request.arrayBuffer());
 assert.equal(body[0],0);
 assert.equal(body.readUInt32BE(1),body.length-5);
 assert.ok(!body.includes(prompt));
 const req=fromBinary(mod.QuerySchema,body.subarray(5));
 assert.equal(req.provider,r.provider);
 assert.equal(req.registrationSignature,r.signature);
 await readQuery(req,{messages,max_tokens:16});
});
test("small-order provider and verifier keys are rejected before signature verification",async(t)=>{
 const key=Buffer.alloc(32);key[0]=1;
 const weak=key.toString("base64url");
 await assert.rejects(mod.listing({...r,provider:weak},1,v.now),/Invalid signing key/);
 const offer={...await mod.listing(r,1,v.now),registration:{...r,simulation:false}};
 const policy={authority:weak,image_sha256:r.weightsSha256,weights_sha256:r.weightsSha256};
 const from=Math.floor(Date.now()/1000);
 const lookup=t.mock.method(globalThis,"fetch",async()=>Response.json({provider:r.provider,model:r.model,
   encryption_key:r.encryptionKey,evidence_sha256:r.weightsSha256,...policy,from,until:from+60,signature:r.signature}));
 await assert.rejects(mod.checkApproval({...offer,encryption_key:r.weightsSha256},policy),/No valid approval/);
 assert.equal(lookup.mock.callCount(),0);
 await assert.rejects(mod.checkApproval(offer,policy),/Invalid signing key/);
});
test("incomplete, replayed, reordered and corrupted responses never complete",async()=>{
 for(const edit of [
   a=>a.pop(),a=>a.reverse(),a=>a.unshift(a[0]),a=>a[0].ciphertext[1]^=1,
   a=>a.at(-1).receipt.promptTokens++,a=>a.at(-1).receipt.simulation=false,
   a=>a.at(-1).receipt.signature="a".repeat(86),a=>a.push(a[0])]){
    const data=chunks();edit(data);await assert.rejects(verifyStream(data))
 }
});
