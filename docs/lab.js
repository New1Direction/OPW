"use strict";
const byId = id => document.getElementById(id);
const message = byId("message");
const send = byId("send");
const tamper = byId("tamper");
const outcome = byId("outcome");
const details = byId("details");

function clearResult(note) {
  details.hidden = true;
  details.open = false;
  byId("fields").replaceChildren();
  byId("cipher").textContent = "Waiting for a request";
  byId("size").textContent = "No payload";
  byId("answer").textContent = note;
  delete outcome.dataset.status;
  outcome.textContent = "No receipt";
}
function field(title, value) {
  const label = document.createElement("dt");
  const data = document.createElement("dd");
  label.textContent = title;
  data.textContent = value;
  byId("fields").append(label, data);
}

function run() {
  const changed = tamper.checked;
  clearResult("Waiting for a reply");
  if (!message.value.trim()) {
    byId("answer").textContent = "Enter a message first.";
    message.focus();
    return;
  }
  try {
    const result = JSON.parse(globalThis.opwProbe(message.value, changed));
    if (changed ? !result.rejected || result.ok : !result.ok || !result.signature) {
      throw Error("Incomplete exchange");
    }
    byId("cipher").textContent = result.ciphertext;
    const bytes = Math.floor(result.ciphertext.length * 3 / 4);
    byId("size").textContent = bytes + " bytes · " + (changed ? "1 bit changed" : "HPKE encrypted");
    field("Request ID", result.id);
    field("Provider public key", result.provider);
    field("Simulation ID", result.model);
    field(changed ? "Altered ciphertext" : "Request ciphertext", result.ciphertext);
    if (changed) {
      byId("answer").textContent = "Request rejected. The encrypted message was changed.";
      outcome.dataset.status = "bad";
      outcome.textContent = "No reply or receipt issued";
      field("Provider error", result.error);
    } else {
      byId("answer").textContent = result.answer;
      outcome.dataset.status = "ok";
      outcome.textContent = "Signed receipt verified";
      field("Reply ciphertext", result.responseCiphertext);
      field("Ed25519 signature", result.signature);
    }
    details.hidden = false;
    if (!matchMedia("(prefers-reduced-motion: reduce)").matches) {
      for (const el of [byId("cipher"), byId("answer")]) {
        el.animate([{opacity: .25}, {opacity: 1}], {duration: 280});
      }
    }
  } catch {
    clearResult("The protocol check failed. Reload and try again.");
  }
}

let edited = false;
function invalidate() {
  edited = true;
  clearResult("Send to test this message.");
}
message.addEventListener("input", invalidate);
tamper.addEventListener("change", invalidate);
byId("client").addEventListener("submit", event => {
  event.preventDefault();
  if (!send.disabled) run();
});

function failed() {
  send.disabled = true;
  clearResult("The lab could not start. Enable WebAssembly and reload.");
  byId("cipher").textContent = "Encryption unavailable";
}

async function start() {
  const go = new Go();
  const file = await fetch("./lab.wasm", {credentials: "omit", redirect: "error"});
  if (!file.ok) throw Error("Missing WASM");
  const {instance} = await WebAssembly.instantiate(await file.arrayBuffer(), go.importObject);
  go.run(instance).then(failed, failed);
  if (typeof globalThis.opwProbe !== "function") throw Error("Missing probe");
  send.disabled = false;
  if (!edited && message.value === message.defaultValue && !tamper.checked) run();
  else invalidate();
}
start().catch(failed);
