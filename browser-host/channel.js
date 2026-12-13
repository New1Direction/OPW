import { verifyRetrieval } from "./retrieval.js";

const frameSize=16*1024,blockSize=1024*1024,tokenLimit=4096;
const invalid=()=>new Error("Unexpected message from the transfer peer.");

// One ordered, reliable DataChannel per attempt. The caller owns the peer
// connection and closes it on either outcome. Bound both ends' JS buffers,
// including when the other side sends faster than we can hash or rejects us.
async function transfer(channel,external,run,limiter) {
  external?.throwIfAborted();
  if (channel.readyState!=="open" || !channel.ordered ||
      channel.maxRetransmits!=null || channel.maxPacketLifeTime!=null)
    throw new Error("An open, reliable, ordered channel is required.");
  const controller=new AbortController();
  const signal=external?AbortSignal.any([controller.signal,external]):controller.signal;
  const queue=[];
  let wake,timer;
  const resume=()=>{wake?.();wake=null;};
  const pause=()=>new Promise(resolve=>{wake=resolve;});
  const disconnected=()=>controller.abort(new Error("The transfer peer disconnected."));
  const stalled=()=>controller.abort(new Error("The transfer stalled."));
  function progress() {
    clearTimeout(timer);
    timer=setTimeout(stalled,45_000);
  }
  function message({data}) {
    if (queue.length>=256 || (typeof data==="string" ? data.length>tokenLimit+6 :
      !(data instanceof ArrayBuffer) || !data.byteLength || data.byteLength>frameSize))
      return controller.abort(invalid());
    queue.push(data);
    resume();
  }
  async function next() {
    while (!queue.length) {
      signal.throwIfAborted();
      await pause();
    }
    signal.throwIfAborted();
    progress();
    return queue.shift();
  }
  async function send(data,drain=false) {
    while (channel.bufferedAmount>512*1024) {
      signal.throwIfAborted();
      await pause();
    }
    signal.throwIfAborted();
    if (limiter && typeof data!=="string") {
      await limiter.take(data.byteLength,signal);
      signal.throwIfAborted();
    }
    if (drain) channel.bufferedAmountLowThreshold=0;
    channel.send(data);
    progress();
    // The caller can tear down the entire peer connection on return.
    while (drain && channel.bufferedAmount) {
      signal.throwIfAborted();
      await pause();
    }
  }
  channel.binaryType="arraybuffer";
  channel.bufferedAmountLowThreshold=256*1024;
  channel.addEventListener("message",message);
  channel.addEventListener("bufferedamountlow",resume);
  channel.addEventListener("error",disconnected);
  channel.addEventListener("close",disconnected);
  let stop;
  const aborted=new Promise((_,reject)=>{
    stop=()=>{resume();reject(signal.reason);};
    signal.addEventListener("abort",stop,{once:true});
  });
  progress();
  try {
    // A blocked local read or signer cannot keep this attempt open.
    return await Promise.race([aborted,run({signal,next,send})]);
  } finally {
    clearTimeout(timer);
    signal.removeEventListener("abort",stop);
    channel.removeEventListener("message",message);
    channel.removeEventListener("bufferedamountlow",resume);
    channel.removeEventListener("error",disconnected);
    channel.removeEventListener("close",disconnected);
  }
}

const counters=({bytes,blocks})=>bytes+" "+blocks;

export async function serveBlocks({channel,items,store,signal,finish,limiter}) {
  return transfer(channel,signal,async({signal,next,send})=>{
    // Either side can attach its listener first. Repeat the greeting once
    // when the verifier announces itself, in case it missed our first one.
    await send("ready");
    let request=await next();
    if (request==="hello") {
      await send("ready");
      request=await next();
    }
    if (request!=="begin") throw invalid();

    // Both ends traverse the same authenticated DAG. No peer-supplied CID
    // ever reaches this store. Release each block only after the local walk
    // validated it, without a request round trip per block.
    let pending;
    async function flush() {
      if (!pending) return;
      const {cid,data}=pending;
      pending=null;
      await send(cid+" "+data.byteLength);
      for (let offset=0;offset<data.length;offset+=frameSize)
        await send(data.subarray(offset,offset+frameSize));
    }
    const result=await verifyRetrieval({items,signal,async readBlock(cid) {
      await flush();
      signal.throwIfAborted();
      // IDBBlockstore.get yields one complete block. Only this session's
      // local store is used, never Helia's network-backed blockstore.
      let data;
      for await (const chunk of store.get(cid,{signal})) {
        if (data || !(chunk instanceof Uint8Array) || !chunk.length || chunk.length>blockSize)
          throw new Error("Invalid local IPFS block.");
        data=chunk;
      }
      if (!data) throw new Error("Missing local IPFS block.");
      pending={cid,data};
      return data;
    }});
    await flush();
    // A fresh end marker prevents the receiver from pre-acknowledging a
    // known byte count without draining this ordered stream.
    const end=counters(result)+" "+crypto.randomUUID();
    await send("sent "+end);
    if (await next()!=="checked "+end) throw invalid();
    signal.throwIfAborted();
    const token=await finish(result);
    if (typeof token!=="string" || !token.length || token.length>tokenLimit) throw invalid();
    await send("token "+token);
    if (await next()!=="ack") throw invalid();
    return result;
  },limiter);
}

export async function checkBlocks({channel,items,signal,onProgress}) {
  return transfer(channel,signal,async({signal,next,send})=>{
    await send("hello");
    if (await next()!=="ready") throw invalid();
    await send("begin");
    let first=true;
    const result=await verifyRetrieval({items,signal,onProgress,async readBlock(cid) {
      let header=await next();
      if (first && header==="ready") header=await next();
      first=false;
      if (typeof header!=="string") throw invalid();
      const size=Number(header.split(" ")[1]);
      if (!Number.isInteger(size) || size<=0 || size>blockSize || header!==cid+" "+size)
        throw invalid();
      const data=new Uint8Array(size);
      for (let offset=0;offset<size;offset+=frameSize) {
        const frame=await next();
        if (!(frame instanceof ArrayBuffer) || frame.byteLength!==Math.min(frameSize,size-offset))
          throw invalid();
        data.set(new Uint8Array(frame),offset);
      }
      return data;
    }});
    const end=await next(),prefix="sent "+counters(result)+" ";
    if (typeof end!=="string" || !end.startsWith(prefix) ||
        !/^[a-f0-9-]{36}$/.test(end.slice(prefix.length))) throw invalid();
    await send("checked "+end.slice(5));
    const signed=await next();
    if (typeof signed!=="string" || !signed.startsWith("token ") || signed.length<=6)
      throw invalid();
    await send("ack",true);
    return {...result,token:signed.slice(6)};
  });
}
