const $=id=>document.getElementById(id);
const form=$("form"),field=k=>form.elements.namedItem(k);
const put=(id,v)=>{$(id).textContent=v};
function warn(id,v=""){put(id,v);$(id).hidden=!v}
const token=location.hash.slice(1);
history.replaceState(null,"","/");
const modes={simulation:"Local simulation",standard:"Standard · unverified",confidential:"Confidential · policy required"};
let busy=false,running=false,scanning=false,editedWorkers=false,engines=[],pending;
async function api(name,body){
 const res=await fetch("/"+name,{method:body?"POST":"GET",credentials:"omit",cache:"no-store",redirect:"error",
  headers:{"Content-Type":"application/json","X-Weightlink-Node":token},
  body:body?JSON.stringify(body):undefined,signal:AbortSignal.timeout(12000)});
 if(!res.ok)throw Error(res.status===403?"Reopen the launch link from the terminal.":(await res.text()).slice(0,240));
 return res.json();
}
const fmt=n=>Number.isSafeInteger(n)?n.toLocaleString():"See ledger";
function render(v){
 running=v.Running;
 $("hero").classList.toggle("running",running);
 put("status",v.Status);
 const sim=v.Mode==="simulation";
 put("title",running?(sim?"Local simulation":"Node session"):v.Mode?"Session ended":"Your node is idle");
 put("description",running?(sim?"One encrypted test call on this device. No model, public traffic or charges.":"Stop this session to change your sharing settings. The provider process runs independently of this tab."):
 "Test the encrypted route on this device, or connect an installed model to a relay.");
 $("start").hidden=running;$("stop").hidden=!running;
 for(const [id,n] of Object.entries({served:v.Served,active:v.Active,errors:v.Errors,tokens:v.PromptTokens+v.CompletionTokens,attempts:v.Attempts,connected:v.Connected,earned:v.Earned,paid:v.Paid,outstanding:v.Outstanding}))put(id,fmt(n));
 put("mode",modes[v.Mode]||"—");put("model",v.Model||"—");
 put("message",v.Message||(running?"Waiting for the session to report activity.":"No compute is being shared."));
 $("keys").hidden=$("copy").hidden=!v.Provider;
 put("provider",v.Provider?v.Provider.slice(0,7)+"…"+v.Provider.slice(-7):"—");
 put("fullKey",v.Provider);put("session",v.Session||"—");
 if(running&&$("setup").open)$("setup").close();
}
function controls(){
 for(const id of ["simulate","configure","stop","next"])$(id).disabled=busy;
 $("refresh").disabled=$("check").disabled=scanning;
}
let serial=0;
async function state(){
 const id=++serial;
 try{const v=await api("state");if(id!==serial)return;render(v);if($("error").dataset.connection){warn("error");delete $("error").dataset.connection}}
 catch{if(id!==serial)return;put("status","Disconnected");$("error").dataset.connection="true";warn("error","Cannot read node status. Reopen the link in the terminal. A session may still be running.")}
}
async function action(name,data){
 if(busy)return;
 busy=true;controls();++serial;
 warn("error");warn("issue");
 try{await api(name,data);$("setup").close();await state()}
 catch(err){warn($("setup").open?"issue":"error",err.message)}
 finally{busy=false;controls()}
}
$("simulate").onclick=()=>action("start",{mode:"simulation"});
$("stop").onclick=()=>action("stop",{});
$("copy").onclick=async()=>{
 try{await navigator.clipboard.writeText($("fullKey").textContent);put("copy","Copied");setTimeout(()=>put("copy","Copy"),1700)}
 catch{$("keys").open=true}
};
function manifestHint(){
 const required=field("mode").value==="confidential";
 const automatic=engines.some(e=>e.url===field("engine").value.trim()&&e.model===field("model").value.trim()&&e.automatic);
 const input=field("manifest");
 input.required=required;
 input.placeholder=required?"/absolute/path/to/manifest.json":"Automatic for installed Ollama models";
 put("manifestNote",required?"Confidential mode requires an explicit manifest file matching your policy.":
  automatic?"Ollama reports a SHA-256 digest for this model. Leave blank to use it, or supply your own manifest file.":
  "Leave blank only if Ollama reports a manifest digest for this exact ID. Otherwise enter an absolute file path.");
}
function tier(){
 const policy=field("mode").value==="confidential";
 $("protected").hidden=!policy;
 field("policy").required=field("socket").required=policy;
 manifestHint();
 put("tier",policy?"Sharing waits for a signed grant from your independent verifier. This console cannot verify hardware. The approved engine sees plaintext.":"The local engine sees plaintext. Identity signatures alone cannot prove which model or hardware ran.");
}
function edit(){
 pending=null;
 $("review").hidden=$("edit").hidden=true;$("fields").hidden=false;
 $("consent").required=$("consent").checked=false;
 warn("issue");put("next","Review settings →");tier();
}
$("configure").onclick=()=>{edit();$("setup").showModal();$("setup").scrollTop=0};
$("cancel").onclick=()=>$("setup").close();
$("edit").onclick=edit;
for(const radio of form.querySelectorAll("[name=mode]"))radio.onchange=tier;
field("workers").oninput=()=>{editedWorkers=true};
$("installed").onchange=()=>{
 const item=engines[$("installed").value];
 if(item){field("engine").value=item.url;field("model").value=item.model}
 manifestHint();
};
for(const k of ["model","engine"])field(k).oninput=()=>{$("installed").value="";manifestHint()};
async function detect(custom){
 if(scanning)return;
 scanning=true;controls();put("detectLabel","Detecting…");put("found","Checking…");
 try{
  const h=await api("detect",custom?{engine:field("engine").value.trim()}:{});
  put("cpu",(h.CPU||h.OS)+" · "+h.Cores+" threads");
  put("ram",h.RAM?(h.RAM/1024).toFixed(1)+" GiB":"Unavailable");
  put("gpu",(h.GPUs||[]).map(g=>[g.Name,g.Memory].filter(Boolean).join(" · ")).join("\n")||"No GPU detected");
  put("suggestion","Start with "+h.Workers+(h.Workers===1?" worker.":" workers.")+" Verify memory use with your model before increasing concurrency.");
  if(!editedWorkers)field("workers").value=h.Workers;
  engines=h.Engines.flatMap(e=>(e.Models||[]).map(model=>({url:e.URL,model,automatic:e.Automatic?.includes(model)})));
  const servers=h.Engines.filter(e=>e.Models?.length).length;
  put("models",engines.length?engines.length+" listed on "+servers+" server"+(servers===1?"":"s"):"None listed on local servers");
  $("installed").replaceChildren(new Option("Enter engine and model manually",""));
  engines.forEach((e,i)=>$("installed").add(new Option(e.model+" · "+new URL(e.url).port+(e.automatic?" · Auto manifest":""),String(i))));
  const match=engines.findIndex(e=>e.url===field("engine").value&&e.model===field("model").value);
  if(match>=0)$("installed").value=String(match);
  else if(!field("model").value&&engines.length&&!custom&&!$("setup").open){$("installed").value="0";$("installed").onchange()}
  const n=engines.filter(e=>e.url===field("engine").value).length;
  put("found",n?n+" model"+(n===1?"":"s")+" listed":"No models listed at this address");
  manifestHint();
 }catch(e){put("found",e.message);put("models","Detection unavailable")}
 finally{scanning=false;controls();put("detectLabel","Detect again")}
}
$("refresh").onclick=()=>detect(false);
$("check").onclick=()=>detect(true);
form.onsubmit=e=>{
 e.preventDefault();
 if(pending){
  if($("consent").checked)action("start",{...pending,consent:true});
  return;
 }
 const c=Object.fromEntries(new FormData(form));
 for(const key of Object.keys(c))c[key]=c[key].trim();
 for(const k of ["workers","context","input_price","output_price","max_attempts"])c[k]=Number(c[k]);
 c.relays=c.relays.split(/[,\n]+/).map(v=>v.trim()).filter(Boolean);
 c.stream=field("stream").checked;
 if(c.mode!=="confidential")c.policy=c.socket="";
 if(c.mode==="confidential"&&(c.input_price||c.output_price||c.credits))return warn("issue","Confidential sessions currently require zero prices and an empty ledger path.");
 if(!c.input_price&&!c.output_price&&c.credits)return warn("issue","Leave the credits path empty for free access.");
 if((c.input_price||c.output_price)&&!c.credits)return warn("issue","Supply a private .db path for credit accounting.");
 warn("issue");
 pending=c;
 put("summary",Object.entries({...c,manifest:c.manifest||"Installed Ollama digest, checked at start"}).filter(([,v])=>v!=="").map(([k,v])=>k.replaceAll("_"," ")+"   "+(Array.isArray(v)?v.join(", "):v)).join("\n"));
 $("fields").hidden=true;$("edit").hidden=$("review").hidden=false;
 $("consent").required=true;$("consent").checked=false;
 put("next","Start sharing");$("setup").scrollTop=0;
};

// Isometric contour drawing. Decorative, independent of session counters.
const canvas=$("chip");
function draw(){
 const w=canvas.clientWidth,h=canvas.clientHeight,d=Math.min(devicePixelRatio||1,2);
 canvas.width=w*d;canvas.height=h*d;
 const c=canvas.getContext("2d"),s=Math.min(w/460,h/287)*d;
 c.translate(w*d*.54,h*d*.5);c.scale(s,s);
 function line(points,color,weight=1,fill=""){
  c.beginPath();for(const [x,y] of points)c.lineTo(x,y);
  if(fill){c.fillStyle=fill;c.fill()}c.lineWidth=weight;c.strokeStyle=color;c.stroke();
 }
 for(let i=-20;i<=20;i++)for(let j=-12;j<=12;j++){
  const a=1-(i/20)**2-(j/12)**2;
  if(a>0){c.fillStyle="rgba(143,103,68,"+a*.36+")";c.fillRect(i*11,j*11,1.6,1.6)}
 }
 const point=(u,v,z=0)=>[(u-v)*78,(u+v)*36+z];
 for(let k=2;k>=0;k--){
  const z=(k-1)*43;
  const face=(u,v)=>point(u,v,z);
  const p=[face(-1,-1),face(1,-1),face(1,1),face(-1,1),face(-1,-1)];
  for(let j=8;j>0;j-=2)line(p.map(([x,y])=>[x,y+j]),"#ed7944",1,"#ffd2b7");
  line(p,"#e95a1c",1.4,"#fff6ec");
  for(let i=-17;i<=17;i++){
   const t=i/18;
   line([face(-.96,t),face(.96,t)],"#ff9d6e",.55);
   line([face(t,-.96),face(t,.96)],"#ff9d6e",.55);
  }
  if(!k){
   const corners=a=>[face(-a,-a),face(a,-a),face(a,a),face(-a,a),face(-a,-a)];
   line(corners(.61),"#f26b24",1.6,"#fff4e5");
   line(corners(.54),"#e54a0e",1.4,"#f35b1b");
   for(let i=0;i<6;i++){
    const x=i*10-25,h=[5,12,19,13,18,7][i];
    line([face((x-h*.25)/78,-h/78),face((x-h*.25)/78,h/78)],"#fff9ec",5);
   }
  }
 }
}
new ResizeObserver(draw).observe(canvas);draw();
if(/^[\w-]{43}$/.test(token)){
 state();detect(false);setInterval(()=>{if(!busy&&!document.hidden)state()},1800);
 document.addEventListener("visibilitychange",()=>{if(!document.hidden)state()});
}else{
 put("status","Locked");put("title","Open your console");
 put("description","Use the complete private link printed by the node process in your terminal.");
 $("refresh").disabled=true;
}
