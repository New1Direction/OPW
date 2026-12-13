import { code as dagPB, decode } from "@ipld/dag-pb";
import { sha256 } from "@noble/hashes/sha2.js";
import { bytesToHex } from "@noble/hashes/utils.js";
import { UnixFS } from "ipfs-unixfs";
import { equals } from "multiformats/bytes";
import { CID } from "multiformats/cid";
import { code as raw } from "multiformats/codecs/raw";

// The same fixed-size raw leaves and balanced UnixFS layout as import.js.
const chunk=1_048_576,fanout=174;
const size=n=>Number.isSafeInteger(n) && n>0;
const validCID=(cid,codec)=>cid.version===1 && cid.code===codec &&
  cid.multihash.code===0x12 && cid.multihash.size===32;

function catalogCID(value,codec) {
  const cid=CID.parse(value);
  if (cid.toString()!==value || !validCID(cid,codec)) throw new Error("Unsupported catalog CID.");
  return cid;
}

// Only a public catalog selection determines the roots, sizes and filenames.
// A shared folder needs all sibling files but only the chosen build's manifest.
function plan(items) {
  const selected=items.filter(e=>e.selected);
  if (selected.length!==1 || selected[0].selected!==true) throw new Error("Select one public build.");
  const item=selected[0],files=new Map(),names=new Set();
  const folder=catalogCID(item.folder,dagPB);
  for (const entry of items) {
    if (entry.conditional!==false || typeof entry.name!=="string" || !/^[a-z0-9][a-z0-9_.-]{0,127}$/.test(entry.name) ||
        names.has(entry.name) || entry.folder!==item.folder || entry.folderBytes!==item.folderBytes ||
        !size(entry.manifestBytes) || entry.manifestBytes>chunk || !entry.files.length)
      throw new Error("Invalid public catalog selection.");
    names.add(entry.name);
    catalogCID(entry.manifest,raw);
    const paths=new Set();
    for (const file of entry.files) {
      const old=files.get(file.path);
      if (typeof file.path!=="string" || !/^[A-Za-z0-9_][A-Za-z0-9_. -]*$/.test(file.path) || paths.has(file.path) ||
          !size(file.bytes) || !/^[a-f0-9]{64}$/.test(file.sha256) ||
          (old && (old.cid!==file.cid || old.bytes!==file.bytes || old.sha256!==file.sha256)))
        throw new Error("Duplicate or invalid file in the catalog.");
      catalogCID(file.cid,file.bytes<=chunk?raw:dagPB);
      paths.add(file.path);
      files.set(file.path,file);
    }
  }
  const total=item.folderBytes+item.manifestBytes;
  if (!size(total) || [...files.values()].reduce((sum,f)=>sum+f.bytes,0)!==item.folderBytes)
    throw new Error("Incomplete public folder.");
  return {item,folder,files,total};
}

// readBlock must read exclusively from the designated peer. No store, URL
// fallback, or cross-peer lookup is available here. Authenticate each block
// before decoding links and never hold the whole file in memory.
export async function verifyRetrieval({items,readBlock,signal=new AbortController().signal,onProgress=()=>{}}) {
  signal.throwIfAborted();
  const {item,folder,files,total}=plan(items);
  let bytes=0,blocks=0,last=0,previous="";
  function advance(n,label) {
    bytes+=n;
    const now=Date.now();
    if (bytes<total && (label!==previous || now-last>=125)) {
      onProgress({bytes,label});
      previous=label;
      last=now;
    }
  }
  async function block(cid,codec,expected) {
    signal.throwIfAborted();
    if (!validCID(cid,codec)) throw new Error("Unsupported IPFS block.");
    const data=await readBlock(cid,signal);
    signal.throwIfAborted();
    if (!(data instanceof Uint8Array) || !data.length || data.length>chunk ||
        (expected!==undefined && data.length!==expected)) throw new Error("Incorrect IPFS block size.");
    if (!equals(sha256(data),cid.multihash.digest)) throw new Error("IPFS block CID mismatch.");
    blocks++;
    return data;
  }

  // Derive depth, branching and exact logical sizes from the trusted file
  // size, even for the last, partly filled subtree. Compare cumulative DAG
  // sizes separately because they include the encoded interior blocks.
  async function walk(link,length,capacity,file,hash) {
    const leaf=capacity===chunk;
    const data=await block(link.Hash,leaf?raw:dagPB,leaf?length:undefined);
    let stored=data.length;
    if (leaf) {
      hash.update(data);
      advance(length,file.path);
    } else {
      const {Data,Links}=decode(data);
      const span=capacity/fanout;
      if (Links.length!==Math.ceil(length/span) || Links.some(child=>child.Name!==""))
        throw new Error("Unexpected UnixFS file links.");
      const sizes=Links.map((_,i)=>Math.min(length-i*span,span));
      const expected=new UnixFS({type:"file",blockSizes:sizes.map(BigInt)}).marshal();
      if (!Data || !equals(Data,expected)) throw new Error("Unexpected UnixFS file layout.");
      for (let i=0;i<Links.length;i++) stored+=await walk(Links[i],sizes[i],span,file,hash);
    }
    if (link.Tsize!==stored) throw new Error("Incorrect cumulative IPFS size.");
    return stored;
  }

  await block(CID.parse(item.manifest),raw,item.manifestBytes);
  advance(item.manifestBytes,item.name+".json");
  const {Data,Links}=decode(await block(folder,dagPB));
  if (!Data || !equals(Data,new UnixFS({type:"directory"}).marshal()) || Links.length!==files.size)
    throw new Error("Unexpected IPFS folder contents.");
  const seen=new Set();
  for (const {Name,Hash} of Links) {
    if (seen.has(Name) || files.get(Name)?.cid!==Hash.toString())
      throw new Error("IPFS folder path or file CID mismatch.");
    seen.add(Name);
  }
  for (const link of Links) {
    const file=files.get(link.Name),hash=sha256.create();
    let capacity=chunk;
    while (capacity<file.bytes) capacity*=fanout;
    await walk(link,file.bytes,capacity,file,hash);
    if (bytesToHex(hash.digest())!==file.sha256) throw new Error("File SHA-256 mismatch for "+file.path+".");
  }
  signal.throwIfAborted();
  if (bytes!==total) throw new Error("Incomplete retrieval.");
  onProgress({bytes,label:Links.at(-1).Name});
  signal.throwIfAborted();
  return {bytes,blocks};
}
