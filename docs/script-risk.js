// A filename warning is not a content scan. The runtime's custom-code flag
// is a different question from what gets pinned with the entire folder.
export function scriptFile(path) {
  const name=path.trimEnd();
  if (/\.(?:patch|diff)$/i.test(name)) return "code patch";
  if (/\.(?:py[wc]?|ipynb|sh|bash|zsh|fish|ksh|csh|bat|cmd|ps1|psm1|vbs|js|cjs|mjs|jsx|ts|tsx|lua|rb|pl|php|r|jl|tcl|groovy)$/i.test(name))
    return "script";
  return "";
}

function fileFlags(files,flags={folderScripts:false,folderPatches:false}) {
  for (const file of files) {
    const kind=scriptFile(file.path);
    if (kind==="script") flags.folderScripts=true;
    if (kind==="code patch") flags.folderPatches=true;
  }
  return flags;
}

export function flagFolders(entries) {
  const folders=new Map();
  for (const item of entries) {
    // Unreviewed conditional entries have no folder ID yet. Never group
    // all such entries under the same undefined key.
    const key=item.folder || item;
    folders.set(key,fileFlags(item.files,folders.get(key)));
  }
  for (const item of entries) Object.assign(item,folders.get(item.folder || item));
  return entries;
}

export function scriptRisk(item) {
  const flags=item.folderScripts===undefined?fileFlags(item.files || []):item;
  const labels=[];
  if (item.code) labels.push("Requires custom code");
  if (flags.folderScripts) labels.push("Folder contains scripts");
  if (flags.folderPatches) labels.push("Folder contains code patches");
  return labels.join(" · ");
}
