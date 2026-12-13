import {test,expect} from "@playwright/test";

test("pinned simulation signs the browser's HPKE request and reply",async({page,baseURL})=>{
 const external=[],packets=[],prompt="Unique encrypted check 43 <>& 💬";
 page.on("request",r=>{
   if(!r.url().startsWith(baseURL+"/"))external.push(r.url());
   if(r.url().endsWith("/Generate"))packets.push(r.postDataBuffer());
 });
 await page.goto("/");
 await expect(page.locator("#count")).toHaveText("1 node online",{timeout:15000});
 await page.locator("#prompt").fill(prompt);
 await page.locator("#send").click();
 await expect(page.getByText("Send to this provider?")).toBeVisible();
 expect(packets).toHaveLength(0);
 await page.locator("dialog").getByRole("button",{name:"Send message"}).click();
 const proof=page.locator(".proof");
 await expect(proof).toContainText("Test receipt",{timeout:15000});
 expect(packets).toHaveLength(1);
 expect(packets[0].length).toBeGreaterThan(100);
 expect(packets[0].includes(Buffer.from("Unique encrypted check 43"))).toBe(false);
 await page.setViewportSize({width:390,height:844});
 await proof.click();
 await expect(page.getByText("Signed simulation · excluded from production")).toBeVisible();
 expect(await page.evaluate(()=>document.documentElement.scrollWidth)).toBe(390);
 expect(external).toEqual([]);
});
