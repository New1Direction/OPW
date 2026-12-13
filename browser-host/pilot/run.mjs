// No npm install, service account, cache, artifact or model URL. Only a
// public GitHub-hosted CI runner may exercise the real volunteer protocol.
import { createHash } from "node:crypto";
import { createServer } from "node:http";
import { spawn } from "node:child_process";
import { tmpdir } from "node:os";
import { appendFile, mkdtemp, readFile, rm } from "node:fs/promises";
import { once } from "node:events";
import { catalogSHA, selectBuild, deadline, digest, runID, bytes, blocks } from "./limits.js";

const env=process.env,run=env.GITHUB_RUN_ID;
if (process.platform!=="linux" || env.GITHUB_ACTIONS!=="true" || env.RUNNER_ENVIRONMENT!=="github-hosted" ||
    env.GITHUB_REPOSITORY!=="New1Direction/OPW" || env.GITHUB_REPOSITORY_ID!=="1495242513" ||
    env.GITHUB_REF!=="refs/heads/main" || env.PILOT_VISIBILITY!=="public" ||
    env.GITHUB_WORKFLOW_REF!=="New1Direction/OPW/.github/workflows/yolos-integration.yml@refs/heads/main" ||
    !["schedule","workflow_dispatch","push"].includes(env.GITHUB_EVENT_NAME) || !runID(run))
  throw new Error("Live transfers are restricted to the public OPW integration workflow.");

async function runBrowser(item) {
  const assets=new Map();
  for (const path of ["check.js","limits.js","page.js","../../docs/direct.min.js","../../docs/pool-wire.min.js"])
    assets.set("/"+path.split("/").at(-1),await readFile(new URL(path,import.meta.url)));
  const profile=await mkdtemp(tmpdir()+"/opw-");
  const policy="default-src 'none'; script-src 'self'; connect-src 'self' wss://relay.damus.io wss://relay.primal.net wss://nos.lol; base-uri 'none'; frame-ancestors 'none'";
  let settle,origin,browser,timer;
  const result=new Promise(resolve=>{settle=resolve;});
  const server=createServer(async(req,res)=>{
    const reply=(status,type,body)=>{res.writeHead(status,{"Content-Type":type,"Content-Security-Policy":policy,
      "Cache-Control":"no-store","X-Content-Type-Options":"nosniff"});res.end(body);};
    if (!origin || "http://"+req.headers.host!==origin) return reply(403,"text/plain","");
    if (req.method==="GET") {
      if (req.url==="/") return reply(200,"text/html",'<!doctype html><title>OPW integration</title><script type="module" src="/page.js"></script>');
      if (req.url==="/config") return reply(200,"application/json",JSON.stringify({run,item}));
      if (assets.has(req.url)) return reply(200,"text/javascript",assets.get(req.url));
    }
    if (req.method==="POST" && req.url==="/result" && req.headers.origin===origin &&
        req.headers["content-type"]==="application/json" && Number(req.headers["content-length"])<=1024) {
      try {
        let data="";
        for await (const part of req) {
          data+=part;
          if (data.length>1024) throw new Error();
        }
        const parsed=JSON.parse(data);
        reply(204,"text/plain","");
        settle(parsed);
        return;
      } catch { return reply(400,"text/plain",""); }
    }
    reply(404,"text/plain","");
  });
  try {
    server.listen(0,"127.0.0.1");
    await once(server,"listening");
    origin="http://127.0.0.1:"+server.address().port;
    browser=spawn("google-chrome",["--headless","--no-first-run","--disable-background-networking",
      "--disable-sync","--disable-extensions","--disable-component-update","--user-data-dir="+profile,origin+"/"],
      {stdio:"ignore",env:{PATH:env.PATH,HOME:profile,LANG:"C.UTF-8"}});
    browser.on("error",()=>settle({state:"launch"}));
    browser.on("exit",()=>settle({state:"exit"}));
    timer=setTimeout(()=>settle({state:"timeout"}),180000);
    return await result;
  } finally {
    clearTimeout(timer);
    if (browser?.pid && browser.exitCode===null && !browser.signalCode) {
      browser.kill("SIGTERM");
      await Promise.race([once(browser,"exit"),new Promise(resolve=>setTimeout(resolve,2500))]);
      if (browser.exitCode===null && !browser.signalCode) browser.kill("SIGKILL");
    }
    server.close();
    server.closeAllConnections();
    await rm(profile,{recursive:true,force:true,maxRetries:3});
  }
}

async function summary(text,stop=false) {
  console.log(text);
  await appendFile(env.GITHUB_STEP_SUMMARY,"## YOLOS Tiny volunteer integration test\n\n"+text+"\n");
  if (stop) await appendFile(env.GITHUB_OUTPUT,"finished=true\n");
}

if (Date.now()>=deadline) {
  await summary("The pilot window closed. No transfer attempted.",true);
} else {
  const data=await readFile(new URL("../../docs/ipfs.json",import.meta.url));
  if (createHash("sha256").update(data).digest("base64")!==catalogSHA) throw new Error("Unexpected catalog.");
  const result=await runBrowser(selectBuild(JSON.parse(data)));
  const {state,ready,verifier,id,host}=result;
  if (state==="verified" && digest(id) && digest(host) && digest(verifier) && host!==verifier) {
    await summary([
      "**Verified** · Full transfer from one opt-in volunteer. The public receipt was read back independently.",
      "Receipt ID \x60"+id+"\x60","Host \x60"+host+"\x60","Verifier \x60"+verifier+"\x60",
      "Run "+run+" · "+bytes+" bytes · "+blocks+" blocks · No weights retained."
    ].join("\n\n"),true);
  } else if (state==="waiting" && Number.isInteger(ready) && ready>=1 && ready<=3) {
    await summary("**Waiting for an eligible volunteer.** "+ready+" relay(s) synchronized. "+
      (result.requested?"The YOLOS Tiny request was visible. ":"")+"No transfer attempted. No check credited.");
  } else {
    const messages={offline:"No relay finished syncing.",launch:"Could not launch Chrome.",exit:"Chrome exited.",
      timeout:"The integration test timed out.",unconfirmed:"A relay acknowledged a receipt but the independent read failed."};
    await summary(Object.hasOwn(messages,state)?messages[state]:"The direct transfer or receipt check failed.");
    process.exitCode=1;
  }
}
