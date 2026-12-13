import { readFileSync } from "node:fs";
import assert from "node:assert/strict";
import test from "node:test";
import { assignment, eligible, budgets, sizeOf } from "../docs/pool-plan.js";

const entries=JSON.parse(readFileSync(new URL("../docs/ipfs.json",import.meta.url)));
const now=1800000000;
const request=(name,age=0)=>({name,created:now-age});
const match=(requests,reports=[],cap=budgets[0])=>assignment(entries,cap,requests,reports,now);

test("every public request fits a tier including all folder siblings and the selected manifest",()=>{
  const publicItems=eligible(entries);
  assert.equal(publicItems.length,269);
  for (const item of publicItems) {
    const cap=budgets.find(n=>n>=sizeOf(item));
    assert.ok(cap);
    const job=match([request(item.name)],[],cap);
    assert.equal(job.bytes,item.folderBytes+item.manifestBytes);
    assert.deepEqual(job.items.filter(i=>i.selected).map(i=>i.name),[item.name]);
    assert.ok(job.items.every(i=>!i.conditional && i.folder===item.folder));
    assert.equal(job.items.length,publicItems.filter(i=>i.folder===item.folder).length);
    const smaller=budgets.filter(n=>n<cap).at(-1);
    if (smaller) assert.equal(match([request(item.name)],[],smaller),null);
  }
});

test("unlocked conditional rows, bogus requests and expired requests can never auto-match",()=>{
  const conditional=entries.filter(i=>i.conditional).map(i=>({...i,folder:"x",manifest:"y"}));
  assert.deepEqual(eligible(conditional),[]);
  assert.equal(match([...conditional.map(i=>request(i.name)),request("https://example.org"),
    request("yolos-tiny",86400),request("yolos-tiny",-50)]),null);
  assert.equal(match([request("yolos-tiny")],[],99999999999999),null);
});

test("prefer uncovered requests then age, but no report can suppress a build indefinitely",()=>{
  const a=request("yolos-tiny",500),b=request("esm2-t6-8m",300),c=request("resnet-18",100);
  const report={name:a.name,created:now,state:"sharing"};
  assert.equal(match([c,b,a]).name,a.name);
  assert.equal(match([c,b,a],[report]).name,b.name);
  assert.equal(match([a],[report]).name,a.name);
  assert.equal(match([c,b,a],[{...report,created:now-300}]).name,a.name);
});
