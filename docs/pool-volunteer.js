import { connectPool } from "./pool-wire.min.js?v=8";
import { assignment, budgets, eligible } from "./pool-plan.js";
import { ownSession, db } from "./host-runtime.js?v=8";
import { offerChecks } from "./direct.min.js?v=8";

// This window owns the relay subscription and the IPFS node. Losing the
// original catalog tab does not cancel a pending or active assignment.
export async function volunteer(entries,budget,signal,report) {
  const items=eligible(entries);
  if (!budgets.includes(budget) || !items.length || entries.length!==items.length)
    throw new Error("Invalid pool selection. Go back to the catalog.");
  const checks=new AbortController();
  let selection,drain;
  let wire,heartbeat,state="",name="",lastReady,ending=false;
  function publish(next,renew=false) {
    if (ending || signal.aborted || !wire || (next===state && !renew)) return;
    state=next;
    // Losing a relay must not interrupt verified local storage or IPFS.
    wire.report(state,name,!!drain).catch(()=>{});
  }
  function waitForJob() {
    return new Promise((resolve,reject)=>{
      if (signal.aborted) return resolve(null);
      const cancel=()=>resolve(null);
      signal.addEventListener("abort",cancel,{once:true});
      wire=connectPool(items.map(e=>e.name),snapshot=>{
        if (signal.aborted || ending || name) return;
        if (lastReady!==snapshot.ready) {
          lastReady=snapshot.ready;
          report({phase:"waiting",ready:lastReady});
        }
        if (!snapshot.ready) return;
        try {
          const job=assignment(items,budget,snapshot.requests,snapshot.reports);
          if (!job) {
            publish("waiting");
            return;
          }
          signal.removeEventListener("abort",cancel);
          name=job.name;
          selection=job.items;
          publish("copying");
          resolve(job);
        } catch (error) { reject(error); }
      },{catalog:items});
      heartbeat=setInterval(()=>{ if (state) publish(state,true); },120000);
    });
  }
  try {
    await ownSession([],budget,signal,event=>{
      if (event.phase==="connecting" && !signal.aborted) {
        const show=message=>{
          const note=document.getElementById("checkInfo");
          note.hidden=false;
          note.textContent=message;
        };
        drain=offerChecks({wire,items:selection,db,report:show,
          signal:AbortSignal.any([signal,checks.signal])});
        show("Ready for direct checks by another browser.");
        publish("verified");
      }
      if (event.phase==="network") {
        // Require announcements for every root before reporting sharing.
        publish(event.relay && event.peers>0 && event.announced===event.roots && event.roots>0?
          "sharing":"verified");
      }
      report(event);
    },waitForJob,async()=>{
      checks.abort();
      await drain?.();
    });
  } finally {
    ending=true;
    clearInterval(heartbeat);
    if (wire) {
      if (state) {
        // On abrupt close the last report will simply expire.
        await Promise.race([wire.report("stopped","").catch(()=>{}),
          new Promise(done=>setTimeout(done,750))]);
      }
      wire.close();
    }
  }
}
