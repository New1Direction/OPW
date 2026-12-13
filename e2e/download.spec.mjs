import { test as base, expect } from "@playwright/test";
import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { note, readme } from "../browser-host/fixture.mjs";

// The only transferable payload is the fixture's 12-byte "hello world".
// Keep the real UI, file names and integrity checks, replacing the test
// metadata and its pinned digest together in this browser context only.
const read=name=>readFileSync(new URL("../docs/"+name,import.meta.url),"utf8");
const models=JSON.parse(read("models.json")),model=models[0],file=model.files[0];
model.repo="example/offline-fixture";
model.revision="a".repeat(40);
Object.assign(file,{bytes:note.bytes,sha256:note.sha256});
const hf="https://huggingface.co/"+model.repo+"/resolve/"+model.revision+"/"+file.name+"?download=true";
const entries=JSON.parse(read("ipfs.json"));
const entry=entries.find(e=>e.name==="yolos-tiny");
const weight=entry.files.find(f=>f.role==="weights");
Object.assign(weight,{bytes:note.bytes,sha256:note.sha256,cid:note.cid});
entry.folderBytes=entry.size=entry.files.reduce((n,f)=>n+f.bytes,0);
const gateway="https://ipfs.filebase.io/ipfs/"+note.cid+"?download=true&filename="+weight.path;

const mocks=new Map();
for (const [json,script,data] of [["models.json","catalog.js",models],["ipfs.json","ipfs.js",entries]]) {
  const body=JSON.stringify(data);
  const digest=createHash("sha256").update(body).digest("base64");
  mocks.set("/"+json,{contentType:"application/json",body});
  mocks.set("/"+script,{contentType:"text/javascript",body:read(script)
    .replace(/integrity:\s*"sha256-[^"]+"/,'integrity:"sha256-'+digest+'"')});
}

const test=base.extend({
  openDownload:async({context,page,baseURL},use)=>{
    const blocked=[],requests=[];
    const held=Promise.withResolvers();
    let target,mode;
    await context.routeWebSocket("**/*",socket=>{blocked.push("WebSocket");socket.close();});
    await context.route("**/*",async route=>{
      const url=new URL(route.request().url());
      if (url.origin===baseURL && url.hostname==="127.0.0.1" && route.request().method()==="GET") {
        if (mocks.has(url.pathname)) return route.fulfill(mocks.get(url.pathname));
        if (mode==="disk" && url.pathname==="/verified-download.js") {
          // Exercise the actual large-file storage path with only 12 bytes.
          return route.fulfill({contentType:"text/javascript",body:read("verified-download.js")
            .replace("const small=32*1024*1024;","const small=0;")});
        }
        if (url.pathname==="/" ||
            /^\/(?:assets\/(?:icons\/)?)?[\w.-]+\.(?:js|css|woff2|svg|webp|json)$/.test(url.pathname))
          return route.continue();
      }
      if (url.href===target && route.request().resourceType()==="fetch") {
        requests.push(url.href);
        if (mode==="hold") await held.promise;
        if (mode==="offline" || mode==="hold") return route.abort();
        return route.fulfill({contentType:"application/octet-stream",headers:{"access-control-allow-origin":"*"},
          body:mode==="corrupt"?Buffer.alloc(note.bytes):readme});
      }
      blocked.push(url.href);
      return route.abort();
    });
    try {
      await use(async(options={})=>{
        mode=options.mode;
        target=options.ipfs?gateway:hf;
        await page.addInitScript(mode=>{
          const events=window.saveEvents=[];
          const picker=async()=>{
            events.push("picker");
            if (mode==="dismiss") throw new DOMException("Closed","AbortError");
            return {createWritable:async()=>({
              async write(value) { events.push(...value); },
              async close() { events.push("close"); },
              async abort() { events.push("abort"); }
            })};
          };
          Object.defineProperty(window,"showSaveFilePicker",{configurable:true,value:["blob","disk"].includes(mode)?undefined:picker});
        },mode);
        await page.goto(options.ipfs?"/#ipfs":"/");
        if (options.ipfs) {
          await page.locator("#archiveQuery").fill(entry.name);
          await page.locator('.entry[data-name="yolos-tiny"] .getFiles').click();
          await page.locator("#modal button.gateway").click();
        } else await page.locator('.card[data-model="'+model.id+'"] button.download[data-source]').click();
        await expect(page.locator("#verifyDialog")).toBeVisible();
        await expect(page.locator("#externalSource")).toBeHidden();
        await expect(page.locator("#verifiedSave")).toBeHidden();
        expect(requests).toEqual([]);
        return {requests,events:()=>page.evaluate(()=>window.saveEvents),release:held.resolve};
      });
    } finally {
      held.resolve();
      expect(blocked).toEqual([]);
    }
  }
});

test("GGUF verifies and commits the exact file only after Start",async({page,openDownload})=>{
  const {requests,events}=await openDownload();
  await page.locator("#verifyStart").click();
  await expect(page.locator("#verifyStatus")).toContainText("Verified");
  expect(requests).toEqual([hf]);
  expect(await events()).toEqual(["picker",...readme,"close"]);
  await expect(page.locator("#externalSource")).toBeHidden();
});

test("a same-size corrupt response aborts the staged file without a fallback",async({page,openDownload})=>{
  const {requests,events}=await openDownload({mode:"corrupt"});
  await page.locator("#verifyStart").click();
  await expect(page.locator("#verifyStatus")).toContainText("does not match");
  expect(await events()).toEqual(["picker",...Buffer.alloc(note.bytes),"abort"]);
  expect(requests).toEqual([hf]);
  await expect(page.locator("#externalSource")).toBeHidden();
  await expect(page.locator("#verifiedSave")).toBeHidden();
});

test("canceling a pending request aborts the writer without saving",async({page,openDownload})=>{
  const {requests,events,release}=await openDownload({mode:"hold"});
  await page.locator("#verifyStart").click();
  await expect.poll(()=>requests.length).toBe(1);
  await page.locator("#verifyCancel").click();
  release();
  await expect(page.locator("#verifyStatus")).toContainText(/canceled/i);
  expect(await events()).toEqual(["picker","abort"]);
  await expect(page.locator("#externalSource")).toBeHidden();
});

test("Escape closes a pending verification and aborts the writer",async({page,openDownload})=>{
  const {requests,events,release}=await openDownload({mode:"hold"});
  await page.locator("#verifyStart").click();
  await expect.poll(()=>requests.length).toBe(1);
  await page.keyboard.press("Escape");
  await expect(page.locator("#verifyDialog")).toHaveCount(0);
  await expect.poll(events).toEqual(["picker","abort"]);
  release();
});

test("private disk staging holds verified bytes only until the dialog closes",async({page,openDownload})=>{
  await openDownload({mode:"disk"});
  const staged=()=>page.evaluate(async()=>{
    const root=await navigator.storage.getDirectory();
    const dir=await root.getDirectoryHandle("repo.ing-download-stage-v1");
    for await (const [name,file] of dir.entries()) if (name==="partial") return (await file.getFile()).size;
    return 0;
  });
  await page.locator("#verifyStart").click();
  await expect(page.locator("#verifyStatus")).toContainText("Verified");
  await expect(page.locator("#verifiedSave")).toHaveAttribute("href",/^blob:/);
  expect(await staged()).toBe(note.bytes);
  await page.keyboard.press("Escape");
  await expect.poll(staged).toBe(0);
});

test("canceling the save picker never starts a transfer",async({page,openDownload})=>{
  const {requests,events}=await openDownload({mode:"dismiss"});
  await page.locator("#verifyStart").click();
  await expect(page.locator("#verifyStatus")).toContainText(/canceled/i);
  expect(await events()).toEqual(["picker"]);
  expect(requests).toEqual([]);
});

test("a local copy can be verified without fetching or writing",async({page,openDownload})=>{
  const {requests,events}=await openDownload();
  await page.locator("#verifyLocal").setInputFiles({name:file.name,mimeType:"application/octet-stream",buffer:readme});
  await expect(page.locator("#verifyStatus")).toContainText("Verified");
  expect(requests).toEqual([]);
  expect(await events()).toEqual([]);
});

test("a network failure offers a manual link without following it or retrying",async({page,openDownload})=>{
  const {requests,events}=await openDownload({mode:"offline"});
  await page.locator("#verifyStart").click();
  await expect(page.locator("#verifyStatus")).toContainText("did not allow");
  await expect(page.locator("#externalSource")).toBeVisible();
  await expect(page.locator("#verifiedSave")).toBeHidden();
  expect(requests).toEqual([hf]);
  expect(await events()).toEqual(["picker","abort"]);
  expect(page.context().pages()).toHaveLength(1);
});

test("a small IPFS file gets a verified Blob link without a native picker",async({page,openDownload})=>{
  const {requests,events}=await openDownload({mode:"blob",ipfs:true});
  await page.locator("#verifyStart").click();
  await expect(page.locator("#verifyStatus")).toContainText("Verified");
  await expect(page.locator("#verifiedSave")).toBeVisible();
  await expect(page.locator("#verifiedSave")).toHaveAttribute("href",/^blob:/);
  await expect(page.locator("#externalSource")).toBeHidden();
  expect(requests).toEqual([gateway]);
  expect(await events()).toEqual([]);
});
