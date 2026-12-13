import { candidate, deadline, name, bytes, blocks, matches, internetSDP, runID } from "./limits.js";

// A new subscription has no share of the verifier's local ACK cache.
function watch(connectPool,item) {
  let latest;
  const wire=connectPool([name],data=>{latest=data;},{catalog:[item]});
  return {wire,current:()=>latest};
}

export async function check({connectPool,checkHost,item,run,signal,
    pause=ms=>new Promise(resolve=>setTimeout(resolve,ms))}) {
  if (!runID(run) || item.name!==name || Date.now()>=deadline) throw new Error("Outside pilot.");
  const session=watch(connectPool,item);
  const {wire}=session;
  let host,id,ready=0;
  try {
    // Let all three public relays replay their reports, including stops.
    for (let i=0;i<24;i++) {
      signal.throwIfAborted();
      await pause(500);
      ready=session.current()?.ready || 0;
      if (ready===3 && i>=3) break;
    }
    if (!ready) return {state:"offline"};
    host=candidate(session.current());
    if (!host) return {state:"waiting",ready,requested:session.current().requests.some(r=>r.name===name)};
    signal.throwIfAborted();
    const result=await checkHost({wire,host,items:[item],signal,run,filterSDP:internetSDP,
      onProgress(){},posting(){signal.throwIfAborted();}});
    const row=wire.receipt(name,host);
    if (result.acks<1 || result.bytes!==bytes || result.blocks!==blocks ||
        !matches(row,host,wire.pubkey,run)) throw new Error("No matching signed receipt.");
    id=row.id;
  } finally { wire.close(); }
  const observer=watch(connectPool,item);
  try {
    for (let i=0;i<32;i++) {
      signal.throwIfAborted();
      await pause(500);
      const row=observer.wire.receipt(name,host);
      if (observer.current()?.ready && matches(row,host,wire.pubkey,run) && row.id===id)
        return {state:"verified",ready,host,verifier:wire.pubkey,id};
    }
    return {state:"unconfirmed"};
  } finally { observer.wire.close(); }
}
