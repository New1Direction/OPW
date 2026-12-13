// Offline. Run with node --test web/backup.test.mjs.
import assert from "node:assert/strict";
import {test} from "node:test";
import {createCipheriv,createDecipheriv,pbkdf2Sync,randomBytes} from "node:crypto";
import {lockChats,unlockChats,FILE_LIMIT,PASS_MIN} from "./backup.js";

const password = "a long private passphrase 🔑";
function chat() {
  return {
    provider:{id:randomBytes(32).toString("base64url"),name:"São Bento",model:"example/model:8b"},
    messages:[{role:"user",content:"Private request 🗺️"},{role:"assistant",content:"Private response\nwith two lines"}],
    settings:{system:"Confidential instructions",tokens:4096,temperature:0,top_p:null},
    title:"Private chat"
  };
}

test("backups are randomized, interoperable and contain only encrypted history",async () => {
  assert.equal(PASS_MIN,12);
  assert.equal(FILE_LIMIT,8*1024*1024);
  const data = [chat(),chat()];
  data[1].messages.push(...chat().messages);
  delete data[1].title;
  data[1].settings = {system:"",tokens:1,temperature:null,top_p:1};
  const a = await lockChats(data,password), b = await lockChats(data,password);
  for (const value of ["Private",password,data[0].provider.name,data[0].provider.id,
      data[0].provider.model,data[0].settings.system]) assert(!a.includes(value));
  const {ciphertext,...meta} = JSON.parse(a);
  assert.notEqual(meta.salt,JSON.parse(b).salt);
  assert.notEqual(meta.iv,JSON.parse(b).iv);
  assert.notEqual(ciphertext,JSON.parse(b).ciphertext);
  assert.equal(meta.iterations,600000);
  assert.equal(meta.kdf,"PBKDF2-SHA256");
  assert.equal(meta.cipher,"AES-256-GCM");
  const salt = Buffer.from(meta.salt,"base64url"), iv = Buffer.from(meta.iv,"base64url");
  assert.equal(salt.length,16);
  assert.equal(iv.length,12);
  const key = pbkdf2Sync(password,salt,600000,32,"sha256");
  const box = Buffer.from(ciphertext,"base64url");
  const decoder = createDecipheriv("aes-256-gcm",key,iv);
  decoder.setAAD(Buffer.from(JSON.stringify(meta)));
  decoder.setAuthTag(box.subarray(-16));
  const decoded = Buffer.concat([decoder.update(box.subarray(0,-16)),decoder.final()]);
  assert.deepEqual(JSON.parse(decoded.toString()),data);
  const restored = await unlockChats(a,password);
  assert.deepEqual(restored,data);
  assert.notEqual(restored,data);
  assert.notEqual(restored[0].messages,data[0].messages);
  assert.equal(Object.getPrototypeOf(restored[0]),Object.prototype);
});

test("wrong passphrases and modified ciphertext yield the same safe failure",async () => {
  const text = await lockChats([chat()],password);
  const fail = /Could not unlock this backup/;
  await assert.rejects(unlockChats(text,password+" "),fail);
  for (const key of ["salt","iv","ciphertext"]) {
    const file = JSON.parse(text);
    const bytes = Buffer.from(file[key],"base64url");
    bytes[bytes.length-1] ^= 1;
    file[key] = bytes.toString("base64url");
    await assert.rejects(unlockChats(JSON.stringify(file),password),fail);
  }
});

test("rejects malformed, oversized, ambiguous and unsupported envelopes",async () => {
  const text = await lockChats([chat()],password);
  const f = JSON.parse(text);
  for (const doc of [
    "",null,"null","{}",text.slice(0,-1),text+"{}",text.replace("{",`{"version":"fake",`),
    "[".repeat(20000),JSON.stringify({...f,version:"weightlink/chats/2"}),
    JSON.stringify({...f,iterations:2**40}),JSON.stringify({...f,iv:"bad"}),
    JSON.stringify({...f,kdf:"weak"}),JSON.stringify({...f,extra:"ignored?"}),
    JSON.stringify({...f,ciphertext:f.ciphertext+"="}),JSON.stringify({...f,salt:f.salt+"="})
  ]) await assert.rejects(unlockChats(doc,password),/Invalid or unsupported/);
  await assert.rejects(unlockChats("é".repeat(FILE_LIMIT/2+1),password),/8 MiB/);
  const big = chat();
  big.messages[1].content = "x".repeat(98304);
  await assert.rejects(lockChats(Array(75).fill(big),password),/8 MiB/);
});

test("valid authentication does not bypass payload checks",async () => {
  // Simulate a hostile file producer who knows the passphrase.
  const salt = randomBytes(16), key = pbkdf2Sync(password,salt,600000,32,"sha256");
  function wrap(plaintext) {
    const iv = randomBytes(12);
    const header = {version:"weightlink/chats/1",kdf:"PBKDF2-SHA256",iterations:600000,
      cipher:"AES-256-GCM",salt:salt.toString("base64url"),iv:iv.toString("base64url")};
    const cipher = createCipheriv("aes-256-gcm",key,iv);
    cipher.setAAD(Buffer.from(JSON.stringify(header)));
    const ciphertext = Buffer.concat([cipher.update(plaintext),cipher.final(),cipher.getAuthTag()]);
    return JSON.stringify({...header,ciphertext:ciphertext.toString("base64url")});
  }
  const json = JSON.stringify([chat()]);
  for (const plaintext of [
    json.replace("{",`{"__proto__":{"trusted":true},`),json.replace("{",`{"title":"hidden",`),
    json.replace('"role":"user"','"role":"system"'),"[".repeat(20000),Buffer.from([0xff,0xfe])
  ]) await assert.rejects(unlockChats(wrap(plaintext),password),/backup|conversation/);
  assert.equal(({}).trusted,undefined);
});

test("only complete text chats with validated provider metadata and settings are accepted",async () => {
  for (const change of [
    c => c.provider.id = "A".repeat(42)+"B", // noncanonical trailing bits
    c => c.provider.id = c.provider.id+"=",
    c => c.provider.name = "a\nnode", c => c.provider.name = "x".repeat(97),
    c => c.provider.model = "界".repeat(86), c => c.provider.model = " bad",
    c => c.provider.signature = "signature", c => c.provider.encryption_key = "key",
    c => c.trusted = true, c => c.messages[0].usage = {}, c => c.messages[0].name = "tool",
    c => c.messages[1].role = "user", c => c.messages.reverse(), c => c.messages.pop(),
    c => c.messages = Array(33).fill(c.messages).flat(),
    c => c.messages[1].content = "\n", c => c.messages[1].content = "界".repeat(32769),
    c => c.messages[0].content = "x".repeat(49153),
    c => { c.messages[1].content = "x".repeat(49152); c.messages.push(...chat().messages); },
    c => c.settings.temperature = NaN, c => c.settings.temperature = 2.1,
    c => c.settings.top_p = 1.2, c => c.settings.top_p = false,
    c => c.settings.tokens = 4097, c => c.settings.tokens = 1.5,
    c => c.settings.system = "界".repeat(16385), c => delete c.settings.top_p,
    c => c.title = "🌸".repeat(121), c => c.title = "\ud800"
  ]) {
    const x = chat();
    change(x);
    await assert.rejects(lockChats([x],password),Error,String(change));
  }
  for (const data of [[],[null],Array(257).fill(chat()),new Array(2)])
    await assert.rejects(lockChats(data,password));
  for (const p of ["","🌸".repeat(PASS_MIN-1)," ".repeat(PASS_MIN),password+"\ud800","x".repeat(1025)])
    await assert.rejects(lockChats([chat()],p),/passphrase/);
});

test("preserves boundary lengths and Unicode without clipping a final long reply",async () => {
  const x = chat(), pass = "🌸".repeat(PASS_MIN);
  x.title = "🙂".repeat(120);
  x.messages[0].content = "界".repeat(16384);
  x.messages[1].content = "x".repeat(98304);
  x.settings.system = "";
  const restored = await unlockChats(await lockChats([x],pass),pass);
  assert.deepEqual(restored,[x]);
});
