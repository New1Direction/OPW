import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { decode, encode } from "@ipld/dag-pb";
import { importer } from "ipfs-unixfs-importer";
import { fixedSize } from "ipfs-unixfs-importer/chunker";
import { balanced } from "ipfs-unixfs-importer/layout";
import { CID } from "multiformats/cid";
import { sha256 } from "multiformats/hashes/sha2";
import { item, payload, readme, weight, note, manifest, folder } from "./fixture.mjs";
import { importSelection } from "./import.js";
import { verifyRetrieval } from "./retrieval.js";

// All peer responses are local synthetic blocks. This fixture also exercises
// compatibility with the production host importer and independently set CIDs.
const blocks=new Map();
await importSelection({
  items:[item],store:{put(cid,data){blocks.set(String(cid),data);}},
  fetcher:async url=>new Response(url.includes("fixture.bin")?payload:url.includes("README")?readme:"{}")
});
const read=cid=>blocks.get(String(cid));
const run=options=>verifyRetrieval({items:[item],readBlock:read,...options});
const total=item.folderBytes+item.manifestBytes;

test("authenticates a complete shared folder in deterministic, sequential order",async()=>{
  const siblings=[
    {...item,files:[weight]},
    {...item,name:"sibling",manifest:note.cid,manifestBytes:note.bytes,selected:false,files:[note]}
  ];
  const leaves=decode(read(weight.cid)).Links.map(link=>String(link.Hash));
  const expected=[manifest,folder,note.cid,weight.cid,...leaves];
  for (const items of [siblings,siblings.toReversed()]) {
    const seen=[],progress=[];
    let pending=false;
    const result=await run({items,async readBlock(cid) {
      assert.equal(pending,false);
      pending=true;
      seen.push(String(cid));
      await Promise.resolve();
      pending=false;
      return read(cid);
    },onProgress:p=>progress.push(p)});
    assert.deepEqual(seen,expected);
    assert.deepEqual(result,{bytes:total,blocks:6});
    assert.deepEqual(progress.at(-1),{bytes:total,label:weight.path});
    assert.ok(progress.slice(0,-1).every(p=>p.bytes<total));
  }
});

test("verifies a partly filled second UnixFS branch and rereads each occurrence of a repeated leaf",async()=>{
  // Cross the 174-link boundary by reusing one synthetic 1 MiB byte array.
  const chunk=payload.subarray(0,1_048_576),tail=payload.subarray(chunk.length);
  const digest=createHash("sha256");
  async function* content() {
    for (let i=0;i<174;i++) {
      digest.update(chunk);
      yield chunk;
    }
    digest.update(tail);
    yield tail;
  }
  const file={...weight,bytes:174*chunk.length+tail.length};
  const build={...item,folderBytes:file.bytes,files:[file]};
  const unique=new Map([[manifest,read(manifest)]]);
  const store={put(cid,data){unique.set(String(cid),data);return cid;}};
  const stream=importer([{path:file.path,content:content()}],store,{
    cidVersion:1,rawLeaves:true,fieldOrder:"links-first",wrapWithDirectory:true,
    chunker:fixedSize({chunkSize:chunk.length}),layout:balanced({maxChildrenPerNode:174}),
    fileImportConcurrency:1,blockWriteConcurrency:1
  });
  for await (const {cid,path} of stream) {
    if (path) file.cid=String(cid);
    else build.folder=String(cid);
  }
  file.sha256=digest.digest("hex");
  assert.equal(unique.size,7);
  const result=await run({items:[build],readBlock:cid=>unique.get(String(cid))});
  assert.deepEqual(result,{bytes:file.bytes+item.manifestBytes,blocks:180});
});

test("fails at each altered block, even when the corrupted block has the expected length",async()=>{
  for (const [id,original] of blocks) {
    const damaged=new Uint8Array(original);
    damaged[damaged.length-1]^=1;
    const seen=[];
    await assert.rejects(run({readBlock(cid){
      seen.push(String(cid));
      return String(cid)===id?damaged:read(cid);
    }}),/CID mismatch/);
    assert.equal(seen.at(-1),id);
  }
  for (const missing of [undefined,new Uint8Array(1),new Uint8Array(1_048_577)]) {
    await assert.rejects(run({readBlock:cid=>String(cid)===note.cid?missing:read(cid)}),/block size/);
  }
});

test("rejects extra, missing and renamed paths, incorrect CIDs, sizes and whole-file digests",async()=>{
  const check=files=>run({items:[{...item,files,folderBytes:files.reduce((n,f)=>n+f.bytes,0)}]});
  await assert.rejects(check([weight]),/folder contents/);
  await assert.rejects(check([weight,note,{...note,path:"extra.txt"}]),/folder contents/);
  await assert.rejects(check([weight,{...note,path:"renamed.txt"}]),/folder path/);
  await assert.rejects(check([weight,{...note,cid:manifest}]),/file CID/);
  await assert.rejects(check([note,{...weight,bytes:weight.bytes+1}]),/file layout/);
  await assert.rejects(check([note,{...weight,sha256:"0".repeat(64)}]),/SHA-256/);
  const directory=decode(read(folder));
  directory.Links[0].Tsize++;
  const altered=encode(directory);
  const root=String(CID.createV1(0x70,await sha256.digest(altered)));
  await assert.rejects(run({items:[{...item,folder:root}],readBlock:cid=>String(cid)===root?altered:read(cid)}),
    /cumulative IPFS size/);
});

test("no block reads with a gated, ambiguous, incomplete or invalid selection",async()=>{
  let calls=0;
  for (const items of [[],[item,item],[{...item,selected:false}],[{...item,conditional:true}],
    [{...item,files:[weight]}],[{...item,files:[weight,note,note]}],[{...item,manifest:folder}],
    [item,{...item,name:"other",selected:false,conditional:true}]]) {
    await assert.rejects(run({items,readBlock(){calls++;}}));
  }
  assert.equal(calls,0);
});

test("aborts before a read, during a read or during final progress without reporting success",async()=>{
  for (const stop of ["before","during","final"]) {
    let calls=0;
    const controller=new AbortController();
    if (stop==="before") controller.abort();
    await assert.rejects(run({signal:controller.signal,async readBlock(cid,signal){
      assert.equal(signal,controller.signal);
      calls++;
      if (stop==="during" && calls===3) controller.abort();
      return read(cid);
    },onProgress({bytes}){if (stop==="final" && bytes===total) controller.abort();}}),{name:"AbortError"});
    assert.equal(calls,{before:0,during:3,final:6}[stop]);
  }
});

test("all public catalog builds pass preflight using metadata alone",async()=>{
  const rows=JSON.parse(await readFile(new URL("../docs/ipfs.json",import.meta.url),"utf8")).filter(e=>!e.conditional);
  assert.ok(rows.length>0);
  const sentinel=new Error("Stop before retrieval");
  for (const row of rows) {
    const items=rows.filter(e=>e.folder===row.folder).map(e=>({...e,selected:row===e}));
    await assert.rejects(run({items,readBlock(){throw sentinel;}}),error=>error===sentinel,row.name);
  }
});
