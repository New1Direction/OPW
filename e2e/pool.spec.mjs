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
    if (filter["#p"] && !event.tags.some(([k,v])=>k==="p" && filter["#p"].includes(v))) return;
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
      const active=new Map();
      subscriptions.set(ws,active);
      ws.onClose(()=>subscriptions.delete(ws));
      ws.onMessage(message=>{
        const [action,arg,filter]=JSON.parse(message);
        if (action==="REQ") {
          active.set(arg,{room,sub:arg,filter});
          for (const event of log.values()) deliver(ws,arg,filter,event);
          send(ws,"EOSE",arg);
        }
        if (action==="CLOSE") active.delete(arg);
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
        for (const [peer,subs] of subscriptions) for (const s of subs.values()) {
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
    async function visit(path="/#pool",direct=false,large=false) {
      let data=payload,sample=fixture,json=body,app=client;
      if (large) {
        // Same logical size as the smallest eligible build. Every byte of
        // the synthetic binary is 0xa5. Only the local host gets this file.
        data=null;
        const bytes=26_001_670;
        sample={...fixture,folder:"bafybeibxrkdarpaf7ogxjxkvi2ypnlfdfd5cdefr4zui2kkxptiizrksti",
          folderBytes:bytes+readme.length,files:[{...fixture.files[0],bytes,
            sha256:"d3f63ea5fe39a067e7bf4c526b9ca9761d180dfcea31d4029d90b11bc2349892",
            cid:"bafybeidowuatbm7smudvwavdbyawfmfz35qdpjuel6tcx6xs26yzme5qf4"},fixture.files[1]]};
        json=JSON.stringify(registry.map(e=>e.name===fixture.name?{...e,...sample,size:sample.folderBytes}:e));
        app=client.replace(integrity,"sha256-"+createHash("sha256").update(json).digest("base64"));
      }
      const context=await browser.newContext({baseURL,acceptDownloads:false,serviceWorkers:"block"});
      contexts.push(context);
      // Intercept all windows, including the first requests made by a popup.
      // All relays and HTTP sources are intercepted. Direct tests use real
      // RTCDataChannels between local browser contexts with STUN disabled.
      await context.routeWebSocket("**/*",relay.connect);
      await context.addInitScript(direct=>{
        window.RTCPeerConnection=class extends RTCPeerConnection {
          constructor(config) { super({...config,iceServers:[]}); }
          setRemoteDescription(d) { return direct && top===self ? super.setRemoteDescription(d) : Promise.reject(new Error("Offline test")); }
        };
      },direct);
      const files=new Map([["fixture.json","{}"],["README.txt",readme],["fixture.bin",data]]);
      await context.route("**/*",r=>{
        const {origin,pathname}=new URL(r.request().url());
        if (origin===baseURL) {
          if (pathname==="/ipfs.js") return r.fulfill({contentType:"text/javascript",body:app});
          if (pathname==="/ipfs.json") return r.fulfill({contentType:"application/json",body:json});
          return r.continue();
        }
        if (["https://dns.google","https://cloudflare-dns.com","https://delegated-ipfs.dev"].includes(origin)) return r.abort();
        const name=pathname.split("/").at(-1);
        if (files.has(name) && ((origin==="https://raw.githubusercontent.com" && name==="fixture.json") ||
            (origin==="https://ipfs.6529.io" && pathname==="/ipfs/"+sample.folder+"/"+name))) {
          downloads.push(name);
          return r.fulfill({headers:{"access-control-allow-origin":"*"},body:files.get(name)??Buffer.alloc(sample.files[0].bytes,0xa5)});
        }
        blocked.push(origin+pathname);
        return r.abort();
      });
      const page=await context.newPage();
      await page.goto(path);
      if (path!=="/") await page.locator("#relayToggle").click();
      return page;
    }
    try { await use({visit,relay,downloads}); }
    finally { await Promise.all(contexts.map(c=>c.close())); }
    expect(blocked).toEqual([]);
  }
});

async function volunteer(page) {
  await page.locator("#poolBudget").selectOption("100000000");
  await page.locator("#poolLimits select").first().selectOption("10000000");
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
  expect(pool.relay.connections).toEqual([]);
  expect(page.context().pages()).toHaveLength(1);
  expect(pool.relay.published).toEqual([]);
  expect(pool.downloads).toEqual([]);
});

test("both relay views wait for consent, forget it on exit and never post on connect",async({pool})=>{
  const page=await pool.visit("/");
  await page.goto("/#preservation");
  await expect(page.locator("#preservationStatus")).toHaveText("Disconnected");
  await page.goto("/#pool");
  await expect(page.locator("#poolStatus")).toHaveText("Disconnected");
  await expect(page.locator("#relayPrivacy")).toContainText("IP address");
  await page.locator("#poolModel").selectOption(fixture.name);
  await expect(page.locator("#requestModel")).toBeDisabled();
  expect(pool.relay.connections).toEqual([]);
  await page.locator("#relayToggle").click();
  await expect(page.locator("#poolStatus")).toHaveText("3 relays connected");
  await expect(page.locator("#requestModel")).toBeEnabled();
  await expect(page.locator("#poolModel")).toHaveValue(fixture.name);
  await page.goto("/#host");
  await expect(page.locator("#relayPrivacy")).toBeHidden();
  await page.goto("/#preservation");
  await expect(page.locator("#preservationStatus")).toHaveText("Disconnected");
  expect(pool.relay.connections).toHaveLength(3);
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

test("two profiles retrieve a complete folder directly and a third validates the receipt",async({pool})=>{
  const provider=await pool.visit("/#pool",true,true);
  const host=await volunteer(provider);
  const reader=await pool.visit("/#pool",true,true);
  await request(reader,fixture.name);
  await expect(host.locator("#checkInfo")).toContainText("Ready for direct checks");
  const path="/#preservation/fixture";
  await reader.goto(path);
  const row=reader.locator('.preservationRow[data-name="fixture"]');
  await expect(row.locator(".preservationLevel")).toHaveText("At risk");
  await expect(row.locator(".checkPeer")).toBeVisible();
  await row.locator(".checkPeer").click();
  await expect(reader.locator("#modal")).toContainText("26,001,684 bytes");
  expect(pool.relay.published.some(e=>e.tags[1][1]==="repo-ing-rtc-v1")).toBe(false);
  await reader.locator("#startCheck").click();
  await expect(reader.locator("#checkResult")).toContainText("Retrieval verified",{timeout:18000});
  await expect(reader.locator("#checkResult")).toContainText("29 blocks");
  await reader.locator("#startCheck").click();
  await expect(row.locator(".preservationLevel")).toHaveText("Vulnerable");
  await reader.close();
  const observer=await pool.visit(path,false,true);
  await expect(observer.locator("#preservationCoverage")).toHaveText("1 of 269 builds checked");
  await observer.locator(".checkEvidence summary").click();
  await expect(observer.locator(".checkEvidence")).toContainText("26,001,684 bytes");
  const checks=pool.relay.published.filter(e=>e.content.startsWith('["checked"'));
  expect(new Set(checks.map(e=>e.id)).size).toBe(1);
  expect(pool.relay.published.every(e=>!e.content.includes("a=candidate"))).toBe(true);
  expect(pool.downloads.slice().sort()).toEqual(["README.txt","fixture.bin","fixture.json"]);
  await host.locator("#stopHost").click();
  await expect(host.locator("#sessionResult")).toContainText("cleared");
  await expect(observer.locator("#preservationCoverage")).toHaveText("0 of 269 builds checked");
  await expect(observer.locator(".checkPeer")).toHaveCount(0);
});

test("dashboard searches the public catalog and never starts a transfer or publication on navigation",async({pool})=>{
  const page=await pool.visit("/#preservation");
  await expect(page.locator("#preservationCoverage")).toHaveText("0 of 269 builds checked");
  await expect(page.locator(".preservationMetric strong")).toHaveText(["269","0","0","0"]);
  await page.keyboard.press("/");
  await expect(page.locator("#preservationSearch")).toBeFocused();
  await page.locator("#preservationSearch").fill("Offline fixture");
  await expect(page.locator(".preservationRow")).toHaveCount(1);
  await page.locator(".preservationRow h3 a").click();
  await expect(page).toHaveURL(/#preservation\/fixture$/);
  await expect(page.locator(".checkPeer")).toHaveCount(0);
  for (const width of [320,375,670,740,985,1280]) {
    await page.setViewportSize({width,height:820});
    expect(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth)).toBe(true);
  }
  await page.locator('.preservationMetric[data-level="1"]').click();
  await expect(page.locator(".preservationRow")).toHaveCount(0);
  await page.locator(".preservationCount button").click();
  await page.locator('#preservationList [data-name="fixture"] .requestBuild').click();
  await expect(page.locator("#poolModel")).toHaveValue("fixture");
  await page.goto("/#preservation/"+restricted);
  await expect(page.locator(".preservationRow")).toHaveCount(0);
  await expect(page.locator("iframe")).toHaveCount(0);
  expect(pool.relay.published).toEqual([]);
  expect(pool.downloads).toEqual([]);
});

test("hitting the volunteer upload cap stops a direct check, wipes storage and signs no receipt",async({pool})=>{
  const provider=await pool.visit("/#pool",true,true);
  const controls=provider.locator("#poolLimits select");
  await expect(controls.first()).toHaveValue("2000000");
  await expect(controls.last()).toHaveValue("1000000000");
  await controls.last().selectOption("10000000");
  const host=await volunteer(provider);
  await expect(host.locator("#uploadMeter")).toContainText("10 MB");
  const reader=await pool.visit("/#pool",true,true);
  await request(reader,fixture.name);
  await expect(host.locator("#checkInfo")).toContainText("Ready for direct checks");
  await reader.goto("/#preservation/fixture");
  await reader.locator(".checkPeer").click();
  await reader.locator("#startCheck").click();
  await expect(host.locator("#sessionResult")).toContainText("Upload limit reached. Temporary hosting files cleared.",{timeout:18000});
  expect(await host.evaluate(async()=>(await indexedDB.databases())
    .some(d=>d.name==="repo.ing.ipfs.session.v1"))).toBe(false);
  expect(pool.relay.published.some(e=>e.content.startsWith('["checked"'))).toBe(false);
  expect(pool.downloads.slice().sort()).toEqual(["README.txt","fixture.bin","fixture.json"]);
});

test("the volunteering browser cannot check itself and a stopped reader leaves no receipt",async({pool})=>{
  const provider=await pool.visit();
  const host=await volunteer(provider);
  await request(provider,fixture.name);
  await expect(host.locator("#checkInfo")).toContainText("Ready");
  await provider.goto("/#preservation/fixture");
  await provider.locator(".checkPeer").click();
  await provider.locator("#startCheck").click();
  await expect(provider.locator("#checkResult")).toContainText("Use a separate device");
  expect(pool.relay.published.filter(e=>e.tags[1][1]==="repo-ing-rtc-v1")).toHaveLength(0);
  const reader=await pool.visit("/#preservation/fixture");
  await reader.locator(".checkPeer").click();
  await reader.locator("#startCheck").click();
  await expect(reader.locator("#startCheck")).toHaveText("Stop check");
  await reader.locator("#startCheck").click();
  await expect(reader.locator("#checkResult")).toContainText("Check stopped");
  await host.locator("#stopHost").click();
  await expect(host.locator("#sessionResult")).toContainText("cleared");
  expect(pool.relay.published.filter(e=>e.content.startsWith('["checked"'))).toHaveLength(0);
  expect(pool.downloads.slice().sort()).toEqual(["README.txt","fixture.bin","fixture.json"]);
});

test("corrupt data over a direct channel fails closed without retrying a gateway",async({pool})=>{
  const provider=await pool.visit("/#pool",true);
  const host=await volunteer(provider);
  await request(provider,fixture.name);
  await expect(host.locator("#checkInfo")).toContainText("Ready");
  await host.evaluate(()=>{
    const send=RTCDataChannel.prototype.send;
    RTCDataChannel.prototype.send=function(data){
      if (data instanceof Uint8Array && data.length===16384) {
        data=data.slice();
        data[0]^=1;
      }
      return send.call(this,data);
    };
  });
  const reader=await pool.visit("/#preservation/fixture",true);
  await reader.locator(".checkPeer").click();
  await reader.locator("#startCheck").click();
  await expect(reader.locator("#checkResult")).toContainText("CID mismatch",{timeout:15000});
  await expect(reader.locator("#preservationCoverage")).toHaveText("0 of 269 builds checked");
  expect(pool.relay.published.filter(e=>e.content.startsWith('["checked"'))).toHaveLength(0);
  expect(pool.downloads.slice().sort()).toEqual(["README.txt","fixture.bin","fixture.json"]);
  await host.locator("#stopHost").click();
  await expect(host.locator("#sessionResult")).toContainText("cleared");
});

test("the dashboard counts each checked key once and shows unavailable on relay loss",async({pool})=>{
  const page=await pool.visit("/#preservation/fixture");
  await expect(page.locator("#preservationStatus")).toContainText("connected");
  // Render-only snapshots exercise every score without publishing a check.
  const snapshots=await page.evaluate(async item=>{
    const {createDashboard}=await import("./preservation-view.js?v=8");
    const render=createDashboard([{...item,publisher:"Example",title:"Fixture",format:"Test",search:"fixture"}],()=>{});
    const now=Math.floor(Date.now()/1000);
    const reports=["a","b","c"].map(pubkey=>({pubkey,name:item.name,state:"verified",checkable:true,created:now}));
    const receipts=reports.map(({name,pubkey})=>({name,host:pubkey,verifier:"d",created:now,bytes:1048621,blocks:6}));
    receipts.push(receipts[0]);
    return [0,1,2,3,4,-1].map(n=>{
      render({ready:n<0?0:1,online:1,requests:[],reports,receipts:receipts.slice(0,n)},item.name);
      return [document.querySelector(".preservationLevel").textContent,document.querySelector(".preservationHealth small")?.textContent || ""];
    });
  },fixture);
  expect(snapshots).toEqual([["At risk","0 checked hosts"],["Vulnerable","1 checked host"],
    ["Replicated","2 checked hosts"],["Resilient","3 checked hosts"],["Resilient","3 checked hosts"],["Unavailable",""]]);
  expect(pool.relay.published).toEqual([]);
  expect(pool.downloads).toEqual([]);
});
