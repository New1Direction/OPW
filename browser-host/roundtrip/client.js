// CI-only page. Use the deployed protocol and dashboard with private sockets.
import { connectPool } from "/pool-wire.min.js";
import { offerChecks, checkHost } from "/direct.min.js";
import { assignment } from "/pool-plan.js";
import { createDashboard } from "/preservation-view.js";
import { matches, bytes, blocks } from "/limits.js";

const endpoints=["wss://relay.damus.io","wss://relay.primal.net","wss://nos.lol"];
class LocalRelay extends WebSocket {
  constructor(url) {
    const index=endpoints.indexOf(url);
    if (index<0) throw new Error("Unexpected relay.");
    super("ws://"+location.host+"/relay/"+index);
  }
}

// Keep native ICE and DTLS but avoid contacting a public STUN server.
window.RTCPeerConnection=class extends RTCPeerConnection {
  constructor(config) { super({...config,iceServers:[]}); }
};

function requireTest(ok,reason) {
  if (!ok) throw new Error(reason);
}

export async function join(item,run) {
  const {name}=item;
  const render=createDashboard([item],()=>{});
  let live,prepared,drain;
  const stop=new AbortController();
  const wire=connectPool([name],snapshot=>{
    live=snapshot;
    render(snapshot,name);
  },{catalog:[item],WebSocket:LocalRelay});

  async function until(test,reason) {
    for (let i=0;i<160;i++) {
      if (live?.ready===3 && test(live)) return;
      await new Promise(resolve=>setTimeout(resolve,50));
    }
    throw new Error(reason);
  }
  await until(()=>true,"Private relay sync failed.");
  return {
    pubkey:wire.pubkey,
    async request() {
      requireTest(await wire.request(name)===3,"Request not acknowledged.");
    },
    async host(address) {
      await until(s=>s.requests.some(r=>r.name===name),"No signed request.");
      const job=assignment([item],100e6,live.requests,live.reports);
      requireTest(job?.name===name && job.bytes===bytes && job.items.length===1,"Wrong assignment.");
      await wire.report("copying",name);
      const {prepare}=await import("/prepare.js");
      prepared=await prepare(job.items[0],address,stage=>console.log("stage "+stage));
      drain=offerChecks({wire,items:job.items,db:prepared.db,limiter:prepared.limiter,signal:stop.signal,report(){}});
      requireTest(await wire.report("verified",name,true,true)===3,"Host not acknowledged.");
      return prepared.peer;
    },
    async verify() {
      await until(s=>s.reports.some(r=>r.pilot && r.checkable),"No opted-in host.");
      requireTest(!live.receipts.length && live.reports.length===1 &&
        !(await indexedDB.databases()).length,"Verifier was not fresh.");
      requireTest(document.querySelector(".preservationHealth small").textContent==="0 checked hosts",
        "An unchecked report was credited.");
      const host=live.reports[0].pubkey;
      let received=0;
      const result=await checkHost({wire,host,items:[item],run,signal:AbortSignal.timeout(115000),
        onProgress:({bytes})=>{received=bytes;},posting(){}});
      const row=wire.receipt(name,host);
      requireTest(received===bytes && result.bytes===bytes && result.blocks===blocks &&
        result.acks===3 && matches(row,host,wire.pubkey,run),"Full retrieval not confirmed.");
      return row;
    },
    async dashboard(row) {
      await until(s=>s.receipts.length===1,"No receipt on fresh subscription.");
      const confirmed=wire.receipt(name,row.host);
      requireTest(matches(confirmed,row.host,row.verifier,run) && confirmed.id===row.id &&
        document.querySelector(".proofEntry").textContent.includes(row.id) &&
        document.querySelector(".preservationHealth small").textContent==="1 checked host",
        "Read-back or dashboard mismatch.");
    },
    async clear() {
      stop.abort();
      await drain();
      requireTest(await wire.report("stopped")===3,"Stop not acknowledged.");
      wire.close();
      await prepared.close();
      requireTest(!(await indexedDB.databases()).length,"Host storage not cleared.");
    },
    async stopped() {
      await until(s=>!s.reports.length && !s.receipts.length,"Coverage still active.");
      requireTest(!document.querySelector(".proofEntry") &&
        document.querySelector(".preservationHealth small").textContent==="0 checked hosts",
        "Dashboard did not remove stopped host.");
      wire.close();
    },
    close(){wire.close();}
  };
}
