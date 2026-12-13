import { IDBBlockstore } from "blockstore-idb";
import { CID } from "multiformats/cid";
import { createPeer, listenAddress, announce } from "./peer.js";
import { importSelection } from "./import.js";

function wait(ms,signal) {
  return new Promise(resolve=>{
    function finish() {
      clearTimeout(timer);
      signal.removeEventListener("abort",finish);
      resolve();
    }
    const timer=setTimeout(finish,ms);
    signal.addEventListener("abort",finish,{once:true});
  });
}

// A circuit reservation can expire, and an established outbound connection
// alone does not mean that another client can dial this browser.
export async function advertise(peer,roots,signal,report) {
  const sent=new Set();
  const due=new Map();
  let address="",last="";
  while (!signal.aborted) {
    const current=listenAddress(peer)?.toString() || "";
    const peers=peer.getPeers().length;
    if (address!==current || !peers) {
      sent.clear();
      due.clear();
      address=current;
    }
    const key=[peers,current,sent.size].join(" ");
    if (last!==key) {
      report({phase:"network",peers,relay:!!current,announced:sent.size,roots:roots.length});
      last=key;
    }
    const cid=peers && current && roots.find(c=>!sent.has(c) && (due.get(c)||0)<=Date.now());
    if (!cid) {
      await wait(3000,signal);
      continue;
    }
    try {
      const request=AbortSignal.any([signal,AbortSignal.timeout(30000)]);
      if (await announce(peer.services.dht,cid,request)) sent.add(cid);
    } catch {
      // Provider records are best effort. Retry when the routing table fills.
    }
    due.set(cid,Date.now()+60000);
    await wait(350,signal);
  }
}

export async function runSession(items,db,signal,report,create=createPeer,fetcher=fetch,limiter) {
  const store=new IDBBlockstore(db);
  let node;
  try {
    await store.open();
    signal.throwIfAborted();
    const ids=await importSelection({items,store,signal,fetcher,
      onProgress:event=>report({phase:"download",...event})});
    signal.throwIfAborted();
    report({phase:"pinning"});
    node=create(store,{},limiter);
    const pins=new Set(items.filter(e=>e.selected).flatMap(e=>[e.folder,e.manifest]));
    // The verified folder already includes all child file blocks. Pin it
    // recursively once, and separately pin each selected manifest.
    for (const root of pins) {
      for await (const _ of node.pins.add(CID.parse(root),{signal,offline:true})) {
        signal.throwIfAborted();
      }
    }
    signal.throwIfAborted();
    report({phase:"connecting"});
    await node.start();
    signal.throwIfAborted();
    // Advertise folders before their manifests and individual weights.
    const roots=ids.slice().sort((a,b)=>Number(pins.has(b.toString()))-Number(pins.has(a.toString())));
    await advertise(node.libp2p,roots,signal,report);
  } finally {
    try { await node?.stop(); } finally { await store.close(); }
  }
}
