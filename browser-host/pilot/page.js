import { connectPool } from "./pool-wire.min.js";
import { checkHost } from "./direct.min.js";
import { check } from "./check.js";
import { deadline } from "./limits.js";

// Served only by the guarded runner on loopback, never in the public catalog.
// Only the fixed metadata and counters cross the browser / Node boundary.
let result;
try {
  const {run,item}=await (await fetch("/config")).json();
  const ms=Math.min(165000,deadline-Date.now());
  const signal=AbortSignal.timeout(Math.max(0,ms));
  result=await check({connectPool,checkHost,item,run,signal});
} catch {
  result={state:"failed"};
}
await fetch("/result",{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify(result)});
