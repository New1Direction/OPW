// One session, one FIFO bucket. Debit before releasing data to either
// transport, never refund on disconnect (a peer may already have the bytes).
// IPFS charges include Bitswap framing. WebRTC charges binary blocks.
// ICE, signaling, routing, encryption and lower-level overhead are extra.
export const chunkSize=16*1024;
const maxQueue=16;

export function validateLimits(limits) {
  if (!Number.isSafeInteger(limits?.rate) || limits.rate<1 || limits.rate>10_000_000 ||
      !Number.isSafeInteger(limits?.total) || limits.total<1 || limits.total>10_000_000_000_000)
    throw new Error("Invalid upload limits.");
  return limits;
}

function validSize(n) {
  return Number.isSafeInteger(n) && n>0 && n<=chunkSize;
}

export function createUploadLimit(limits,report,signal) {
  const {rate,total}=validateLimits(limits);
  const queue=[];
  let sent=0,last=performance.now(),credits=0,lastReport=-Infinity,timer,closed;
  const event=phase=>({phase,sent,rate,total});
  function close(reason) {
    if (closed) return;
    closed=reason;
    clearTimeout(timer);
    for (const item of queue.splice(0)) item.reject(reason);
    signal.removeEventListener("abort",stop);
  }
  const stop=()=>close(signal.reason);
  signal.throwIfAborted();
  signal.addEventListener("abort",stop,{once:true});
  function quota() {
    close(new Error("Upload allowance exhausted."));
    report(event("quota"));
  }
  function pump() {
    while (queue.length) {
      const {n,resolve,request}=queue[0];
      if (request?.aborted) {
        queue.shift().reject(request.reason);
        continue;
      }
      // Refuse an entire frame if it cannot fit, including when two peers
      // request the last few bytes at the same time.
      if (n>total-sent) return quota();
      const now=performance.now();
      credits=Math.min(chunkSize,credits+(now-last)*rate/1000);
      last=now;
      if (credits<n) {
        timer=setTimeout(pump,Math.ceil((n-credits)*1000/rate));
        return;
      }
      credits-=n;
      sent+=n;
      queue.shift();
      resolve();
      if (now-lastReport>=250 || sent===total) {
        lastReport=now;
        report(event("upload"));
      }
      if (sent===total) return quota();
    }
  }
  return {
    async take(n,request) {
      if (closed) throw closed;
      if (!validSize(n) || queue.length>=maxQueue) throw new Error("Invalid or busy upload request.");
      return new Promise((resolve,reject)=>{
        queue.push({n,resolve,reject,request});
        if (queue.length===1) pump();
      });
    }
  };
}

// Only the parent holding the hosting lock can issue a grant. Each private
// port belongs to one frame. No peer or relay can select an ID or a size.
export function frameLimiter(port,signal,stop) {
  const waiting=new Map();
  let id=0;
  function finish(id,error) {
    const job=waiting.get(id);
    if (!job) return;
    waiting.delete(id);
    clearTimeout(job.timer);
    if (error) job.reject(error); else job.resolve();
  }
  signal.addEventListener("abort",()=>{
    for (const id of waiting.keys()) finish(id,signal.reason);
  },{once:true});
  port.onmessage=({data})=>{
    if (data==="stop") return stop();
    if (data?.type==="grant") finish(data.id);
    else if (data?.type==="reject") finish(data.id,new Error("Upload denied."));
    else stop();
  };
  port.onmessageerror=stop;
  return {
    async take(bytes) {
      signal.throwIfAborted();
      if (!validSize(bytes) || waiting.size>=maxQueue) throw new Error("Invalid or busy IPFS upload.");
      const key=++id;
      await new Promise((resolve,reject)=>{
        const timer=setTimeout(()=>finish(key,new Error("Upload authorization timed out.")),30000);
        waiting.set(key,{resolve,reject,timer});
        try { port.postMessage({phase:"take",id:key,bytes}); }
        catch (error) { finish(key,error); }
      });
      signal.throwIfAborted();
    }
  };
}

// Helia's Bitswap sender honors send() === false by awaiting onDrain()
// before its next message or close. Wrap negotiated streams before Bitswap
// starts, so all peers, retries and batched messages share the same budget.
// The stream is a byte stream. Splitting a length-prefixed protobuf message
// into bounded writes preserves its framing without buffering a second copy.
export const protocol="/ipfs/bitswap/1.2.0";
export function limitBitswap(limiter) {
  return (stream,connection,next)=>{
    let pending,writing=false;
    function send(data) {
      if (pending || writing || !Number.isSafeInteger(data?.byteLength) ||
          data.byteLength<1 || data.byteLength>4*1024*1024+8) throw new Error("Invalid Bitswap write.");
      pending=data;
      return false;
    }
    async function onDrain(options) {
      if (!pending || writing) throw new Error("No pending Bitswap write.");
      writing=true;
      const data=pending;
      pending=undefined;
      try {
        for (let offset=0;offset<data.byteLength;offset+=chunkSize) {
          options?.signal?.throwIfAborted();
          const part=data.subarray(offset,Math.min(offset+chunkSize,data.byteLength));
          await limiter.take(part.byteLength,options?.signal);
          options?.signal?.throwIfAborted();
          if (!stream.send(part)) await stream.onDrain(options);
        }
      } finally { writing=false; }
    }
    next(new Proxy(stream,{
      get(target,key) {
        if (key==="send") return send;
        if (key==="onDrain") return onDrain;
        const value=Reflect.get(target,key,target);
        // Stream methods require the original receiver. The logger is a
        // callable object with its own trace/error methods, not a method.
        return typeof value==="function" && key!=="log"?value.bind(target):value;
      }
    }),connection);
  };
}
