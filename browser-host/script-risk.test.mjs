import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { flagFolders, scriptFile, scriptRisk } from "../docs/script-risk.js";

const entry=(folder,...paths)=>({folder,code:false,files:paths.map(path=>({path,role:"extra"}))});

test("warn about scripts and patches by filename even if the runtime needs no custom code",()=>{
  for (const path of ["encode.py","RUN.SH","build.Bash","install.ps1","tool.bat","helper.JS","check.cmd ","demo.ipynb"])
    assert.equal(scriptFile(path),"script");
  for (const path of ["llama.cpp.patch","update.DIFF"]) assert.equal(scriptFile(path),"code patch");
  for (const path of ["script.py.md","data.safetensors","README.txt","patch.json","model.gguf"])
    assert.equal(scriptFile(path),"");
  assert.equal(scriptRisk(entry("f","a.py")),"Folder contains scripts");
  assert.equal(scriptRisk(entry("f","a.diff")),"Folder contains code patches");
});

test("pinning any sibling includes script and patch extras, runtime code requirements stay build-specific",()=>{
  const first=entry("shared","small.gguf");
  const second={...entry("shared","tool.py"),code:true};
  const third=entry("shared","update.patch");
  const other=entry("other","large.gguf");
  flagFolders([first,second,third,other]);
  for (const item of [first,second,third]) {
    assert.ok(item.folderScripts && item.folderPatches);
    assert.match(scriptRisk(item),/scripts.*patches/);
  }
  assert.match(scriptRisk(second),/Requires custom code/);
  assert.doesNotMatch(scriptRisk(first),/Requires custom code/);
  assert.equal(scriptRisk(other),"");
});

test("unreviewed builds do not share a group until the folder IDs are known",()=>{
  const a=entry(undefined,"install.sh"),b=entry(undefined,"model.gguf");
  flagFolders([a,b]);
  assert.equal(scriptRisk(b),"");
  a.folder=b.folder="shared";
  flagFolders([a,b]);
  assert.equal(scriptRisk(b),"Folder contains scripts");
  b.folder="different";
  flagFolders([a,b]);
  assert.equal(scriptRisk(b),"");
});

test("the published registry flags code, Python and shell extras, and both Qwen patch entries",()=>{
  const entries=flagFolders(JSON.parse(readFileSync(new URL("../docs/ipfs.json",import.meta.url))));
  const deepseek=entries.find(item=>item.name==="deepseek-v4.1-flash-uncensored");
  assert.equal(deepseek.code,false);
  assert.equal(scriptRisk(deepseek),"Folder contains scripts");
  for (const quant of ["q4_k_p","q8_k_p"]) {
    const qwen=entries.find(item=>item.name==="qwen3.8-27b-uncensored-aggressive-"+quant);
    assert.equal(scriptRisk(qwen),"Folder contains code patches");
  }
  assert.equal(scriptRisk(entries.find(item=>item.name==="yolos-tiny")),"");
  assert.equal(entries.filter(item=>scriptRisk(item)).length,25);
});
