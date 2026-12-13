// Optional, device-side backups. Version 1 fixes all cryptographic parameters.
// Only completed text conversations cross this boundary. Provider labels and
// keys in a restored file are historical metadata, never an authorization.
export const PASS_MIN = 12;
export const FILE_LIMIT = 8 * 1024 * 1024;
const ITERATIONS = 600000;
const encode = s => new TextEncoder().encode(s);
const wellFormed = s => typeof s === "string" && !/[\uD800-\uDFFF]/u.test(s);
const label = (s,n) => wellFormed(s) && s.length && s.length <= n && s === s.trim() &&
  encode(s).length <= n && !/[^\p{L}\p{M}\p{N}\p{P}\p{S} ]/u.test(s);
const tooLarge = () => Error("This backup exceeds 8 MiB. Save fewer chats at a time.");
const invalid = () => Error("Invalid or unsupported Weightlink backup.");
const badChat = () => Error("The backup requires complete, valid text conversations.");

function base64url(bytes) {
  let s = "";
  for (let i=0; i<bytes.length; i+=8192) s += String.fromCharCode(...bytes.subarray(i,i+8192));
  return btoa(s).replaceAll("+","-").replaceAll("/","_").replace(/=+$/,"");
}

function decode(s, size) {
  if (typeof s !== "string" || (size && s.length !== Math.ceil(size*4/3)) ||
      s.length % 4 === 1 || !/^[A-Za-z0-9_-]+$/.test(s)) throw invalid();
  const raw = atob(s.replaceAll("-","+").replaceAll("_","/"));
  const data = new Uint8Array(raw.length);
  for (let i=0; i<raw.length; i++) data[i] = raw.charCodeAt(i);
  if (base64url(data) !== s) throw invalid();
  return data;
}

function fields(value, allowed) {
  if (!value || typeof value !== "object" || Array.isArray(value) ||
      Object.keys(value).some(k => !allowed.includes(k))) throw badChat();
}

function checkedChat(chat) {
  fields(chat,["provider","settings","title","messages"]);
  const {provider,settings,title,messages} = chat;
  fields(provider,["id","name","model"]);
  const {id,name,model} = provider;
  decode(id,32);
  if (!label(name,96) || !label(model,256)) throw badChat();
  if (title !== undefined && (!wellFormed(title) || title.length > 240 || [...title].length > 120))
    throw Error("Chat titles can contain at most 120 characters.");
  fields(settings,["system","tokens","temperature","top_p"]);
  const {system,tokens,temperature,top_p} = settings;
  const knob = (x,max) => x === null || (Number.isFinite(x) && x >= 0 && x <= max);
  if (!wellFormed(system) || system.length > 49152 || encode(system).length > 49152 ||
      !Number.isInteger(tokens) || tokens < 1 || tokens > 4096 ||
      !knob(temperature,2) || !knob(top_p,1)) throw badChat();

  if (!Array.isArray(messages) || !messages.length || messages.length > 64 || messages.length % 2)
    throw badChat();
  let beforeAnswer = 0;
  const pairs = Array.from(messages,(m,i) => {
    fields(m,["role","content"]);
    const {role,content} = m;
    if (role !== (i%2 ? "assistant" : "user") || !wellFormed(content) ||
        content.length > 98304 || !content.trim()) throw badChat();
    const size = encode(content).length;
    // The final reply can exceed the size of the next permitted request.
    if (i < messages.length-1) beforeAnswer += size;
    if (beforeAnswer > 49152 || size > 98304) throw badChat();
    return {role,content};
  });
  const out = {provider:{id,name,model},messages:pairs,settings:{system,tokens,temperature,top_p}};
  if (title !== undefined) out.title = title;
  return out;
}

function checkedChats(chats) {
  if (!Array.isArray(chats) || !chats.length || chats.length > 256)
    throw Error("Choose between 1 and 256 completed chats for a backup.");
  let size = 2;
  return Array.from(chats,chat => {
    const clean = checkedChat(chat);
    size += encode(JSON.stringify(clean)).length + 1;
    if (size > FILE_LIMIT * 3/4) throw tooLarge();
    return clean;
  });
}

function checkPassword(password) {
  if (!globalThis.crypto?.subtle) throw Error("Encrypted backups require HTTPS or localhost.");
  if (!wellFormed(password) || password.length > 2048 || !password.trim() ||
      [...password].length < PASS_MIN || [...password].length > 1024)
    throw Error("Use a passphrase of 12 to 1024 characters.");
}

async function derive(password,salt,use) {
  const data = encode(password);
  try {
    const secret = await crypto.subtle.importKey("raw",data,"PBKDF2",false,["deriveKey"]);
    return await crypto.subtle.deriveKey({name:"PBKDF2",salt,iterations:ITERATIONS,hash:"SHA-256"},
      secret,{name:"AES-GCM",length:256},false,[use]);
  } finally {
    data.fill(0);
  }
}

function header(salt,iv) {
  return {version:"weightlink/chats/1",kdf:"PBKDF2-SHA256",iterations:ITERATIONS,
    cipher:"AES-256-GCM",salt:base64url(salt),iv:base64url(iv)};
}

function params(meta,iv) {
  return {name:"AES-GCM",iv,tagLength:128,additionalData:encode(JSON.stringify(meta))};
}

// Bound nesting and allocation before JSON.parse, including for documents
// encrypted by someone who knew the passphrase. JSON.parse checks the grammar.
function parse(text,maxDepth,budget) {
  let depth = 0, quoted = false;
  for (let i=0; i<text.length; i++) {
    const ch = text[i];
    if (quoted && ch === "\\") {i++;continue}
    if (ch === '"') quoted = !quoted;
    if (quoted) continue;
    if (ch === "{" || ch === "[") {
      if (++depth > maxDepth) throw invalid();
    } else if (ch === "}" || ch === "]") depth--;
    else if (ch === "," && --budget < 0) throw invalid();
  }
  try { return JSON.parse(text); } catch { throw invalid(); }
}

export async function lockChats(chats,password) {
  checkPassword(password);
  const plaintext = encode(JSON.stringify(checkedChats(chats)));
  const salt = crypto.getRandomValues(new Uint8Array(16));
  const iv = crypto.getRandomValues(new Uint8Array(12));
  const meta = header(salt,iv);
  try {
    const key = await derive(password,salt,"encrypt");
    const box = await crypto.subtle.encrypt(params(meta,iv),key,plaintext);
    const text = JSON.stringify({...meta,ciphertext:base64url(new Uint8Array(box))});
    if (text.length > FILE_LIMIT) throw tooLarge(); // Envelope is entirely ASCII.
    return text;
  } finally {
    plaintext.fill(0);
  }
}

export async function unlockChats(text,password) {
  checkPassword(password);
  if (typeof text !== "string") throw invalid();
  if (text.length > FILE_LIMIT || encode(text).length > FILE_LIMIT) throw tooLarge();
  const file = parse(text,1,6);
  const salt = decode(file?.salt,16), iv = decode(file?.iv,12);
  const meta = header(salt,iv);
  // Compare exact serialization before any expensive derivation. This also
  // rejects duplicate fields, extensions and attacker-selected work factors.
  if (typeof file.ciphertext !== "string" ||
      text !== JSON.stringify({...meta,ciphertext:file.ciphertext})) throw invalid();
  const box = decode(file.ciphertext);
  if (box.length < 18) throw invalid();
  const key = await derive(password,salt,"decrypt");
  let plaintext;
  try {
    plaintext = new Uint8Array(await crypto.subtle.decrypt(params(meta,iv),key,box));
  } catch {
    throw Error("Could not unlock this backup. Check the passphrase and file.");
  }
  try {
    let json;
    try { json = new TextDecoder("utf-8",{fatal:true,ignoreBOM:true}).decode(plaintext); }
    catch { throw invalid(); }
    const chats = checkedChats(parse(json,4,65536));
    if (JSON.stringify(chats) !== json) throw invalid();
    return chats;
  } finally {
    plaintext.fill(0);
  }
}
