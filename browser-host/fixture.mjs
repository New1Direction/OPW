import { createHash } from "node:crypto";

// Independent UnixFS protobuf fixture. Two raw leaves of 1 MiB and 31 bytes
// give a 104-byte file root. The cumulative size, including that block, goes
// into a 115-byte directory block with sorted README.txt and fixture.bin links.
const folder="bafybeib4q3fo4nj6iwazxfcjv33xpxi3yljttm3mldz2pr45ss2jhe54zm";
const manifest="bafkreicecnx2gvntm6fbcrvnc336qze6st5u7qq7457igegamd3bzkx7ri";
const payload=Buffer.alloc(1_048_576+31,165);
const readme=Buffer.from("hello world\n");
const hash=bytes=>createHash("sha256").update(bytes).digest("hex");
const weight={path:"fixture.bin",role:"weights",bytes:payload.length,sha256:hash(payload),
  cid:"bafybeiegjh5f3uet5bhwaxl5qevk2ocp6obggeucvygncbaayqwwfyzj6m"};
const note={path:"README.txt",role:"model-card",bytes:readme.length,sha256:hash(readme),
  cid:"bafkreifjjcie6lypi6ny7amxnfftagclbuxndqonfipmb64f2km2devei4"};
const item={name:"fixture",selected:true,conditional:false,folder,manifest,manifestBytes:2,
  folderBytes:payload.length+readme.length,files:[weight,note]};

export { item, folder, manifest, payload, readme, weight, note, hash };
