import assert from "node:assert/strict";
import { test } from "node:test";
import { importSelection } from "./import.js";

import { item, folder, manifest, payload, readme, weight, note, hash } from "./fixture.mjs";

const fetcher=async url=>{
  if (url.endsWith("/fixture.json")) return new Response("{}");
  if (url.includes("README.txt")) return new Response(readme);
  if (!url.includes("fixture.bin")) throw new Error("Unexpected URL");
  let offset=0;
  return new Response(new ReadableStream({pull(c){
    if (offset>=payload.length) return c.close();
    c.enqueue(payload.subarray(offset,offset+23000));
    offset+=23000;
  }}));
};
function load(options) {
  return importSelection({items:[item],store:{put(){}},fetcher,...options});
}

test("streams and verifies a full shared folder and only its selected manifests",async()=>{
  const writes=[],requests=[],progress=[];
  const roots=await load({
    items:[{...item,files:[weight]},{...item,selected:false,name:"sibling",files:[note]}],
    store:{put(cid,bytes){ writes.push([cid.toString(),bytes.length,hash(bytes)]); }},
    fetcher(url,options){requests.push({url,options});return fetcher(url);},
    onProgress:({bytes})=>progress.push(bytes)
  });
  assert.deepEqual(roots.map(String).sort(),[folder,manifest,weight.cid].sort());
  assert.deepEqual(writes.map(w=>w[1]),[2,1048576,31,104,12,115]);
  assert.equal(writes[1][2],hash(payload.subarray(0,1048576)));
  assert.equal(progress.at(-1),item.folderBytes+item.manifestBytes);
  assert.equal(requests.length,3);
  for (const {url,options} of requests) {
    assert.match(url,/^https:\/\/(raw\.githubusercontent\.com|ipfs\.6529\.io)\//);
    assert.equal(options.credentials,"omit");
    assert.equal(options.redirect,"error");
    assert.equal(options.referrerPolicy,"no-referrer");
    assert.equal(options.cache,"no-store");
  }
});

test("conditional folder requires its matching ID pair and route before fetching",async()=>{
  const gated={...item,conditional:true,pairHash:hash(folder+"\n"+manifest),files:item.files.map(({cid,...f})=>f)};
  const urls=[];
  const get=url=>{urls.push(url);return fetcher(url);};
  await assert.rejects(load({items:[{...gated,pairHash:"0".repeat(64)}],fetcher:get}),/license review/);
  await assert.rejects(load({items:[{...gated,files:gated.files.slice(1)}],fetcher:get}),/Incomplete shared/);
  assert.deepEqual(urls,[]);
  const roots=await load({items:[gated],fetcher:get});
  assert.ok(roots.map(String).includes(weight.cid));
  assert.ok(urls[1].includes(folder+"/fixture.bin"));
});

test("no roots returned for altered bytes, file CIDs, folder CIDs or manifests",async()=>{
  const changed=extra=>load({items:[{...item,files:[weight,{...note,...extra}]}]});
  await assert.rejects(changed({sha256:"0".repeat(64)}),/SHA-256/);
  await assert.rejects(changed({cid:manifest}),/File CID/);
  await assert.rejects(load({items:[{...item,folder:weight.cid}]}),/Folder CID/);
  await assert.rejects(load({items:[{...item,manifest:note.cid}]}),/Manifest verification/);
});

test("fallback is permitted before streaming, never after partial input",async()=>{
  const requests=[];
  const roots=await load({fetcher:url=>{
    requests.push(url);
    if (url.startsWith("https://ipfs.6529.io/")) return new Response(null,{status:503});
    return fetcher(url);
  }});
  assert.ok(roots.map(String).includes(folder));
  assert.equal(requests.filter(url=>url.startsWith("https://ipfs.filebase.io/")).length,2);
  for (const body of ["short",new Uint8Array(weight.bytes+1)]) {
    let attempts=0;
    await assert.rejects(load({fetcher:url=>{
      if (url.includes("fixture.bin")) {attempts++;return new Response(body);}
      return fetcher(url);
    }}),/in full/);
    assert.equal(attempts,1);
  }
});

test("cancel stops the active request without fallback or more writes",async()=>{
  const controller=new AbortController();
  const writes=[];
  let attempts=0;
  await assert.rejects(load({
    signal:controller.signal,
    store:{put(cid){writes.push(cid.toString());}},
    fetcher:(url,{signal})=>{
      if (url.endsWith(".json")) return fetcher(url);
      attempts++;
      return new Promise((resolve,reject)=>{
        signal.addEventListener("abort",()=>reject(signal.reason));
        controller.abort();
      });
    }
  }),{name:"AbortError"});
  assert.deepEqual(writes,[manifest]);
  assert.equal(attempts,1);
});
