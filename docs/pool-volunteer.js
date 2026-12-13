import { scriptRisk } from "./script-risk.js";
import { connectPool } from "./pool-wire.min.js?v=10";
import { assignment, budgets, eligible, sizeOf } from "./pool-plan.js";
import { isPilotBuild, pilotUntil } from "./tab-host.js?v=10";
import { ownSession, db } from "./host-runtime.js?v=10";
import { offerChecks } from "./direct.min.js?v=10";

function showReceipt(receipt) {
  const note=document.getElementById("receiptInfo");
  note.hidden=!receipt;
  if (!receipt) return;
  note.textContent="Full check confirmed by a signed receipt. ";
  if (/^[1-9][0-9]{0,17}$/.test(receipt.run)) {
    const link=document.createElement("a");
    link.href="https://github.com/New1Direction/OPW/actions/runs/"+receipt.run;
    link.rel="noopener noreferrer";
    link.target="_blank";
    link.textContent="View reported test run";
    note.append(link," · Match receipt "+receipt.id.slice(0,12)+"… in the run summary.");
  }
}

// This window owns the relay subscription and the IPFS node. Losing the
// original catalog tab does not cancel a pending or active assignment.
export async function volunteer(entries,budget,signal,report,pilot,limits) {
  const items=eligible(entries);
  const valid=pilot===true?items.length===1 && isPilotBuild(items[0]) && budget===sizeOf(items[0]):
    pilot===false && budgets.includes(budget);
  if (!valid || !items.length || entries.length!==items.length)
    throw new Error("Invalid pool selection. Go back to the catalog.");
  // Keep the session's consent marker stable so an existing signed receipt
  // remains countable. The runner enforces the deadline on new tests.
  const optedIn=pilot && Date.now()<pilotUntil;
  const checks=new AbortController();
  let selection,drain;
  let wire,heartbeat,state="",name="",lastReady,ending=false;
  function publish(next,renew=false) {
    if (ending || signal.aborted || !wire || (next===state && !renew)) return;
    state=next;
    // Losing a relay must not interrupt verified local storage or IPFS.
    wire.report(state,name,!!drain,optedIn).catch(()=>{});
  }
  function waitForJob() {
    return new Promise((resolve,reject)=>{
      if (signal.aborted) return resolve(null);
      const cancel=()=>resolve(null);
      signal.addEventListener("abort",cancel,{once:true});
      function start(job) {
        signal.removeEventListener("abort",cancel);
        name=job.name;
        selection=job.items;
        publish("copying");
        resolve({...job,risk:[...new Set(job.items.map(scriptRisk).filter(Boolean))].join(" · ")});
      }
      wire=connectPool(items.map(e=>e.name),snapshot=>{
        if (signal.aborted || ending) return;
        if (name) {
          showReceipt(snapshot.receipts?.find(r=>r.name===name && r.host===wire.pubkey));
          return;
        }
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
          start(job);
        } catch (error) { reject(error); }
      },{catalog:items});
      // A targeted click approves exactly this build, even if its original
      // request expired. No synthetic request is posted to the public queue.
      if (pilot) start({items:[{...items[0],selected:true}],bytes:budget,name:items[0].name,label:"YOLOS Tiny"});
      heartbeat=setInterval(()=>{ if (state) publish(state,true); },120000);
    });
  }
  try {
    await ownSession([],budget,signal,(event,limiter)=>{
      if (event.phase==="connecting" && !signal.aborted) {
        const show=message=>{
          const note=document.getElementById("checkInfo");
          note.hidden=false;
          note.textContent=message;
        };
        drain=offerChecks({wire,items:selection,db,limiter,report:show,
          signal:AbortSignal.any([signal,checks.signal])});
        show(optedIn?"Ready for a remote check. Keep this window open. A signed receipt will appear here if the check succeeds.":
          "Ready for direct checks by another browser.");
        publish("verified");
      }
      if (event.phase==="network") {
        // Require announcements for every root before reporting sharing.
        publish(event.relay && event.peers>0 && event.announced===event.roots && event.roots>0?
          "sharing":"verified");
      }
      report(event);
    },limits,waitForJob,async()=>{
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
