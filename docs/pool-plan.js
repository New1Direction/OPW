// Relay input can select only a public name. Files, IDs and sizes come
// exclusively from the site's integrity-checked catalog, including siblings.
export const budgets=[100e6,1e9,10e9,100e9,500e9,1e12];
export const sizeOf=item=>item.folderBytes+item.manifestBytes;

export function eligible(entries) {
  return entries.filter(item=>item.conditional===false && item.folder && item.manifest &&
    Number.isSafeInteger(sizeOf(item)) && sizeOf(item)>0);
}

export function assignment(entries,budget,requests,reports,now=Date.now()/1000) {
  if (!budgets.includes(budget)) return null;
  const byName=new Map(eligible(entries).map(e=>[e.name,e]));
  const active=new Set(reports.filter(r=>r.name && r.created+300>now).map(r=>r.name));
  // Reports are untrusted hints. Prefer uncovered builds, without letting a
  // forged claim prevent others from making another copy of the same model.
  const choices=requests.filter(r=>byName.has(r.name) && r.created+86400>now &&
    r.created<=now+30 && sizeOf(byName.get(r.name))<=budget);
  choices.sort((a,b)=>Number(active.has(a.name))-Number(active.has(b.name)) ||
    a.created-b.created || a.name.localeCompare(b.name));
  if (!choices.length) return null;
  const chosen=byName.get(choices[0].name);
  const items=[...byName.values()].filter(e=>e.folder===chosen.folder)
    .map(e=>({...e,selected:e===chosen}));
  const paths=new Map(items.flatMap(e=>e.files.map(f=>[f.path,f.bytes])));
  if ([...paths.values()].reduce((n,b)=>n+b,0)!==chosen.folderBytes)
    throw new Error("Incomplete public folder. Refresh the catalog before volunteering.");
  return {items,bytes:sizeOf(chosen),label:chosen.title,name:chosen.name};
}
