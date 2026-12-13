import {test as base,expect} from "@playwright/test";
import {readFileSync} from "node:fs";
import {createHash} from "node:crypto";
import {item as fixture,payload,readme} from "../browser-host/fixture.mjs";

const read=name=>readFileSync(new URL("../docs/"+name,import.meta.url),"utf8");
const registry=JSON.parse(read("ipfs.json"));
const restricted=registry.find(item=>item.conditional).name;
const small=registry.find(item=>item.name==="yolos-tiny");
Object.assign(small,fixture,{title:"Offline fixture",size:fixture.folderBytes});
const body=JSON.stringify(registry);
const integrity="sha256-"+createHash("sha256").update(body).digest("base64");
const client=read("ipfs.js").replace(/sha256-[a-zA-Z0-9+/]+=*/,integrity);

// Keep independent event logs per relay, shared between browser profiles.
// Sources and subscribers use the site's normal signing/verification path.
function network() {
  const logs=new Map(),subscriptions=new Map(),published=[],connections=[];
  const send=(ws,...parts)=>ws.send(JSON.stringify(parts));
  function deliver(ws,sub,filter,event) {
    if (!filter.kinds.includes(event.kind) || filter.since>event.created_at) return;
    if (!event.tags.some(([k,v])=>k==="t" && filter["#t"].includes(v))) return;
    send(ws,"EVENT",sub,event);
  }
  const relay={
    published,connections,reject:false,
    connect(ws) {
      connections.push(ws.url());
      const url=new URL(ws.url());
      if (!["relay.damus.io","relay.primal.net","nos.lol"].includes(url.hostname)) return ws.close();
      const room=url.origin;
      if (!logs.has(room)) logs.set(room,new Map());
      const log=logs.get(room);
      ws.onClose(()=>subscriptions.delete(ws));
      ws.onMessage(message=>{
        const [action,arg,filter]=JSON.parse(message);
        if (action==="REQ") {
          subscriptions.set(ws,{room,sub:arg,filter});
          for (const event of log.values()) deliver(ws,arg,filter,event);
          send(ws,"EOSE",arg);
        }
        if (action==="CLOSE") subscriptions.delete(ws);
        if (action!=="EVENT") return;
        const {id,pubkey,created_at,kind,tags,content,sig}=arg;
        const signed=JSON.stringify([0,pubkey,created_at,kind,tags,content]);
        expect(id).toBe(createHash("sha256").update(signed).digest("hex"));
        expect(sig).toMatch(/^[0-9a-f]{128}$/);
        published.push(arg);
        if (relay.reject) {
          // An unrelated ACK must never count as acceptance.
          send(ws,"OK","0".repeat(64),true,"");
          send(ws,"OK",id,false,"blocked: test relay policy");
          return;
        }
        log.set(id,arg);
        send(ws,"OK",id,true,"");
        for (const [peer,s] of subscriptions) {
          if (s.room===room) deliver(peer,s.sub,s.filter,arg);
        }
      });
    }
  };
  return relay;
}

const test=base.extend({
  pool:async({browser,baseURL},use)=>{
    const relay=network(),contexts=[],blocked=[],downloads=[];
    async function visit(path="/#pool") {
      const context=await browser.newContext({baseURL,acceptDownloads:false,serviceWorkers:"block"});
      contexts.push(context);
      // Intercept all windows, including the first requests made by a popup.
      // No external WebSocket, gateway, DNS or ICE connection is allowed.
      await context.routeWebSocket("**/*",relay.connect);
      await context.addInitScript(()=>{
        window.RTCPeerConnection=class extends RTCPeerConnection {
          constructor(config) { super({...config,iceServers:[]}); }
          setRemoteDescription() { return Promise.reject(new Error("Offline test")); }
        };
      });
      const files=new Map([["fixture.json","{}"],["README.txt",readme],["fixture.bin",payload]]);
      await context.route("**/*",r=>{
        const {origin,pathname}=new URL(r.request().url());
        if (origin===baseURL) {
          if (pathname==="/ipfs.js") return r.fulfill({contentType:"text/javascript",body:client});
          if (pathname==="/ipfs.json") return r.fulfill({contentType:"application/json",body});
          return r.continue();
        }
        if (["https://dns.google","https://cloudflare-dns.com","https://delegated-ipfs.dev"].includes(origin)) return r.abort();
        const name=pathname.split("/").at(-1);
        if (files.has(name) && ((origin==="https://raw.githubusercontent.com" && name==="fixture.json") ||
            (origin==="https://ipfs.6529.io" && pathname==="/ipfs/"+fixture.folder+"/"+name))) {
          downloads.push(name);
          return r.fulfill({headers:{"access-control-allow-origin":"*"},body:files.get(name)});
        }
        blocked.push(origin+pathname);
        return r.abort();
      });
      const page=await context.newPage();
      await page.goto(path);
      return page;
    }
    try { await use({visit,relay,downloads}); }
    finally { await Promise.all(contexts.map(c=>c.close())); }
    expect(blocked).toEqual([]);
  }
});

async function volunteer(page) {
  await page.locator("#poolBudget").selectOption("100000000");
  const [host]=await Promise.all([page.waitForEvent("popup"),page.locator("#volunteerStorage").click()]);
  await expect(host.locator("#sessionTitle")).toHaveText("Waiting for requests");
  await expect(host.locator("#sessionDetail")).toContainText("Watching the queue");
  return host;
}

async function request(page,name,result="Request published") {
  await page.locator("#poolModel").selectOption(name);
  await page.locator("#requestModel").click();
  await expect(page.locator("#requestResult")).toContainText(result,{timeout:12000});
}

test("an independent waiting volunteer receives a signed request after closing the catalog",async({pool})=>{
  const volunteerPage=await pool.visit();
  const host=await volunteer(volunteerPage);
  await volunteerPage.close();
  expect(pool.downloads).toEqual([]);
  const requester=await pool.visit();
  await request(requester,fixture.name);
  await expect(requester.locator('#poolQueue .poolRow[data-name="fixture"]')).toHaveCount(1);
  await expect(host.locator("#sessionTitle")).toHaveText("Waiting for peers",{timeout:12000});
  await expect(host.locator("#sessionDetail")).toContainText("0 of 3 IDs announced");
  const status=requester.locator('#poolQueue .poolRow[data-name="fixture"] .poolLabel');
  await expect(status).toHaveText("Files checked locally");
  expect(pool.downloads.slice().sort()).toEqual(["README.txt","fixture.bin","fixture.json"]);
  await host.locator("#stopHost").click();
  await expect(host.locator("#sessionResult")).toContainText("cleared");
  await expect(status).toHaveText("Needs a host");
  expect(await host.evaluate(async()=>(await indexedDB.databases())
    .some(d=>d.name==="repo.ing.ipfs.session.v1"))).toBe(false);
});

test("relay rejection and unrelated acknowledgments never count as published",async({pool})=>{
  const page=await pool.visit();
  pool.relay.reject=true;
  await request(page,fixture.name,"No relay confirmed");
  expect(pool.relay.published.length).toBeGreaterThan(0);
  await expect(page.locator("#poolQueue .poolRow")).toHaveCount(0);
  expect(pool.downloads).toEqual([]);
});

test("a replayed request for a large folder is skipped in favor of a fitting request",async({pool})=>{
  // The requested build is under 26 MB but its shared folder is over 163 MB.
  const name="all-minilm-l6-v2-q8_0";
  const requester=await pool.visit();
  await request(requester,name);
  await requester.close();
  const page=await pool.visit();
  await expect(page.locator('#poolQueue .poolRow[data-name="'+name+'"]')).toHaveCount(1);
  const host=await volunteer(page);
  expect(pool.downloads).toEqual([]);
  await request(page,fixture.name);
  await expect(host.locator("#sessionTitle")).toHaveText("Waiting for peers",{timeout:12000});
  await expect(host.locator("#windowModel")).toContainText("Offline fixture");
  await host.locator("#stopHost").click();
  await expect(host.locator("#sessionResult")).toContainText("cleared");
});

test("stopping in standby prevents later requests from starting a download",async({pool})=>{
  const page=await pool.visit();
  const host=await volunteer(page);
  await host.locator("#stopHost").click();
  await expect(host.locator("#sessionResult")).toContainText("cleared");
  await request(page,fixture.name);
  await expect(host.locator("iframe")).toHaveCount(0);
  expect(pool.downloads).toEqual([]);
});

test("catalog browsing and untrusted invitation names cannot publish or volunteer",async({pool})=>{
  const page=await pool.visit("/");
  await expect(page.locator(".bundle")).toHaveCount(297);
  expect(pool.relay.connections).toEqual([]);
  for (const name of [restricted,"unknown","fixture/../../bad","<script>alert(1)</script>"]) {
    await page.goto("/#pool/"+name);
    await expect(page.locator("#poolModel option[value='fixture']")).toHaveCount(1);
    await expect(page.locator("#poolModel option[value='"+restricted+"']")).toHaveCount(0);
    await expect(page.locator("#poolModel")).toHaveValue("");
    await expect(page.locator("#requestModel")).toBeDisabled();
    await expect(page.locator("iframe")).toHaveCount(0);
  }
  expect(page.context().pages()).toHaveLength(1);
  expect(pool.relay.published).toEqual([]);
  expect(pool.downloads).toEqual([]);
});

test("blocked popups leave volunteers in control and never publish capacity",async({pool})=>{
  const page=await pool.visit("/#pool/fixture");
  await expect(page.locator("#poolModel")).toHaveValue("fixture");
  await page.evaluate(()=>{window.open=()=>null;});
  await page.locator("#volunteerStorage").click();
  await expect(page.locator("#volunteerResult")).toContainText("Host window blocked");
  await expect(page.locator("#volunteerStorage")).toBeEnabled();
  expect(pool.relay.published).toEqual([]);
  expect(pool.downloads).toEqual([]);
});

test("even a signed relay event cannot add unknown or restricted builds",async({pool})=>{
  const page=await pool.visit();
  await page.evaluate(async names=>{
    // Simulate a participant with a different catalog. Its signed events go
    // only to this test's intercepted in-memory WebSockets.
    const {connectPool}=await import("./pool-wire.min.js");
    const sender=connectPool(names,()=>{});
    try { for (const name of names) await sender.request(name); }
    finally { sender.close(); }
  },[restricted,"unknown",fixture.name]);
  const receiver=await pool.visit();
  await expect(receiver.locator('#poolQueue .poolRow[data-name="fixture"]')).toHaveCount(1);
  await expect(receiver.locator("#poolQueue .poolRow")).toHaveCount(1);
  expect(pool.downloads).toEqual([]);
});
