// Run with Node 22+ after compiling the browser lab and copying wasm_exec.js.
import { strict as assert } from "node:assert";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

const docs = new URL("../../docs/", import.meta.url);
await import(process.env.OPW_WASM_EXEC ? pathToFileURL(process.env.OPW_WASM_EXEC) : new URL("wasm_exec.js", docs));
const go = new globalThis.Go();
const wasm = await readFile(process.env.OPW_WASM_FILE ?? new URL("lab.wasm", docs));
const { instance } = await WebAssembly.instantiate(wasm, go.importObject);
void go.run(instance);

function probe(...args) {
  return JSON.parse(globalThis.opwProbe(...args));
}

test("a new provider, request and verified simulated response on each run", () => {
  const message = "Hello from the browser ✓";
  const a = probe(message, false);
  const b = probe(message);
  assert.deepEqual(Object.keys(a).sort(),
    ["answer", "ciphertext", "id", "model", "ok", "provider", "responseCiphertext", "signature"]);
  for (const result of [a, b]) {
    assert.equal(result.ok, true);
    assert.equal(result.model, "weightlink/browser:sim");
    assert.equal(result.answer, "Simulated response. No model was run.");
    assert.ok(!JSON.stringify(result).includes(message));
    for (const [key, bytes] of Object.entries({ id: 16, provider: 32, signature: 64 })) {
      assert.equal(Buffer.from(result[key], "base64url").length, bytes);
    }
  }
  for (const key of ["id", "provider", "ciphertext", "responseCiphertext", "signature"]) {
    assert.notEqual(a[key], b[key]);
  }
});

test("changing one request bit stops the provider before any answer or receipt", () => {
  const result = probe("Check integrity", true);
  assert.equal(result.ok, false);
  assert.equal(result.rejected, true);
  assert.equal(result.error, "query authentication failed");
  assert.ok(result.ciphertext);
  assert.equal(result.answer, undefined);
  assert.equal(result.signature, undefined);
  assert.equal(result.responseCiphertext, undefined);
});

test("invalid calls and excessive UTF-8 input are distinct from tamper detection", () => {
  for (const args of [[], [null], [" "], ["abc", 1], ["🙂".repeat(1025), true], ["a".repeat(4097)]]) {
    const result = probe(...args);
    assert.equal(result.ok, false);
    assert.ok(result.error);
    assert.equal(result.rejected, undefined);
  }
  assert.equal(probe("🙂".repeat(1024)).ok, true);
});
