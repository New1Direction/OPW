import { sha256 } from "@noble/hashes/sha2.js";
import { bytesToHex } from "@noble/hashes/utils.js";
import { importer } from "ipfs-unixfs-importer";
import { fixedSize } from "ipfs-unixfs-importer/chunker";
import { balanced } from "ipfs-unixfs-importer/layout";
import { CID } from "multiformats/cid";

const manifests="https://raw.githubusercontent.com/6529-Collections/6529-ai/9f785a1f8e05595afb31355590e784da61d1c5ec/pins/registry/manifests/";
const chunkBytes=1_048_576;

// The caller expands selected folders to include ALL sibling builds. Require
// the reviewed ID pair for every conditional sibling before any request.
function validate(items) {
  const folders=new Map();
  for (const item of items) {
    if (typeof item.conditional!=="boolean" || !/^[a-z0-9][a-z0-9_.-]*$/.test(item.name) ||
        !/^bafybei[a-z2-7]{52}$/.test(item.folder) || !/^bafkrei[a-z2-7]{52}$/.test(item.manifest) ||
        !Number.isSafeInteger(item.manifestBytes) || item.manifestBytes<=0 || item.manifestBytes>chunkBytes)
      throw new Error("Invalid registry entry or missing IPFS identifiers.");
    if (item.conditional) {
      const pair=new TextEncoder().encode(item.folder+"\n"+item.manifest);
      if (bytesToHex(sha256(pair))!==item.pairHash) throw new Error("Check the IDs from the license review.");
    }
    if (!folders.has(item.folder)) folders.set(item.folder,{files:new Map(),selected:[],size:item.folderBytes});
    const group=folders.get(item.folder);
    if (item.folderBytes!==group.size) throw new Error("Conflicting folder sizes.");
    if (item.selected) group.selected.push(item);
    for (const file of item.files) {
      const existing=group.files.get(file.path);
      if (!/^[A-Za-z0-9_][A-Za-z0-9_. -]*$/.test(file.path) ||
          (item.conditional?file.cid!==undefined:!/^baf(?:ybei|krei)[a-z2-7]{52}$/.test(file.cid)) ||
          !/^[a-f0-9]{64}$/.test(file.sha256) ||
          !Number.isSafeInteger(file.bytes) || file.bytes<=0 ||
          (existing && (existing.cid!==file.cid || existing.sha256!==file.sha256 || existing.bytes!==file.bytes)))
        throw new Error("Invalid file or conflicting folder entries.");
      group.files.set(file.path,file);
    }
  }
  if (!folders.size) throw new Error("Select a model to host.");
  for (const {files,selected,size} of folders.values()) {
    if (!selected.length || !files.size || [...files.values()].reduce((n,f)=>n+f.bytes,0)!==size)
      throw new Error("Incomplete shared folder. Refresh the catalog and retry.");
  }
  return folders;
}

// Abort stalled fetches and reads, but allow time for local writes. Switch
// gateway only before any of this file's data has reached the staging store.
async function* download(urls,size,label,{fetcher,signal,advance}) {
  for (const url of urls) {
    signal.throwIfAborted();
    const request=new AbortController();
    const abort=()=>request.abort();
    signal.addEventListener("abort",abort,{once:true});
    let reader,timer,received=0;
    const arm=()=>{timer=setTimeout(abort,45_000);};
    try {
      arm();
      const response=await fetcher(url,{
        signal:request.signal,mode:"cors",redirect:"error",credentials:"omit",
        referrerPolicy:"no-referrer",cache:"no-store"
      });
      clearTimeout(timer);
      // Count decoded bytes below. Content-Length describes the wire format
      // and CORS may hide the Content-Encoding header for compressed files.
      if (response.status!==200 || !response.body || response.redirected)
        throw new Error("Unexpected response");
      reader=response.body.getReader();
      while (true) {
        signal.throwIfAborted();
        arm();
        const {done,value}=await reader.read();
        clearTimeout(timer);
        signal.throwIfAborted();
        if (done) break;
        received+=value.byteLength;
        if (received>size) throw new Error("File larger than expected");
        advance(value.byteLength,label);
        yield value;
      }
      if (received!==size) throw new Error("Incomplete response");
      return;
    } catch {
      signal.throwIfAborted();
      if (received || url===urls.at(-1)) throw new Error("Could not download "+label+" in full. Try again later.");
    } finally {
      clearTimeout(timer);
      signal.removeEventListener("abort",abort);
      abort();
      reader?.cancel().catch(()=>{});
    }
  }
}

async function* fileData(folder,file,context) {
  const name=encodeURIComponent(file.path),path=folder+"/"+name;
  const urls=["https://ipfs.filebase.io/ipfs/"+(file.cid??path)+"?download=true&filename="+name];
  if (file.bytes<50e9) urls.unshift("https://ipfs.6529.io/ipfs/"+path+"?download=true");
  const hash=sha256.create();
  for await (const part of download(urls,file.bytes,file.path,context)) {
    hash.update(part);
    yield part;
  }
  if (bytesToHex(hash.digest())!==file.sha256) throw new Error("SHA-256 mismatch for "+file.path+".");
}

async function manifest(item,context) {
  const data=new Uint8Array(item.manifestBytes);
  const label=item.name+".json";
  let offset=0;
  for await (const part of download([manifests+label],data.length,label,context)) {
    data.set(part,offset);
    offset+=part.byteLength;
  }
  const cid=CID.parse(item.manifest);
  if (bytesToHex(cid.multihash.digest)!==bytesToHex(sha256(data)))
    throw new Error("Manifest verification failed for "+item.name+".");
  return {cid,data};
}

// Use an isolated blockstore. Connect it to peers only once this resolves,
// and discard it on every error or cancellation, including partial imports.
export async function importSelection({items,store,signal=new AbortController().signal,onProgress=()=>{},fetcher=fetch}) {
  signal.throwIfAborted();
  const groups=validate(items);
  let bytes=0,previous="",last=0;
  const roots=new Map();
  const context={fetcher,signal,advance(n,label) {
    bytes+=n;
    if (label!==previous || Date.now()-last>=125) {
      onProgress({bytes,label});
      previous=label;
      last=Date.now();
    }
  }};
  const staging={
    async put(cid,data) {
      signal.throwIfAborted();
      // IndexedDB clones the entire backing buffer of a typed array.
      await store.put(cid,data.byteLength===data.buffer.byteLength?data:data.slice(),{signal});
      signal.throwIfAborted();
      return cid;
    }
  };
  for (const [folder,{files,selected}] of groups) {
    for (const item of selected) {
      const {cid,data}=await manifest(item,context);
      await staging.put(cid,data);
      roots.set(item.manifest,cid);
    }
    const source=Array.from(files.values(),file=>({path:file.path,content:fileData(folder,file,context)}));
    // 6529 cidProfile 2 (pins/README.md) uses 174 links per interior node,
    // unlike the newer UnixFS 2025 profile's 1024 links.
    const entries=importer(source,staging,{
      cidVersion:1,rawLeaves:true,fieldOrder:"links-first",wrapWithDirectory:true,
      chunker:fixedSize({chunkSize:chunkBytes}),layout:balanced({maxChildrenPerNode:174}),
      fileImportConcurrency:1,blockWriteConcurrency:1
    });
    let checked=0;
    for await (const {cid,path} of entries) {
      if (path==="") {
        if (cid.toString()!==folder) throw new Error("Folder CID verification failed.");
        roots.set(folder,cid);
      } else {
        const file=files.get(path);
        // Conditional entries give only file SHA-256. Their verified folder
        // CID authenticates the full set of child CIDs and filenames.
        if (!file || (file.cid && file.cid!==cid.toString())) throw new Error("File CID mismatch for "+path+".");
        if (file.role==="weights") roots.set(cid.toString(),cid);
        checked++;
      }
    }
    if (!roots.has(folder) || checked!==files.size) throw new Error("Incomplete folder import.");
  }
  signal.throwIfAborted();
  onProgress({bytes,label:previous});
  return [...roots.values()];
}
