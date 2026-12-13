// Single, time-boxed integration test for the first real public request.
export const deadline=Date.UTC(2026,11,14,19,19,7);
export const name="yolos-tiny",bytes=26_001_684,blocks=32;
export const runID=id=>typeof id==="string" && /^[1-9][0-9]{0,17}$/.test(id);
export const digest=id=>typeof id==="string" && /^[0-9a-f]{64}$/.test(id);
export const catalogSHA="bq7UlJN7fLuwX/jTml/moBWbkVdyDUcjASKaX0VjEVU=";

export function selectBuild(catalog) {
  const entries=catalog.filter(e=>e.name===name);
  const [item]=entries;
  if (entries.length!==1 || item.repo!=="hustvl/yolos-tiny" || item.conditional!==false ||
      item.folder!=="bafybeie5racfgp5j4aludzjhxm534ycbtutm7jw3zt2k2imlu2odqra22i" ||
      item.manifest!=="bafkreibrmjbz2fufuha4zjk5ut4gog65o4ht6rp26wcc3pwwqpokprxari" ||
      item.folderBytes+item.manifestBytes!==bytes || item.files.length!==5 ||
      catalog.some(e=>e!==item && e.folder===item.folder)) throw new Error("Unexpected pilot build.");
  return {...item,selected:true};
}

export function candidate(snapshot,now=Date.now()) {
  if (now>=deadline || !snapshot?.ready) return;
  const {reports,receipts}=snapshot;
  const eligible=reports.filter(r=>r.name===name && r.checkable===true && r.pilot===true &&
    ["verified","sharing"].includes(r.state) && digest(r.pubkey) &&
    Number.isSafeInteger(r.created) && r.created<=now/1000+30 && r.created+180>now/1000 &&
    !receipts.some(c=>c.host===r.pubkey && c.name===name));
  return eligible.sort((a,b)=>b.created-a.created)[0]?.pubkey;
}

export function matches(row,host,verifier,run) {
  return row?.name===name && row.host===host && row.verifier===verifier &&
    digest(row.id) && digest(host) && digest(verifier) && host!==verifier &&
    runID(run) && row.run===run && row.bytes===bytes && row.blocks===blocks;
}

// Only exchange routable IPv4 UDP candidates for the Internet test. ICE has
// its own network path separate from HTTP. Do not pass through local, mDNS,
// TCP, cloud metadata or special-use addresses from untrusted signaling.
function publicIP(ip) {
  if (!/^(?:0|[1-9]\d{0,2})(?:\.(?:0|[1-9]\d{0,2})){3}$/.test(ip)) return false;
  const [a,b,c,d]=ip.split(".").map(Number);
  if (a===0 || a===10 || a===127 || a>=224 || Math.max(b,c,d)>255 ||
      a===100 && b>=64 && b<=127 || a===169 && b===254 || a===172 && b>=16 && b<=31 ||
      a===192 && (b===0 || b===168 || b===88 && c===99) ||
      a===198 && (b===18 || b===19 || b===51 && c===100) || a===203 && b===0 && c===113 ||
      ip==="168.63.129.16") return false;
  return true;
}

export function internetSDP(sdp) {
  const clean=[];
  let count=0;
  for (const line of sdp.split(/\r?\n/)) {
    if (!line) continue;
    if (/[^ -~]/.test(line)) throw new Error("Unsupported connection details.");
    if (line.startsWith("a=candidate:")) {
      const parts=line.split(" ");
      const [foundation,component,transport,priority,address,port,typ,kind]=parts;
      if (++count>20 || !/^a=candidate:[A-Za-z0-9+/]{1,32}$/.test(foundation) ||
          component!=="1" || transport?.toLowerCase()!=="udp" || !/^\d{1,10}$/.test(priority) ||
          !publicIP(address) || !/^[1-9]\d{3,4}$/.test(port) || +port<1024 || +port>65535 ||
          typ!=="typ" || !["host","srflx"].includes(kind)) continue;
      clean.push(parts.slice(0,8).join(" "));
    } else if (line.startsWith("c=")) clean.push("c=IN IP4 0.0.0.0");
    else if (/^m=application \d+ UDP\/DTLS\/SCTP webrtc-datachannel$/.test(line))
      clean.push("m=application 9 UDP/DTLS/SCTP webrtc-datachannel");
    else if (/^(?:[vost]=|a=(?:group|msid-semantic|ice-ufrag|ice-pwd|ice-options|fingerprint|setup|mid|sctp-port|max-message-size|tls-id):|a=end-of-candidates$)/.test(line))
      clean.push(line);
  }
  return clean.join("\r\n")+"\r\n";
}
