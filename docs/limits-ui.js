import { $, el } from "./ui.js";
import { amount } from "./archive.js";

// Decimal byte limits. Choices are validated again by the owning window.
const rates=[1e6,2e6,5e6,10e6], totals=[10e6,100e6,1e9,10e9,100e9,1e12,10e12];
export function validLimits(value) {
  return rates.includes(value?.rate) && totals.includes(value?.total);
}
export function setupLimits(prefix) {
  const panel=$(prefix+"Limits");
  function field(title,choices,initial,suffix) {
    const select=el("select");
    select.setAttribute("aria-label",title);
    for (const n of choices) select.add(new Option(amount(n)+suffix,String(n)));
    select.value=String(initial);
    panel.append(el("label","",title,select));
    return select;
  }
  const rate=field("Upload speed",rates,2e6,"/s");
  const total=field("Session cap",totals,1e9,"");
  const hint=el("p","", "Shared by all peers. Protocol traffic uses extra data. Reaching the cap stops hosting and clears the copy.");
  panel.append(hint);
  let bytes=0;
  const read=()=>({rate:Number(rate.value),total:Number(total.value)});
  function update(size) {
    bytes=size;
    const small=bytes>=read().total;
    hint.textContent=small?"The cap may interrupt a full transfer. Choose a higher cap to serve the entire folder. Network overhead is extra.":
      "Shared by all peers. Protocol traffic uses extra data. Reaching the cap stops hosting and clears the copy.";
    hint.classList.toggle("limitWarning",small);
  }
  total.onchange=()=>update(bytes);
  return {read,update};
}

export function meter(event,element=$("uploadMeter")) {
  if (!element) return;
  const {sent=0,total,rate}=event;
  element.hidden=false;
  element.textContent="Upload budget · "+(sent?amount(sent):"0 B")+" of "+amount(total)+" used · "+amount(rate)+"/s";
}
