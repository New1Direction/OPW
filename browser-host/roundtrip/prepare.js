import { sha256 } from "@noble/hashes/sha2.js";
import { bytesToHex } from "@noble/hashes/utils.js";
import { IDBBlockstore } from "blockstore-idb";
import { createHeliaLight } from "helia/light";
import { CID } from "multiformats/cid";
import { importSelection } from "../import.js";
import { selectBuild } from "../pilot/limits.js";

// Lock the ordered file list as well as the two roots before making any
// request. Only the host runner gets this module and access to these sources.
const fileDigest="66cbd120a90c22faff231cd30ff8b2825848195e46b02b19bf3f106382adfbf3";
const original="https://huggingface.co/hustvl/yolos-tiny/resolve/95a90f3c189fbfca3bcfc6d7315b9e84d95dc2de/";
// Byte-identical Apache 2.0 text (including whitespace), pinned by commit.
const license="https://raw.githubusercontent.com/google/go-sev-guest/33e009a4b5d6ec448cb55d89405276c2140c50c3/LICENSE";

function approved(item) {
  const build=selectBuild([structuredClone(item)]);
  const files=build.files.map(f=>[f.path,f.bytes,f.sha256,f.cid,f.role]);
  if (build.code!==false || build.manifestBytes!==2396 || build.folderBytes!==25_999_288 ||
      bytesToHex(sha256(new TextEncoder().encode(JSON.stringify(files))))!==fileDigest)
    throw new Error("Unexpected host build.");
  return build;
}

// Leave both gateway attempts and all content checks to importSelection.
// Only replace a failed final gateway request before consuming any data.
export function sources(item,fetcher,onStage) {
  const backups=new Map(item.files.map(f=>[
    "https://ipfs.filebase.io/ipfs/"+f.cid+"?download=true&filename="+encodeURIComponent(f.path),
    f.role==="license"?license:original+encodeURIComponent(f.path)
  ]));
  let used=0;
  return {
    get source() { return !used?"IPFS":used===backups.size?"Pinned originals":"IPFS + pinned originals"; },
    async fetcher(url,options) {
      const backup=backups.get(url);
      if (!backup && !url.startsWith("https://ipfs.6529.io/")) return fetcher(url,options);
      // Limit time to gateway headers. The importer separately bounds reads.
      const timeout=new AbortController();
      const timer=setTimeout(()=>timeout.abort(),6_000);
      let response;
      try {
        response=await fetcher(url,{...options,signal:AbortSignal.any([options.signal,timeout.signal])});
        if (response.status===200 && response.body && !response.redirected) return response;
        await response.body?.cancel();
      } catch {
        options.signal.throwIfAborted();
      } finally {
        clearTimeout(timer);
      }
      options.signal.throwIfAborted();
      if (!backup) throw new Error("Gateway unavailable.");
      used++;
      if (used===1) onStage("fallback");
      if (backup===license) return fetcher(backup,options);
      // The pinned resolve URL redirects to a signed CDN URL. The host CSP
      // restricts redirect hops. Never forward the signed URL to logs.
      response=await fetcher(backup,{...options,redirect:"follow"});
      if (!response.redirected) return response;
      if (!/^https:\/\/(?:huggingface\.co|[a-z0-9.-]+\.hf\.co)$/.test(new URL(response.url).origin) ||
          response.status!==200 || !response.body) {
        await response.body?.cancel();
        throw new Error("Unexpected source redirect.");
      }
      return new Response(response.body);
    }
  };
}

export async function pinLocal(node,item,signal) {
  for (const root of [item.folder,item.manifest]) {
    const cid=CID.parse(root);
    const options={signal,offline:true};
    for await (const _ of node.pins.add(cid,options)) signal.throwIfAborted();
    signal.throwIfAborted();
    if (!await node.pins.isPinned(cid,options)) throw new Error("Local pin failed.");
  }
  signal.throwIfAborted();
}

export async function prepare(item,signal,onStage=()=>{}) {
  signal.throwIfAborted();
  const build=approved(item);
  const input=sources(build,fetch,onStage);
  const db="opw-roundtrip-"+crypto.randomUUID();
  const store=new IDBBlockstore(db);
  let node,cleanup;
  async function dispose() {
    try { await node?.stop(); }
    finally {
      try { await store.close(); }
      finally { await store.destroy(); }
    }
  }
  const close=()=>cleanup??=dispose();
  try {
    await store.open();
    onStage("import");
    await importSelection({items:[build],store,signal,fetcher:input.fetcher});
    onStage("pinning");
    // No routers, peer discovery or block brokers. Traversal must succeed
    // using only the blocks in this run's newly created database.
    node=createHeliaLight({blockstore:store});
    await pinLocal(node,build,signal);
    onStage("pinned");
    return {db,source:input.source,close};
  } catch (error) {
    await close();
    throw error;
  }
}
