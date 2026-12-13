import { schnorr } from "@noble/curves/secp256k1.js";
import { sha256 } from "@noble/hashes/sha2.js";
import { bytesToHex, hexToBytes } from "@noble/hashes/utils.js";

export const topic="repo-ing-pool-v1",kind=39429,day=86400;
export const pilotName="yolos-tiny";
export const keyID=value=>typeof value==="string" && /^[a-f0-9]{64}$/.test(value);
const signature=value=>typeof value==="string" && /^[a-f0-9]{128}$/.test(value);
const digest=data=>sha256(new TextEncoder().encode(JSON.stringify(data)));
const hash=e=>digest([0,e.pubkey,e.created_at,e.kind,e.tags,e.content]);

export function sign(secret,pubkey,fields) {
  const event={pubkey,...fields};
  const bytes=hash(event);
  return {...event,id:bytesToHex(bytes),sig:bytesToHex(schnorr.sign(bytes,secret))};
}

export function authentic(e,fields) {
  if (!keyID(e?.pubkey) || !keyID(e.id) || !signature(e.sig) ||
      e.kind!==fields.kind || e.content!==fields.content ||
      JSON.stringify(e.tags)!==JSON.stringify(fields.tags)) return false;
  const bytes=hash(e);
  return e.id===bytesToHex(bytes) && schnorr.verify(hexToBytes(e.sig),bytes,hexToBytes(e.pubkey));
}

// The published CID profile fixes the tree shape. Include all sibling files
// once, plus one manifest and the directory block.
export function withCounts(catalog) {
  const folders=new Map();
  for (const e of catalog) {
    if (!folders.has(e.folder)) folders.set(e.folder,new Map());
    for (const f of e.files) folders.get(e.folder).set(f.path,f.bytes);
  }
  return new Map(catalog.map(item=>{
    let count=2;
    for (const bytes of folders.get(item.folder).values()) {
      if (!Number.isSafeInteger(bytes) || bytes<=0) throw new Error("Invalid file size.");
      let n=Math.ceil(bytes/1048576);
      count+=n;
      while (n>1) { n=Math.ceil(n/174); count+=n; }
    }
    return [item.name,{...item,expectedBlocks:count}];
  }));
}

// Both peers sign the same transfer identity. The host signs at the end of
// the byte stream, then the verifier signs a public note after checking it.
// Neither signature establishes that the two keys belong to different people.
function transfer(item,host,verifier,nonce,{bytes,blocks},created) {
  if (!item || item.conditional!==false || !keyID(host) || !keyID(verifier) ||
      host===verifier || !keyID(nonce) || !Number.isSafeInteger(created) ||
      bytes!==item.folderBytes+item.manifestBytes || !Number.isSafeInteger(bytes) ||
      !Number.isSafeInteger(blocks) || blocks!==item.expectedBlocks)
    throw new Error("Invalid transfer identity.");
  return ["repo-ing-retrieval-1",host,verifier,item.name,item.folder,item.manifest,
    nonce,bytes,blocks,created];
}

export function finishToken(secret,item,host,verifier,nonce,result,created) {
  const id=digest(transfer(item,host,verifier,nonce,result,created));
  return JSON.stringify([created,bytesToHex(schnorr.sign(id,secret))]);
}

export function receipt(item,host,verifier,nonce,result,now,run) {
  const automated=run!==undefined;
  if (automated && (item?.name!==pilotName || typeof run!=="string" || !/^[1-9][0-9]{0,17}$/.test(run)))
    throw new Error("Invalid pilot run.");
  const [created,sig]=JSON.parse(result.token);
  const data=transfer(item,host,verifier,nonce,result,created);
  if (created>now+30 || created+day<=now || !signature(sig) ||
      !schnorr.verify(hexToBytes(sig),digest(data),hexToBytes(host)))
    throw new Error("The host receipt was invalid or expired.");
  const {name,folder,manifest}=item,{bytes,blocks}=result;
  const tags=[["d",topic+":check:"+name+":"+host],["t",topic],["expiration",String(created+day)]];
  // The verifier signs the run reference. A reader can compare the event ID
  // against the workflow summary. The number alone cannot attest to GitHub.
  const content=["checked",name,host,folder,manifest,nonce,bytes,blocks,sig];
  if (automated) content.push(run);
  return {
    fields:{kind,tags,created_at:created,content:JSON.stringify(content)},
    row:{state:"checked",name,host,verifier,created,bytes,blocks,...(automated?{run}:{})}
  };
}
