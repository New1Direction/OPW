import { test, expect } from "@playwright/test";
import { fileURLToPath } from "node:url";

// Route the whole site from disk and replace the IPFS frame with a metadata
// observer. These tests cannot request weights or send live relay events.
const frame=`
  window.addEventListener("message",({data,ports:[port]})=>{
    window.selection=data.items.map(e=>[e.name,e.selected,e.folderBytes+e.manifestBytes]);
    port.onmessage=()=>port.postMessage({phase:"closed"});
    for (const phase of ["ready","connecting"]) port.postMessage({phase});
  },{once:true});
`;
const origin="http://localhost";
const url=origin+"/#pool/yolos-tiny";
const root=new URL("../docs/",import.meta.url);

async function harness(context,active) {
  const sent=[],blocked=[];
  await context.addInitScript(active=>{
    Date.now=()=>Date.UTC(2026,11,active?13:15,20);
    window.RTCPeerConnection=class { constructor(){ throw new Error("No live peer connections"); } };
  },active);
  await context.routeWebSocket("**/*",socket=>{
    socket.onMessage(value=>{
      const [type,arg]=JSON.parse(value);
      if (type==="REQ") socket.send(JSON.stringify(["EOSE",arg]));
      if (type==="EVENT") {
        sent.push(JSON.parse(arg.content));
        socket.send(JSON.stringify(["OK",arg.id,true]));
      }
    });
  });
  await context.route("**/*",route=>{
    const request=new URL(route.request().url());
    const path=request.pathname.slice(1)||"index.html";
    if (request.origin!==origin || !/^[a-zA-Z0-9_./-]+$/.test(path) || path.includes("..") || path.startsWith("/")) {
      blocked.push(request.origin+request.pathname);
      return route.abort();
    }
    if (path==="host-session.min.js") return route.fulfill({contentType:"text/javascript",body:frame});
    return route.fulfill({path:fileURLToPath(new URL(path,root))});
  });
  return {sent,blocked};
}

for (const active of [true,false]) {
  test("direct invitation requires a click and selects only YOLOS Tiny "+(active?"during the pilot":"after expiry"),async({context,page})=>{
    const {sent,blocked}=await harness(context,active);
    await page.goto(url);
    const button=page.getByRole("button",{name:"Host YOLOS Tiny"});
    await expect(button).toBeEnabled();
    await expect(page.locator("#pilotWindow")).toBeVisible({visible:active});
    await expect(page.locator("#poolBudget")).toBeHidden();
    await page.locator("#volunteerStorage").evaluate(b=>b.click());
    expect(sent).toEqual([]);
    expect(context.pages()).toHaveLength(1);
    await expect(page.locator("#poolQueue")).toBeHidden();
    const [host]=await Promise.all([page.waitForEvent("popup"),button.click()]);
    await expect(host.locator("#checkInfo")).toContainText("Ready");
    const session=host.frames().find(f=>f.url().endsWith("/host-session.html"));
    expect(await session.evaluate(()=>window.selection)).toEqual([["yolos-tiny",true,26_001_684]]);
    await expect.poll(()=>sent.some(([s])=>s==="verified")).toBe(true);
    expect(sent.filter(([s])=>s==="verified")[0]).toEqual(["verified","yolos-tiny",active?"rtc1-pilot":"rtc1"]);
    expect(sent.some(([s])=>s==="request")).toBe(false);
    await host.locator("#stopHost").click();
    await expect(host.locator("#sessionResult")).toContainText("cleared");
    await page.goto(origin+"/#pool");
    await expect(page.locator("#poolBudget")).toBeVisible();
    await expect(page.locator("#volunteerStorage")).toHaveText("Volunteer up to 100 MB");
    expect(blocked).toEqual([]);
  });
}

test("an automated receipt has a fixed GitHub origin, an ID to compare and no automatic navigation",async({context,page})=>{
  const {sent,blocked}=await harness(context,true);
  await page.goto(origin+"/#preservation/yolos-tiny");
  await page.locator("#relayToggle").click();
  await expect(page.locator("#preservationStatus.online")).toBeVisible();
  await page.evaluate(async()=>{
    const {createDashboard}=await import("./preservation-view.js?v=10");
    const name="yolos-tiny",host="a".repeat(64);
    const item={name,title:"YOLOS Tiny",publisher:"hustvl",search:"yolostiny",format:"safetensors",
      folderBytes:25999288,manifestBytes:2396};
    const render=createDashboard([item],()=>{});
    render({ready:1,requests:[],reports:[{state:"verified",name,pubkey:host,pilot:true,checkable:true}],
      receipts:[{host,name,run:"123456",id:"b".repeat(64),verifier:"c".repeat(64),created:Date.now()/1000,
        bytes:26001684,blocks:32}]},name);
  });
  await page.locator(".checkEvidence summary").click();
  await expect(page.locator(".checkEvidence a")).toHaveAttribute("href","https://github.com/New1Direction/OPW/actions/runs/123456");
  await expect(page.locator(".checkEvidence")).toContainText("b".repeat(64));
  expect(sent).toEqual([]);
  expect(blocked).toEqual([]);
});
