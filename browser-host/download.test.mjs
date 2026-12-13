import assert from "node:assert/strict";
import { test } from "node:test";
import { readFileSync } from "node:fs";
import { verifyDownload, verifyFile } from "./download.js";
import { folder, weight, hash, payload } from "./fixture.mjs";

const file={bytes:payload.length,sha256:hash(payload)};
const revision="a".repeat(40);
const url="https://huggingface.co/example/model/resolve/"+revision+"/weights.gguf?download=true";
const filebase="https://ipfs.filebase.io/ipfs/"+weight.cid+"?download=true&filename=fixture.bin";
const gateway="https://ipfs.6529.io/ipfs/"+folder+"/fixture.bin?download=true";

function sink() {
  const events=[];
  return {
    events,
    async write(bytes) { events.push(bytes.length); },
    async close() { events.push("commit"); },
    async abort() { events.push("abort"); }
  };
}
function redirected(target) {
  return Object.defineProperties(new Response(payload),{redirected:{value:true},url:{value:target}});
}

test("hash decoded chunks, await each staged write, and commit only a matching file",async()=>{
  const writer=sink(),progress=[];
  const chunks=[payload.subarray(0,100),payload.subarray(100)];
  let requests=0;
  const fetcher=(target,options)=>{
    requests++;
    assert.equal(target,url);
    assert.equal(options.credentials,"omit");
    assert.equal(options.referrerPolicy,"no-referrer");
    assert.equal(options.mode,"cors");
    assert.equal(options.cache,"no-store");
    assert.equal(options.redirect,"follow");
    return new Response(new ReadableStream({
      start(controller) { for (const chunk of chunks) controller.enqueue(chunk); controller.close(); }
    }),{headers:{"Content-Length":"20","Content-Encoding":"gzip"}});
  };
  const digest=await verifyDownload({url,file,writer,fetcher,onProgress:n=>{
    progress.push(n);
    assert.equal(writer.events.length,progress.length);
  }});
  assert.equal(requests,1);
  assert.equal(digest,file.sha256);
  assert.deepEqual(progress,[100,payload.length]);
  assert.deepEqual(writer.events,[100,payload.length-100,"commit"]);
});

test("accept only known HF CDN redirects, never redirect IPFS",async()=>{
  for (const host of ["cas-bridge.xethub.hf.co","cdn-lfs-us-1.hf.co","cdn-lfs.huggingface.co"]) {
    const fetcher=()=>redirected("https://"+host+"/object?signature=example");
    assert.equal(await verifyDownload({url,file,writer:sink(),fetcher}),file.sha256);
  }
  for (const target of [filebase,gateway]) {
    const fetcher=(_,options)=>{
      assert.equal(options.redirect,"error");
      return new Response(payload);
    };
    assert.equal(await verifyDownload({url:target,file:weight,writer:sink(),fetcher}),file.sha256);
  }
  for (const [input,target] of [
    [url,"http://cdn-lfs.hf.co/file"],[url,"https://cdn-lfs.hf.co.hacker.invalid/object"],
    [url,"https://other.hf.co/file"],[url,"https://name@cdn-lfs.hf.co/file"],
    [url,"https://cdn-lfs.hf.co:444/file"],[filebase,"https://cdn-lfs.hf.co/file"],[gateway,gateway]
  ]) {
    const writer=sink();
    await assert.rejects(verifyDownload({url:input,file,writer,fetcher:()=>redirected(target)}),{code:"invalid"});
    assert.deepEqual(writer.events,["abort"]);
  }
});

test("reject invalid URLs or metadata before any request and abort staged output",async()=>{
  for (const target of [url.replace("https:","http:"),url.replace("huggingface.co","huggingface.co@localhost"),
    url.replace(revision,"main"),url.replace(".gguf",".exe"),url+"#private",url+"&token=test",
    url.replace("weights.gguf","../weights.gguf"),url.replace("weights.gguf","models%2Fweights.gguf"),
    filebase.replace(weight.cid,"not-a-cid"),gateway.replace("fixture.bin","../../fixture.bin"),
    gateway.replace("fixture.bin","file%2Fname"),"https://127.0.0.1/model.gguf"]) {
    const writer=sink();
    await assert.rejects(verifyDownload({url:target,file,writer,fetcher:assert.fail}),{code:"invalid"});
    assert.deepEqual(writer.events,["abort"]);
  }
  for (const change of [{bytes:0},{bytes:1.3},{bytes:2**53},{sha256:"ff"},{sha256:null},{name:"other.gguf"}])
    await assert.rejects(verifyDownload({url,file:{...file,...change},writer:sink(),fetcher:assert.fail}),{code:"invalid"});
});

test("the catalog URL formats all pass preflight without network access",async()=>{
  const read=name=>JSON.parse(readFileSync(new URL("../docs/"+name+".json",import.meta.url)));
  const controller=new AbortController();
  const sinkWriter=sink();
  async function check(target,file) {
    let seen;
    await assert.rejects(verifyDownload({url:target,file,writer:sinkWriter,signal:controller.signal,
      fetcher:source=>{seen=source;throw new Error("Synthetic request boundary.");}}),{code:"network"});
    assert.equal(seen,target);
  }
  for (const model of read("models")) for (const f of model.files)
    await check("https://huggingface.co/"+model.repo+"/resolve/"+model.revision+"/"+encodeURIComponent(f.name)+"?download=true",f);
  const examples=new Set();
  for (const item of read("ipfs")) for (const f of item.files) {
    const name=encodeURIComponent(f.path),dir=item.folder || folder;
    const type=(f.cid?.slice(0,7) ?? "path")+name.includes("%20");
    if (examples.has(type)) continue;
    examples.add(type);
    await check("https://ipfs.filebase.io/ipfs/"+(f.cid || dir+"/"+name)+"?download=true&filename="+name,f);
    await check("https://ipfs.6529.io/ipfs/"+dir+"/"+name+"?download=true",f);
  }
});

test("truncated, oversized and corrupt downloads never commit and never retry",async()=>{
  for (const body of [payload.subarray(0,-1),new Uint8Array(file.bytes+1),new Uint8Array(file.bytes)]) {
    const writer=sink();
    let requests=0;
    const fetcher=()=>{requests++;return new Response(body);};
    await assert.rejects(verifyDownload({url,file,writer,fetcher}),{code:"integrity"});
    assert.equal(requests,1);
    assert.equal(writer.events.at(-1),"abort");
    assert.ok(!writer.events.includes("commit"));
    if (body.length>file.bytes) assert.deepEqual(writer.events,["abort"]);
  }
});

test("HTTP failure, CORS rejection, stream errors and writer failures are safe and distinct",async()=>{
  const fail=()=>{throw new Error("signed-url-secret");};
  for (const fetcher of [fail,()=>new Response(payload,{status:206}),()=>new Response(null,{status:503}),
    ()=>new Response(new ReadableStream({pull:fail}))]) {
    const writer=sink();
    await assert.rejects(verifyDownload({url,file,writer,fetcher}),
      e=>e.code==="network" && !e.message.includes("signed-url-secret"));
    assert.deepEqual(writer.events,["abort"]);
  }
  for (const method of ["write","close"]) {
    const writer={...sink(),[method]:fail};
    await assert.rejects(verifyDownload({url,file,writer,fetcher:()=>new Response(payload)}),
      e=>e.code==="storage" && !e.message.includes("signed-url-secret"));
    assert.equal(writer.events.at(-1),"abort");
  }
});

test("cancel before fetch, during stalled reads and just before verification",async()=>{
  for (const when of ["before","read","progress"]) {
    const controller=new AbortController(),writer=sink();
    let requested=false,canceled=false;
    if (when==="before") controller.abort();
    const fetcher=()=>{
      requested=true;
      if (when!=="read") return new Response(payload);
      return new Response(new ReadableStream({
        pull() { controller.abort(); },cancel() { canceled=true; }
      }));
    };
    await assert.rejects(verifyDownload({url,file,writer,fetcher,signal:controller.signal,
      onProgress:()=>controller.abort()}),{code:"aborted",name:"AbortError"});
    assert.equal(requested,when!=="before");
    assert.equal(canceled,when==="read");
    assert.equal(writer.events.at(-1),"abort");
    assert.ok(!writer.events.includes("commit"));
  }
});

test("time out stalled headers and body reads even with a fetcher ignoring abort",async t=>{
  t.mock.timers.enable({apis:["setTimeout"]});
  for (const headers of [true,false]) {
    const writer=sink();
    let signal;
    const fetcher=(_,options)=>{
      signal=options.signal;
      return headers?new Promise(()=>{}):new Response(new ReadableStream());
    };
    const done=assert.rejects(verifyDownload({url,file,writer,fetcher}),{code:"network"});
    await new Promise(resolve=>setImmediate(resolve));
    t.mock.timers.tick(45001);
    await done;
    assert.ok(signal.aborted);
    assert.deepEqual(writer.events,["abort"]);
  }
});

test("a stalled write aborts the writer and does not start a commit",async t=>{
  t.mock.timers.enable({apis:["setTimeout"]});
  const writer={...sink(),write:()=>new Promise(()=>{})};
  const done=assert.rejects(verifyDownload({url,file,writer,fetcher:()=>new Response(payload)}),{code:"storage"});
  await new Promise(resolve=>setImmediate(resolve));
  t.mock.timers.tick(45001);
  await done;
  assert.deepEqual(writer.events,["abort"]);
});

test("progress callbacks cannot change the expected digest mid-download",async()=>{
  const writer=sink(),metadata={...file,sha256:"0".repeat(64)};
  await assert.rejects(verifyDownload({url,file:metadata,writer,fetcher:()=>new Response(payload),
    onProgress:()=>{metadata.sha256=file.sha256;}}),{code:"integrity"});
  assert.deepEqual(writer.events,[payload.length,"abort"]);
});

test("local file verification streams without a network request and rejects a bad copy",async()=>{
  const blob=new Blob([payload]),progress=[];
  const options={blob,file,fetcher:assert.fail,onProgress:n=>progress.push(n)};
  assert.equal(await verifyFile(options),file.sha256);
  assert.equal(progress.at(-1),file.bytes);
  await assert.rejects(verifyFile({...options,blob:blob.slice(1)}),{code:"integrity"});
  await assert.rejects(verifyFile({...options,blob:new Blob([new Uint8Array(file.bytes)])}),{code:"integrity"});
  await assert.rejects(verifyFile({...options,signal:AbortSignal.abort()}),{code:"aborted"});
});
