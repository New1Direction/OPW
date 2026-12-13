const $ = id => document.getElementById(id);
const paths = {
  cube: "M12 2l9 5v10l-9 5-9-5V7Zm-9 5 9 5 9-5m-9 5v10",
  search: "M17 17l4 4M19 11a8 8 0 1 1-16 0 8 8 0 0 1 16 0",
  bookmark: "M6 3h12a1 1 0 0 1 1 1v17l-7-4-7 4V4a1 1 0 0 1 1-1Z",
  book: "M12 6C9 4 6 4 2 4v15c4-1 7 0 10 1 3-1 6-2 10-1V4c-4 0-7 0-10 2v14",
  github: "M12 2.5a9.7 9.7 0 0 0-3.1 18.9c.5.1.7-.2.7-.5v-1.8c-2.7.6-3.3-1.1-3.3-1.1-.5-1.1-1.1-1.4-1.1-1.4-.9-.6.1-.6.1-.6 1 0 1.5 1 1.5 1 .9 1.5 2.3 1.1 2.9.9a2 2 0 0 1 .6-1.3c-2.2-.3-4.5-1.1-4.5-4.9 0-1.1.4-2 1-2.7-.1-.2-.4-1.2.1-2.6 0 0 .9-.3 2.8 1A10 10 0 0 1 12 7a10 10 0 0 1 2.5.4c1.9-1.3 2.7-1 2.7-1 .6 1.4.2 2.4.1 2.6.7.7 1.1 1.6 1.1 2.7 0 3.8-2.3 4.6-4.5 4.9.4.3.7.9.7 1.8v2.5c0 .3.2.6.7.5A9.7 9.7 0 0 0 12 2.5Z",
  sun: "M16 12a4 4 0 1 1-8 0 4 4 0 0 1 8 0M12 2v2m0 16v2M2 12h2m16 0h2M5 5l1.4 1.4m11.2 11.2L19 19M5 19l1.4-1.4M17.6 6.4 19 5",
  moon: "M21 13a9 9 0 0 1-10-10 9 9 0 1 0 10 10Z",
  external: "M6 18 18 6M6 6h12v12",
  close: "M6 6l12 12M6 18 18 6",
  chat: "M21 11.5a8.75 8.75 0 0 1-9 8.5c-1.6 0-3-.3-4.2-1L3 20.5l1.4-4.6A8 8 0 0 1 3 11.5a9 8.5 0 1 1 18 0Z",
  brain: "M12 6a3.4 3.4 0 1 0-6.8 0A4 4 0 0 0 3 12a4 4 0 0 0 2.1 6 3.5 3.5 0 0 0 6.9 0V6Zm0 0a3.4 3.4 0 1 1 6.8 0 4 4 0 0 1 2.2 6 4 4 0 0 1-2.1 6 3.5 3.5 0 0 1-6.9 0M8 9c0 2-1 3-3 3m11-3c0 2 1 3 3 3m-7 4-3-2m3 2 3-2",
  code: "m7 6-5 6 5 6m10-12 5 6-5 6M14 3l-4 18",
  layers: "m12 3 10 5-10 5L2 8Zm10 9-10 5-10-5m20 4-10 5-10-5",
  down: "m6 9 6 6 6-6",
  drive: "M5 4h14l3 10H2Zm-3 10v5q0 1 1 1h18q1 0 1-1v-5m-16 3h.1m3.9 0h.1",
  sort: "M7 20V4l-4 4m4-4 4 4m6-4v16l4-4m-4 4-4-4",
  grid: "M3 3h7v7H3Zm11 0h7v7h-7ZM3 14h7v7H3Zm11 0h7v7h-7Z",
  list: "M4 5h1m4 0h11M4 12h1m4 0h11M4 19h1m4 0h11",
  download: "M12 3v12m-5-5 5 5 5-5M3 15v4q0 2 2 2h14q2 0 2-2v-4",
  copy: "M10 8h9q2 0 2 2v9q0 2-2 2h-9q-2 0-2-2v-9q0-2 2-2Zm5-4q0-1-1-1H5q-2 0-2 2v9q0 1 1 1",
  arrow:"M4 12h16M14 6l6 6-6 6",
  check:"m4 12 5 5L20 6"
};

function icon(name) {
  const ns = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(ns,"svg");
  svg.setAttribute("viewBox","0 0 24 24");
  svg.setAttribute("aria-hidden","true");
  const path = document.createElementNS(ns,"path");
  path.setAttribute("d",paths[name]);
  if (name==="github") {
    path.setAttribute("fill","currentColor");
    path.setAttribute("stroke","none");
  }
  svg.append(path);
  return svg;
}
function icons(parent) {
  parent.querySelectorAll("i[data-icon]").forEach(item => item.replaceWith(icon(item.dataset.icon)));
}

function el(tag,cls,...content) {
  const node = document.createElement(tag);
  if (cls) node.className = cls;
  node.append(...content);
  return node;
}
function link(href,label) {
  const a=el("a","",label,icon("external"));
  a.href=href;
  a.target="_blank";
  a.rel="noopener noreferrer";
  return a;
}
function button(label, symbol, fn) {
  const b=el("button","symbol",icon(symbol));
  b.title=label;
  b.setAttribute("aria-label",label);
  b.type="button";
  b.addEventListener("click",fn);
  return b;
}

const logos={"Google":"google","OpenAI":"openai","Qwen":"qwen","Mistral AI":"mistral",
  "NVIDIA":"nvidia","DeepSeek":"deepseek","Hugging Face":"huggingface",
  "IBM":"ibm","Microsoft":"microsoft","Liquid AI":"liquid","AI2":"ai2"};
function logo(model) {
  const img=el("img");
  const code=logos[model.publisher];
  img.src="assets/icons/"+code+".svg";
  img.alt="";
  img.width=32; img.height=32;
  return el("span","logo "+code,img);
}
function fileSize(n) {
  return n<1e9 ? Math.ceil(n/1e6)+" MB" : (n/1e9).toFixed(2).replace(/\.?0+$/,"")+" GB";
}
function fileURL(model,file) {
  return "https://huggingface.co/"+model.repo+"/resolve/"+model.revision+"/"+encodeURIComponent(file.name)+"?download=true";
}
function show(...nodes) {
  $("panelBody").replaceChildren(...nodes);
  if (!$("modal").open) $("modal").showModal();
  $("modal").scrollTop=0;
}
function copyLine(label,text) {
  const field=el("code","",text);
  const copy=button("Copy "+label,"copy",async()=>{
    try {
      await navigator.clipboard.writeText(text);
      const contents=[...copy.childNodes];
      copy.replaceChildren(icon("check"));
      if (contents.length>1) copy.append("Copied");
      copy.setAttribute("aria-label","Copied");
      setTimeout(()=>{copy.replaceChildren(...contents);copy.setAttribute("aria-label","Copy "+label);},1800);
    } catch {
      const range=document.createRange();
      range.selectNodeContents(field);
      window.getSelection().removeAllRanges();
      window.getSelection().addRange(range);
    }
  });
  return el("div","copyLine",field,copy);
}

export { $, icon, icons, el, link, button, logo, fileSize, fileURL, show, copyLine };
