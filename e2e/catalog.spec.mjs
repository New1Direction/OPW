import { item as fixture, payload, readme } from "../browser-host/fixture.mjs";
import {test as base,expect} from "@playwright/test";
import {readFileSync} from "node:fs";
import {createHash} from "node:crypto";

const read=name=>JSON.parse(readFileSync(new URL("../docs/"+name,import.meta.url),"utf8"));
const models=read("models.json"), entries=read("ipfs.json");
const available=entries.filter(e=>!e.conditional);

// Inspect links without following them. Block external requests even in popups.
const test=base.extend({
  context:async({context,baseURL},use)=>{
    const blocked=[];
    await context.route("**/*",route=>{
      const url=new URL(route.request().url());
      if(url.origin===baseURL && !/\.(gguf|ggml|safetensors|bin)$/i.test(url.pathname)) return route.continue();
      blocked.push(url.href);
      return route.abort();
    });
    await use(context);
    expect(blocked).toEqual([]);
  }
});

async function checkDownload(page,file){
  const modal=page.locator("#modal");
  await expect(modal.locator("button.gateway")).toHaveAttribute("data-source",
    "https://ipfs.filebase.io/ipfs/"+file.cid+"?download=true&filename="+encodeURIComponent(file.path));
  await expect(modal).toContainText(file.sha256);
  await expect(modal).toContainText("ipfs get");
  await expect(modal).toContainText(file.cid);
}

async function checkHostLink(page,entry){
  await page.locator("#modal a[href='#host']").click();
  await expect(page).toHaveURL(/#host$/);
  await expect(page.locator('.bundle[data-name="'+entry.name+'"] input')).toBeChecked();
  await page.locator("#review").click();
  await expect(page.locator("#modal")).toContainText("ipfs pin add "+entry.folder);
  await expect(page.locator("#modal")).toContainText("ipfs pin add "+entry.manifest);
}

test("Hugging Face remains the default, with mirrors only for exact GGUF matches",async({page})=>{
  await page.goto("/");
  await expect(page.locator("#ipfsFilter")).toBeVisible();
  await expect(page.locator(".card button.download[data-source^='https://huggingface.co/']")).toHaveCount(18);
  const mirrors=available.flatMap(entry=>entry.files.map(file=>({entry,file})));
  let count=0;
  for(const model of models){
    const card=page.locator('.card[data-model="'+model.id+'"]');
    const matches=model.files.map(f=>mirrors.find(({file})=>
      file.sha256===f.sha256 && file.bytes===f.bytes && file.path===f.name));
    if(!matches.some(Boolean)){
      await expect(card.locator(".ipfs")).toHaveCount(0);
      continue;
    }
    for(const [index,match] of matches.entries()){
      if(matches.length>1) await card.locator("select").selectOption(model.files[index].name);
      await expect(card.locator(".ipfs")).toHaveCount(match?1:0);
      if(!match) continue;
      await card.locator(".ipfs").click();
      await checkDownload(page,match.file);
      await page.keyboard.press("Escape");
      count++;
    }
  }
  expect(count).toBe(5);
  await page.locator('.card[data-model="gemma-4-12b"] .ipfs').click();
  await checkHostLink(page,available.find(e=>e.name==="gemma-4-12b"));
});

test("archive search opens all files, including individual weight shards",async({page})=>{
  await page.goto("/");
  await page.locator("#ipfsFilter").click();
  await expect(page).toHaveURL(/#ipfs$/);
  await expect(page.locator("#archiveCount")).toContainText("297");
  await expect(page.locator("#entries .entry")).toHaveCount(24);
  const entry=available.find(e=>e.name==="acestep-5hz-lm-4b-safetensors");
  await page.locator("#archiveQuery").fill(entry.name);
  await page.locator('.entry[data-name="'+entry.name+'"] .getFiles').click();
  const pick=page.locator("#filePick");
  await expect(pick.locator("option")).toHaveCount(entry.files.length);
  const weights=entry.files.filter(f=>f.role==="weights");
  await checkDownload(page,weights[0]);
  await pick.selectOption({index:1});
  await checkDownload(page,weights[1]);
  await checkHostLink(page,entry);
});

test("script warnings follow the folder through file selection and alternate gateway verification",async({page})=>{
  const entry=available.find(item=>item.files.some(f=>f.path.endsWith(".py")));
  const script=entry.files.find(f=>f.path.endsWith(".py"));
  await page.goto("/#ipfs");
  await page.locator("#archiveQuery").fill(entry.name);
  const row=page.locator('.entry[data-name="'+entry.name+'"]');
  await expect(row.locator(".scriptRisk")).toContainText("Folder contains scripts");
  await row.locator(".getFiles").click();
  await page.locator("#filePick").selectOption(script.path);
  await expect(page.locator(".chosenFile .scriptRisk")).toContainText("This file is a script");
  await page.locator(".alternativeSource").first().click();
  await expect(page.locator("#verifyDialog .scriptRisk")).toContainText("Folder contains scripts");
  await expect(page.locator("#verifyDialog .expectedHash")).toHaveText(script.sha256);
  await page.keyboard.press("Escape");
  await expect(page.locator("#modal")).toBeVisible();
});

test("all registry entries are reachable, unique and filterable",async({page})=>{
  await page.setViewportSize({width:375,height:812});
  await page.goto("/#ipfs");
  await expect(page.locator("#archiveCount")).toContainText("297");
  const names=[];
  for(let i=0;i<Math.ceil(entries.length/24);i++){
    if(i) await page.locator("#next").click();
    names.push(...await page.locator(".entry").evaluateAll(rows=>rows.map(r=>r.dataset.name)));
    expect(await page.evaluate(()=>document.documentElement.scrollWidth)).toBe(375);
  }
  expect(names.sort()).toEqual(entries.map(e=>e.name).sort());
  await page.locator("#access").selectOption("conditional");
  await expect(page.locator("#archiveCount")).toHaveText("28 entries");
  await expect(page.locator(".entry .getFiles:not(.restricted)")).toHaveCount(0);
  await page.locator("#access").selectOption("public");
  await page.locator("#formats").getByText("safetensors").click();
  await expect(page.locator("#archiveCount")).toHaveText("112 entries");
});

test("conditional entries require license review and reject unrelated CIDs",async({page})=>{
  const restricted=entries.filter(e=>e.conditional);
  expect(restricted).toHaveLength(28);
  expect(restricted.every(e=>!e.folder && !e.manifest && e.files.every(f=>!f.cid))).toBe(true);
  await page.goto("/#ipfs");
  await page.locator("#archiveQuery").fill("lfm3-1.7b");
  await page.locator('.entry[data-name="lfm3-1.7b"] .getFiles').click();
  const modal=page.locator("#modal");
  await expect(modal.locator('a[href^="https://6529.io/ai/models/pinned"]').first()).toBeVisible();
  await expect(modal.locator("button.gateway")).toHaveCount(0);
  // A public entry's valid-looking pair must not unlock another entry.
  await modal.locator("#folderInput").fill(available[0].folder);
  await modal.locator("#manifestInput").fill(available[0].manifest);
  await modal.locator("#checkPair").click();
  await expect(modal.locator("[role=status]")).toContainText("do not match");
  await expect(modal).toBeVisible();
  await expect(modal.locator("button.gateway")).toHaveCount(0);
  await expect(modal).not.toContainText("ipfs pin add");
  await expect(modal.locator("a[href='#host']")).toHaveCount(0);
});

test("synthetic conditional pair is checked locally and only for this load",async({page,baseURL})=>{
  // Replace a single row with a test-only pair. Never fetch IDs from an
  // access-controlled service or follow a link to a model file.
  const mock=structuredClone(entries);
  const entry=mock.find(e=>e.conditional);
  const folder="bafybei"+"a".repeat(52),manifest="bafkrei"+"a".repeat(52);
  const hash=(data,encoding)=>createHash("sha256").update(data).digest(encoding);
  entry.pairHash=hash(folder+"\n"+manifest,"hex");
  const body=JSON.stringify(mock);
  const source=readFileSync(new URL("../docs/ipfs.js",import.meta.url),"utf8");
  await page.route(baseURL+"/ipfs.json*",r=>r.fulfill({contentType:"application/json",body}));
  await page.route(baseURL+"/ipfs.js?*",r=>r.fulfill({contentType:"application/javascript",
    body:source.replace(/integrity:"sha256-[^"]+"/,'integrity:"sha256-'+hash(body,"base64")+'"')}));
  await page.goto("/#ipfs");
  const open=async()=>{
    await page.locator("#archiveQuery").fill(entry.name);
    await page.locator('.entry[data-name="'+entry.name+'"] .getFiles').click();
  };
  await open();
  await page.locator("#folderInput").fill(folder);
  await page.locator("#manifestInput").fill(manifest);
  await page.locator("#checkPair").click();
  await expect(page.locator("#modal [role=status]")).toContainText("Confirm");
  await page.locator("#modal .confirm input").check();
  await page.locator("#checkPair").click();
  await expect(page.locator("#modal .gateway")).toHaveAttribute("data-source",new RegExp("/ipfs/"+folder+"/"));
  await checkHostLink(page,{...entry,folder,manifest});
  await page.goto("/?reload=1#ipfs");
  await open();
  await expect(page.locator("#folderInput")).toHaveValue("");
  await expect(page.locator("#modal .gateway")).toHaveCount(0);
});

test("mobile planner budgets include complete shared folders and deduplicate pin commands",async({page})=>{
  await page.setViewportSize({width:390,height:844});
  await page.goto("/");
  await page.locator("#helpHost").click();
  await expect(page).toHaveURL(/#host$/);
  await expect(page.locator(".bundle")).toHaveCount(297);
  await expect(page.locator(".bundle input[type=checkbox]")).toHaveCount(269);
  await page.locator("#hostQuery").fill("gemma-4-12b");
  await expect(page.locator('.bundle[data-name="gemma-4-12b"]')).toBeVisible();
  await expect(page.locator('.bundle[data-name="smollm2-360m"]')).toBeHidden();
  await page.locator("#hostQuery").clear();
  const budgets=[1,10,100,1000,6000];
  const chosen=page.locator(".bundle:has(input:checked)");
  for(const [index,gb] of budgets.entries()){
    await page.locator("#budgets button").nth(index).click();
    const names=await chosen.evaluateAll(rows=>rows.map(row=>row.dataset.name));
    const selected=available.filter(e=>names.includes(e.name));
    expect(selected.length).toBeGreaterThan(0);
    expect(selected).toHaveLength(names.length);
    const folders=new Map(selected.map(e=>[e.folder,e.folderBytes]));
    const bytes=[...folders.values(),...selected.map(e=>e.manifestBytes)].reduce((a,b)=>a+b,0);
    expect(bytes).toBeLessThanOrEqual(gb*1e9);
  }
  const review=page.locator("#review");
  await page.locator("#clearBundles").click();
  await expect(review).toBeDisabled();
  await page.locator("#allPublic").click();
  await expect(chosen).toHaveCount(269);
  await review.click();
  const code=page.locator("#modal .copyLine code");
  await expect(code.first()).toBeVisible();
  const lines=(await code.allTextContents()).join("\n").split("\n").filter(Boolean);
  const ids=new Set(available.flatMap(e=>[e.folder,e.manifest]));
  expect(lines).toHaveLength(472);
  expect(lines.sort()).toEqual([...ids].map(cid=>"ipfs pin add "+cid).sort());
  expect(await page.evaluate(()=>document.documentElement.scrollWidth)).toBe(390);
});

for(const fault of ["unavailable","mismatched","unsafe"]){
  test("catalog keeps direct downloads with "+fault+" IPFS metadata",async({page,baseURL})=>{
    await page.route(baseURL+"/ipfs.json*",route=>{
      if(fault==="unavailable") return route.fulfill({status:503});
      const rows=structuredClone(entries);
      const first=rows.find(e=>!e.conditional);
      if(fault==="unsafe") first.folder+="; exit";
      else first.files[0].sha256="0".repeat(64);
      return route.fulfill({json:rows});
    });
    await page.goto("/");
    await expect(page.locator(".card button.download[data-source^='https://huggingface.co/']")).toHaveCount(models.length);
    await expect(page.locator(".card .ipfs:visible")).toHaveCount(0);
    await page.locator("#helpHost").click();
    await expect(page.locator("#hostError")).toBeVisible();
    await expect(page.locator("#review")).toBeHidden();
  });
}

test("the catalog can control a separate window and Stop clears its database",async({page,context,baseURL})=>{
  // Hold a synthetic response before any data can reach a public peer.
  let started;
  const requested=new Promise(resolve=>{started=resolve;});
  let release;
  const hold=new Promise(resolve=>{release=resolve;});
  await context.route("https://raw.githubusercontent.com/6529-Collections/6529-ai/**",async r=>{
    started();
    await hold;
    await r.abort().catch(()=>{});
  });
  await page.goto("/#host");
  await expect(page.locator("#startHost")).toBeEnabled();
  await expect(page.locator(".bundle input:checked")).toHaveCount(1);
  await expect(page.locator("#startLabel")).toContainText("26 MB");
  await expect(page.locator("iframe")).toHaveCount(0);
  await expect(page.locator("#windowHost")).toBeChecked();
  const [host]=await Promise.all([page.waitForEvent("popup"),page.locator("#startHost").click()]);
  try {
    await requested;
    await expect(host.locator("#sessionPanel")).toBeVisible();
    await expect(page.locator("#sessionInfo")).toContainText("You can close");
    await expect(page.locator("iframe")).toHaveCount(0);
    await expect(page.locator("#sessionPanel")).toBeVisible();
    const second=await context.newPage();
    await second.goto(baseURL+"/#host");
    await second.locator("#inlineHost").check();
    await second.locator("#startHost").click();
    await expect(second.locator("#sessionResult")).toContainText("Another tab");
    await second.close();
    await page.locator("#all").click();
    await expect(page.locator("#sessionNotice")).toBeVisible();
    await page.locator("#quickStop").click();
    await page.locator("#helpHost").click();
    await expect(page.locator("#sessionResult")).toContainText("cleared");
    await expect(host.locator("#sessionResult")).toContainText("cleared");
    await expect(page.locator("iframe")).toHaveCount(0);
    expect(await page.evaluate(async()=>(await indexedDB.databases())
      .some(d=>d.name==="repo.ing.ipfs.session.v1"))).toBe(false);
  } finally { release(); }
});

test("browser host detects a corrupt manifest before requesting any weights",async({page})=>{
  let count=0;
  await page.route("https://raw.githubusercontent.com/6529-Collections/6529-ai/**",r=>{
    count++;
    const item=available.find(e=>r.request().url().endsWith("/"+e.name+".json"));
    return r.fulfill({headers:{"access-control-allow-origin":"*"},body:"x".repeat(item.manifestBytes)});
  });
  await page.goto("/#host");
  await page.locator("#inlineHost").check();
  await page.locator("#startHost").click();
  await expect(page.locator("#sessionResult")).toContainText("Manifest verification failed");
  expect(count).toBe(1);
  await expect(page.locator("iframe")).toHaveCount(0);
  await expect(page.locator("#startHost")).toBeEnabled();
});

test("storage quota and invalid budgets stop a session before requests",async({page})=>{
  await page.addInitScript(()=>{
    Object.defineProperty(navigator.storage,"estimate",{value:async()=>({quota:100000,usage:2000})});
  });
  await page.goto("/#host");
  await page.locator("#inlineHost").check();
  await page.locator("#startHost").click();
  await expect(page.locator("#sessionResult")).toContainText("Not enough browser storage");
  await expect(page.locator("iframe")).toHaveCount(0);
  await page.locator("#customGB").fill("0");
  await expect(page.locator("#startHost")).toBeDisabled();
  await page.locator("#clearBundles").click();
  await expect(page.locator("#startHost")).toBeDisabled();
});

async function serveOffline(context,baseURL,hold=Promise.resolve()) {
  // Use the deployed bundle with its default transports. Deny all peer traffic,
  // including WebRTC ICE and WebSockets, and supply the entire folder in memory.
  await context.addInitScript(()=>{
    window.RTCPeerConnection=class extends RTCPeerConnection {
      constructor(config) { super({...config,iceServers:[]}); }
      setRemoteDescription() { return Promise.reject(new Error("Offline test")); }
    };
  });
  await context.routeWebSocket("**/*",socket=>socket.close());
  await context.route(/^https:\/\/(dns\.google|cloudflare-dns\.com|delegated-ipfs\.dev)\//,r=>r.abort());
  const rows=structuredClone(entries);
  Object.assign(rows.find(e=>e.name==="yolos-tiny"),fixture,{title:"Offline fixture"});
  const body=JSON.stringify(rows);
  const integrity="sha256-"+createHash("sha256").update(body).digest("base64");
  const client=readFileSync(new URL("../docs/ipfs.js",import.meta.url),"utf8")
    .replace(/sha256-[a-zA-Z0-9+/]+=*/,integrity);
  await context.route(baseURL+"/ipfs.js?*",r=>r.fulfill({contentType:"text/javascript",body:client}));
  await context.route(baseURL+"/ipfs.json*",r=>r.fulfill({contentType:"application/json",body}));
  const files=new Map([["fixture.json","{}"],["README.txt",readme],["fixture.bin",payload]]);
  const serve=async r=>{
    await hold;
    return r.fulfill({headers:{"access-control-allow-origin":"*"},
      body:files.get(new URL(r.request().url()).pathname.split("/").at(-1))});
  };
  await context.route("https://raw.githubusercontent.com/6529-Collections/6529-ai/**/fixture.json",serve);
  await context.route("https://ipfs.6529.io/ipfs/"+fixture.folder+"/**",serve);
}

test("bundled host verifies an offline fixture and waits for peers without claiming to share",async({page,context,baseURL})=>{
  await serveOffline(context,baseURL);
  await page.goto("/#host");
  await expect(page.locator("#selectionTitle")).toContainText("Offline fixture");
  await page.locator("#inlineHost").check();
  await page.locator("#startHost").click();
  await expect(page.locator("#sessionTitle")).toHaveText("Waiting for peers");
  await expect(page.locator("#sessionDetail")).toContainText("0 of 3 IDs announced");
  await page.locator("#stopHost").click();
  await expect(page.locator("#sessionResult")).toContainText("cleared");
  expect(await page.evaluate(async()=>(await indexedDB.databases())
    .some(d=>d.name==="repo.ing.ipfs.session.v1"))).toBe(false);
});

test("closing the catalog during a download leaves the window in charge",async({page,context,baseURL})=>{
  let release;
  await serveOffline(context,baseURL,new Promise(resolve=>{ release=resolve; }));
  await page.goto("/#host");
  const [host]=await Promise.all([page.waitForEvent("popup"),page.locator("#startHost").click()]);
  await expect(page.locator("#sessionInfo")).toContainText("You can close");
  await expect(host.locator("#windowModel")).toHaveText("Offline fixture");
  expect(host.url()).toBe(baseURL+"/host-window.html");
  await page.close();
  release();
  await expect(host.locator("#sessionTitle")).toHaveText("Waiting for peers");
  await expect(host.locator("#sessionDetail")).toContainText("0 of 3 IDs announced");
  expect(await host.evaluate(()=>window.opener===null)).toBe(true);
  const other=await context.newPage();
  await other.goto(baseURL+"/#host");
  await other.locator("#inlineHost").check();
  await other.locator("#startHost").click();
  await expect(other.locator("#sessionResult")).toContainText("Another tab");
  await expect(host.locator("#sessionPanel")).toBeVisible();
  await host.locator("#stopHost").click();
  await expect(host.locator("#sessionResult")).toContainText("cleared");
  expect(await other.evaluate(async()=>(await indexedDB.databases())
    .some(d=>d.name==="repo.ing.ipfs.session.v1"))).toBe(false);
  await host.locator("#closeWindow").click();
  await expect.poll(()=>host.isClosed()).toBe(true);
});

test("opening the host by URL or reloading it cannot start or restore a session",async({page,context,baseURL})=>{
  await page.goto("/host-window.html?start=true#host");
  await expect(page.locator("#sessionResult")).toContainText("No active session");
  await expect(page.locator("iframe")).toHaveCount(0);
  await serveOffline(context,baseURL);
  await page.goto("/#host");
  const [host]=await Promise.all([page.waitForEvent("popup"),page.locator("#startHost").click()]);
  await expect(host.locator("#sessionTitle")).toHaveText("Waiting for peers");
  await host.reload();
  await expect(host.locator("#sessionResult")).toContainText("No active session");
  await expect(host.locator("iframe")).toHaveCount(0);
  await expect(page.locator("#sessionResult")).toContainText("Sharing ended");
  await expect(page.locator("#startHost")).toBeEnabled();
});

test("a blocked popup leaves downloading off and offers inline hosting",async({page,context,baseURL})=>{
  await serveOffline(context,baseURL);
  await page.addInitScript(()=>{ window.open=()=>null; });
  await page.goto("/#host");
  await page.locator("#startHost").click();
  await expect(page.locator("#sessionResult")).toContainText("Host window blocked");
  await expect(page.locator("iframe")).toHaveCount(0);
  await page.locator("#inlineHost").check();
  await page.locator("#startHost").click();
  await expect(page.locator("#sessionTitle")).toHaveText("Waiting for peers");
  await page.locator("#stopHost").click();
  await expect(page.locator("#sessionResult")).toContainText("cleared");
});

test("IPFS app exports an import list with one CID per line and no duplicates",async({page,context})=>{
  await page.goto("/#host");
  // Read just the in-memory list. No disk download or local node access.
  await page.evaluate(()=>{
    const makeURL=URL.createObjectURL.bind(URL);
    URL.createObjectURL=blob=>{
      window.list=blob.text();
      return makeURL(blob);
    };
    document.addEventListener("click",e=>{
      if (e.target.download) {
        window.listName=e.target.download;
        e.preventDefault();
      }
    },true);
  });
  await page.locator("#appHost").check();
  await page.locator("#allPublic").click();
  await expect(page.locator("#pinCount")).toHaveText("472 items");
  await expect(page.locator("#startHost")).toHaveText("Download IPFS list");
  await page.locator("#startHost").click();
  expect(await page.evaluate(()=>window.listName)).toBe("repo-ing-ipfs.txt");
  const list=(await page.evaluate(()=>window.list)).split("\n");
  expect(list.sort()).toEqual([...new Set(available.flatMap(e=>[e.folder,e.manifest]))].sort());
  await expect(page.locator("iframe")).toHaveCount(0);
  expect(context.pages()).toHaveLength(1);
});

const torrents=read("torrents.json");
test("torrent handoffs expose only catalog-matched public magnets and explicit sources",async({page})=>{
  await page.goto("/#host");
  await page.locator("#torrentTab").click();
  await expect(page.locator(".seedRow")).toHaveCount(torrents.builds.length);
  await expect(page.locator("#seedDate")).toHaveAttribute("datetime",torrents.observed);
  for(const b of torrents.builds) {
    const item=available.find(e=>e.name===b.name);
    expect(item.code).toBe(false);
    const row=page.locator('.seedRow[data-name="'+b.name+'"]');
    // Never follow these links. No operating system handler or P2P network.
    const magnet=new URL(await row.locator(".magnet").getAttribute("href"));
    expect(magnet.protocol).toBe("magnet:");
    const xt=["urn:btih:"+b.v1];
    if(b.v2) xt.push("urn:btmh:1220"+b.v2);
    expect(magnet.searchParams.getAll("xt")).toEqual(xt);
    expect(magnet.searchParams.getAll("tr")).toEqual(["udp://tracker.pirateface.co:6969/announce"]);
    expect(magnet.searchParams.getAll("ws")).toEqual(b.webseed?
      ["https://pirateface.co/api/ws/"+item.repo+"/"+b.revision+"/"]:[]);
    expect([...magnet.searchParams.keys()].every(k=>["dn","xt","tr","ws"].includes(k))).toBe(true);
    expect(magnet.searchParams.get("dn")).toBe(item.name);
    await expect(row.locator(".seedCount")).toHaveText(b.seeds+(b.seeds===1?" seeder":" seeders"));
    await expect(row.locator('a[href^="https://pirateface.co/"]')).toHaveAttribute("href","https://pirateface.co/"+item.repo);
    await expect(row.locator('a[href^="https://huggingface.co/"]')).toHaveAttribute("href","https://huggingface.co/"+b.source+"/tree/"+b.revision);
    expect(await row.locator(".seedDetails code").allTextContents()).toEqual([magnet.href,...item.files.map(f=>f.sha256)]);
  }
  await page.locator("#seedOrder").selectOption("fewest");
  const counts=(await page.locator(".seedCount").allTextContents()).map(t=>parseInt(t,10));
  expect(counts).toEqual([...counts].sort((a,b)=>a-b));
  await expect(page.locator("iframe")).toHaveCount(0);
});

test("host invitations strip query data and never start a download",async({page,baseURL,context})=>{
  await page.addInitScript(()=>{
    Object.defineProperty(navigator,"clipboard",{value:{writeText:async value=>{window.copied=value;}}});
  });
  const name=torrents.builds[0].name;
  await page.goto("/?ref=private#host/"+name);
  await expect(page.locator(".bundle:has(input:checked)")).toHaveAttribute("data-name",name);
  await page.locator("#hostInvite .invite").click();
  expect(await page.evaluate(()=>window.copied)).toBe(baseURL+"/#host/"+name);
  await page.locator("#hostInvite a").click();
  await expect(page.locator(".seedRow")).toHaveCount(1);
  await page.locator(".seedRow .invite").click();
  expect(await page.evaluate(()=>window.copied)).toBe(baseURL+"/#seed/"+name);
  await page.setViewportSize({width:360,height:800});
  await page.locator(".seedRow summary").click();
  expect(await page.evaluate(()=>document.documentElement.scrollWidth)).toBe(360);
  await page.locator(".seedRow a[href^='#host/']").click();
  await expect(page.locator("#planner")).toBeVisible();
  await expect(page.locator("iframe")).toHaveCount(0);
  expect(context.pages()).toHaveLength(1);
});

test("bad invitation targets and conditional IDs cannot create new handoffs",async({page})=>{
  const restricted=entries.find(e=>e.conditional).name;
  for(const name of [restricted,"unknown","yolos-tiny/invalid"]) {
    await page.goto("/#host/"+name);
    await expect(page.locator("#inviteError")).toBeVisible();
    await expect(page.locator("#startHost")).toBeHidden();
    await page.goto("/#seed/"+name);
    await expect(page.locator("#seedState")).toContainText("No reviewed torrent");
    await expect(page.locator("a.magnet")).toHaveCount(0);
  }
  await expect(page.locator("iframe")).toHaveCount(0);
});

test("tampered torrent metadata is isolated from browser hosting",async({page,baseURL})=>{
  const bad=structuredClone(torrents);
  bad.builds[0].v1="0".repeat(40);
  await page.route(baseURL+"/torrents.json*",r=>r.fulfill({json:bad}));
  await page.goto("/#seed");
  await expect(page.locator("#seedState")).toContainText("unavailable");
  await expect(page.locator("a.magnet")).toHaveCount(0);
  await page.locator("#ipfsTab").click();
  await expect(page.locator("#startHost")).toBeEnabled();
});
