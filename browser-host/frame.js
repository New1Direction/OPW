import { runSession } from "./session.js";

// Accept one private port from the same-origin catalog. Loading this frame
// directly never starts a node, reads a CID, or processes a URL parameter.
function connect(event) {
  if (parent===window || event.source!==parent || event.origin!==location.origin ||
      event.data?.type!=="opw-host" || event.ports.length!==1) return;
  window.removeEventListener("message",connect);
  const port=event.ports[0];
  const controller=new AbortController();
  const stop=()=>controller.abort();
  window.addEventListener("pagehide",stop,{once:true});
  port.onmessage=stop;
  const report=data=>port.postMessage(data);
  report({phase:"ready"});
  runSession(event.data.items,"repo.ing.ipfs.session.v1",controller.signal,report)
    .then(()=>report({phase:"closed"}))
    .catch(error=>report(controller.signal.aborted ? {phase:"closed"} :
      {phase:"failed",message:String(error?.message || "The browser could not start IPFS.").slice(0,240)}));
}
window.addEventListener("message",connect);
