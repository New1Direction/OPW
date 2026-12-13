import { build } from "esbuild";
import { readFile, readdir, writeFile } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import path from "node:path";

process.chdir(fileURLToPath(new URL(".",import.meta.url)));
const result=await build({
  entryPoints:["frame.js"],platform:"browser",bundle:true,format:"esm",target:"es2022",
  outfile:"../docs/host-session.min.js",minify:true,legalComments:"eof",metafile:true,write:false,
  banner:{js:"/* Generated from browser-host/frame.js. Third-party notices in host-licenses.txt */"}
});

const client=result.outputFiles[0];
await writeFile(client.path,client.text.replace(/[ \t]+$/gm,""));

const pool=await build({
  entryPoints:["pool-wire.js"],platform:"browser",bundle:true,format:"esm",target:"es2022",
  outfile:"../docs/pool-wire.min.js",minify:true,legalComments:"eof",metafile:true,
  banner:{js:"/* Generated from browser-host/pool-wire.js. Third-party notices in host-licenses.txt */"}
});

const direct=await build({
  entryPoints:["direct.js"],platform:"browser",bundle:true,format:"esm",target:"es2022",
  outfile:"../docs/direct.min.js",minify:true,legalComments:"eof",metafile:true,
  banner:{js:"/* Generated from browser-host/direct.js. Third-party notices in host-licenses.txt */"}
});

const download=await build({
  entryPoints:["download.js"],platform:"browser",bundle:true,format:"esm",target:"es2022",
  outfile:"../docs/download.min.js",minify:true,legalComments:"eof",metafile:true,
  banner:{js:"/* Generated from browser-host/download.js. Third-party notices in host-licenses.txt */"}
});

// Only ship notices for modules that contributed code. The last node_modules
// boundary identifies the installed package even for nested or scoped modules.
const roots=new Set();
for (const output of [...Object.values(result.metafile.outputs),...Object.values(pool.metafile.outputs),...Object.values(direct.metafile.outputs),...Object.values(download.metafile.outputs)]) {
  for (const [file,{bytesInOutput}] of Object.entries(output.inputs)) {
    if (!bytesInOutput) continue;
    const root=file.match(/^(.*node_modules\/(?:@[^/]+\/)?[^/]+)\//)?.[1];
    if (root) roots.add(root);
  }
}

// These package versions declare their license but omit a standalone text.
// Dual-licensed Apache/MIT packages are distributed under Apache 2.0 here.
const fallback=new Map([
  ["sparse-array@1.3.2","ISC"],
  ["truncate-utf8-bytes@1.0.2","WTFPL"]
]);
const readText=async file=>(await readFile(file,"utf8")).replace(/\r\n?/g,"\n").replace(/[ \t]+$/gm,"").trim();
const versions=new Set();
const groups=new Map();
for (const dir of [...roots].sort()) {
  const {name,version,license}=JSON.parse(await readText(path.join(dir,"package.json")));
  const id=name+"@"+version;
  const files=(await readdir(dir)).filter(file=>/^(licen[cs]e|notice|copying)([.-].+)?$/i.test(file)).sort();
  const notices=await Promise.all(files.map(file=>readText(path.join(dir,file))));
  if (license==="Apache-2.0 OR MIT" || license==="Apache-2.0") {
    // Some dual-license files contain only a URL. Include the full license once.
    notices.push(await readText("licenses/Apache-2.0.txt"));
  } else if (license && fallback.get(id)===license) {
    notices.push(await readText("licenses/"+license+".txt"));
  } else if (!license || !files.some(file=>/^(licen[cs]e|copying)/i.test(file))) {
    throw new Error("Missing bundled license for "+id);
  }
  versions.add(id);
  for (const notice of notices) {
    if (!notice) throw new Error("Empty notice for "+id);
    if (!groups.has(notice)) groups.set(notice,new Set());
    groups.get(notice).add(id+"  ["+license+"]");
  }
}

// These MIT attributions occur in vendored sources rather than package licenses.
const sections=[
  "repo.ing browser host · Third-party notices\n"+
  "Bundled for host-session.min.js, direct.min.js, download.min.js and pool-wire.min.js. Identical notices are\n"+
  "printed once for the listed packages. For Apache-2.0 OR MIT dependencies,\n"+
  "this distribution uses the Apache License, Version 2.0.",
  await readText("licenses/vendor-MIT.txt")
];
for (const [notice,packages] of groups) {
  sections.push([...packages].sort().join("\n")+"\n\n"+notice);
}
await writeFile("../docs/host-licenses.txt",sections.join("\n\n"+"=".repeat(72)+"\n\n")+"\n");
console.log("Generated notices for "+versions.size+" bundled package versions.");
