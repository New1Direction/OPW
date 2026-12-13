import {test as base,expect} from "@playwright/test";
import {readFileSync} from "node:fs";

const read=name=>JSON.parse(readFileSync(new URL("../docs/"+name,import.meta.url),"utf8"));
const models=read("models.json"), bundles=read("ipfs.json");

// Inspect links without following them. Block external requests even in popups.
const test=base.extend({
  context:async({context,baseURL},use)=>{
    const blocked=[];
    await context.route("**/*",route=>{
      const url=new URL(route.request().url());
      if(url.origin===baseURL && !/\.gguf$/i.test(url.pathname)) return route.continue();
      blocked.push(url.href);
      return route.abort();
    });
    await use(context);
    expect(blocked).toEqual([]);
  }
});

test("IPFS filters by exact GGUF and keeps Hugging Face as the default",async({page})=>{
  await page.goto("/");
  await expect(page.locator(".card")).toHaveCount(models.length);
  await expect(page.locator(".card a.download[href^='https://huggingface.co/']")).toHaveCount(models.length);
  await page.locator("#ipfsFilter").click();
  await expect(page).toHaveURL(/#ipfs$/);
  await expect(page.locator(".card")).toHaveCount(bundles.length);
  const modal=page.locator("#modal");
  for(const pin of bundles){
    const m=models.find(m=>m.id===pin.id);
    const f=m.files.find(f=>f.sha256===pin.sha256 && f.bytes===pin.bytes);
    const card=page.locator('.card[data-model="'+m.id+'"]');
    const file=encodeURIComponent(f.name);
    await card.locator("button.download.ipfs").click();
    await expect(modal.locator("a[href^='https://huggingface.co/']")).toHaveAttribute("href",
      "https://huggingface.co/"+m.repo+"/resolve/"+m.revision+"/"+file+"?download=true");
    await expect(modal.locator("a.gateway")).toHaveAttribute("href",
      "https://ipfs.filebase.io/ipfs/"+pin.cid+"?download=true&filename="+file);
    await expect(modal).toContainText(pin.sha256);
    await expect(modal).toContainText("ipfs get");
    await expect(modal).toContainText(pin.cid);
    await page.keyboard.press("Escape");
  }
  await page.reload();
  await expect(page.locator(".card")).toHaveCount(bundles.length);
});

test("changing quantization updates the mirror and Help host selects that model",async({page})=>{
  await page.goto("/");
  await expect(page.locator("#ipfsFilter")).toBeVisible();
  const model=models.find(m=>m.files.length>1 && bundles.some(b=>b.id===m.id));
  const pin=bundles.find(b=>b.id===model.id);
  const card=page.locator('.card[data-model="'+model.id+'"]');
  for(const file of model.files){
    await card.locator("select").selectOption(file.name);
    await expect(card.locator(".ipfs")).toHaveCount(file.sha256===pin.sha256?1:0);
  }
  await card.locator("select").selectOption(model.files.find(f=>f.sha256===pin.sha256).name);
  await card.locator(".ipfs").click();
  await page.locator("#modal a[href='#host']").click();
  await expect(page.locator("#bundles input:checked")).toHaveCount(1);
  await page.locator("#review").click();
  await expect(page.locator("#modal code")).toContainText(pin.folder);
});

test("Help host budgets cover complete folders and manifests on mobile",async({page})=>{
  await page.setViewportSize({width:390,height:844});
  await page.goto("/");
  await page.locator("#helpHost").click();
  await expect(page).toHaveURL(/#host$/);
  const boxes=page.locator("#bundles input[type=checkbox]"),review=page.locator("#review");
  await expect(boxes).toHaveCount(bundles.length);
  for(const budget of [1,5,10,20,40]){
    await page.locator("#budgets").getByRole("button",{name:budget+" GB",exact:true}).click();
    let free=budget*1e9;
    const selected=bundles.filter(b=>{
      if(b.total>free) return false;
      free-=b.total;
      return true;
    });
    await expect(page.locator("#bundles input:checked")).toHaveCount(selected.length);
    await review.click();
    const code=page.locator("#modal .copyLine code");
    await expect(code.first()).toBeVisible();
    const lines=(await code.allTextContents()).join("\n").split("\n").filter(Boolean);
    expect(lines).toEqual(selected.flatMap(b=>["ipfs pin add "+b.folder,"ipfs pin add "+b.manifest]));
    expect(await page.evaluate(()=>document.documentElement.scrollWidth)).toBe(390);
    await page.keyboard.press("Escape");
  }
  await page.locator("#budgets").getByRole("button",{name:"1 GB",exact:true}).click();
  await boxes.last().check();
  await expect(review).toBeDisabled();
  await boxes.last().uncheck();
  await boxes.first().uncheck();
  await expect(review).toBeDisabled();
});

for(const fault of ["unavailable","mismatched","unsafe"]){
  test("catalog keeps only direct downloads with "+fault+" IPFS metadata",async({page,baseURL})=>{
    await page.route(baseURL+"/ipfs.json*",route=>{
      if(fault==="unavailable") return route.fulfill({status:503});
      const patch=fault==="unsafe" ? {folder:bundles[0].folder+"; exit"} : {sha256:"0".repeat(64)};
      return route.fulfill({json:bundles.map(b=>({...b,...patch}))});
    });
    await page.goto("/");
    await expect(page.locator(".card a.download[href^='https://huggingface.co/']")).toHaveCount(models.length);
    await expect(page.locator(".card .ipfs:visible")).toHaveCount(0);
    await page.locator("#helpHost").click();
    await expect(page.locator("#hostError")).toBeVisible();
    await expect(page.locator("#review")).toBeHidden();
  });
}
