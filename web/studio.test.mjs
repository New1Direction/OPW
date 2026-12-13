import test from "node:test";
import assert from "node:assert/strict";
import {freshChat, transcriptStatus, restoredChat, chatSnapshot, encryptedMessages, isCustom, routeLabel, auditLine, validConfig, validDestination} from "./studio.js";

const alice={id:"alice",encryption_key:"old",model:"model",name:"A"};
const rotated={...alice,encryption_key:"new"};
const bob={...alice,id:"bob"};

test("a tab cannot inherit consent after local client changes",()=>{
  const c={version:2,instance:Buffer.alloc(16,7).toString("base64url"),mode:"client",lab:false,pin:""};
  const id=Buffer.alloc(32,5).toString("base64url");
  const policy={authority:id,weights_sha256:id,image_sha256:id};
  assert.ok(validConfig(c));
  assert.ok(validConfig({...c},c));
  for(const patch of [{instance:""},{instance:undefined},{instance:c.instance.slice(0,-1)+"B"},{mode:"relay"},{lab:true},{lab:undefined},{mode:"local"},{policy:{}}]){
    assert.equal(validConfig({...c,...patch}),false);
  }
  for(const patch of [{instance:Buffer.alloc(16,8).toString("base64url")},{mode:"local",lab:true},{pin:id},{policy}]){
    assert.equal(validConfig({...c,...patch}),true);
    assert.equal(validConfig({...c,...patch},c),false);
    assert.equal(validConfig(c,{...c,...patch}),false);
  }
  const local={...c,mode:"local",lab:true};
  const sim={id,registration:{simulation:true}},real={id,registration:{simulation:false}};
  assert.ok(validDestination(local,sim));
  assert.ok(!validDestination(local,real));
  assert.ok(!validDestination(local,{id,registration:{}}));
  assert.ok(!validDestination({...local,policy},sim));
  assert.ok(!validDestination({...c,policy},sim));
  assert.ok(validDestination({...c,policy},real));
  assert.ok(!validDestination({...c,pin:id},{...real,id:"changed"}));
});

function session(){
  const c=freshChat();
  c.provider=alice;
  c.messages=[{role:"user",content:"A question"},{role:"assistant",content:"An answer",receipt:{id:"r"},usage:{prompt_tokens:3},approval:{signature:"sample"}}];
  return c;
}
test("no network selection or session trust from restored data",()=>{
  const old=session();
  assert.equal(transcriptStatus(old,alice,false),"ready");
  assert.equal(transcriptStatus(old,rotated,false),"confirm");
  assert.equal(transcriptStatus(old,bob,false),"mismatch");
  assert.equal(transcriptStatus(old,null,true),"offline");
  assert.equal(transcriptStatus(freshChat(),alice,false),"confirm");
  const restored=restoredChat(old);
  assert.equal(restored.messages[1].restored,true);
  assert.equal(restored.messages[1].receipt,undefined);
  for(const provider of [alice,rotated,bob]){
    for(const local of [false,true])assert.equal(transcriptStatus(restored,provider,local),"restore");
  }
});
test("history omits temporary chats, incomplete turns, receipts and approval state",()=>{
  const c=session(),temp=session(),pending=session();
  temp.temporary=true;
  pending.messages.pop();
  const snapshot=chatSnapshot([temp,pending,c]);
  assert.equal(snapshot.length,1);
  const stored=snapshot[0];
  assert.deepEqual(stored.provider,{id:"alice",name:"A",model:"model"});
  assert.deepEqual(stored.messages,[{role:"user",content:"A question"},{role:"assistant",content:"An answer"}]);
  assert.deepEqual(chatSnapshot([restoredChat(stored)]),snapshot);
  assert.deepEqual(encryptedMessages(c),stored.messages);
  assert.deepEqual(auditLine(c.messages[1]),'{"receipt":{"id":"r"},"endorsement":{"signature":"sample"}}\n');
  assert.throws(()=>auditLine(stored.messages[1]));
});
test("custom settings do not carry into the next conversation",()=>{
  const c=session();
  c.settings.temperature=0;
  assert.ok(isCustom(c.settings));
  c.settings.system="Use plain text.";
  assert.deepEqual(encryptedMessages(c)[0],{role:"system",content:"Use plain text."});
  assert.equal(c.messages.length,2);
  const next=freshChat();
  assert.ok(!isCustom(next.settings));
  assert.deepEqual(encryptedMessages(next),[]);
});
test("relay cannot advertise verifier approval from a provider label",()=>{
  const forged={name:"GPU verified",policy:{},mode:"local"};
  assert.equal(routeLabel({mode:"relay",policy:{}},forged),"Encrypted relay");
  assert.equal(routeLabel({mode:"client"},forged),"Encrypted relay");
  assert.equal(routeLabel({mode:"client",policy:{}},forged),"Approval required");
  assert.equal(routeLabel({mode:"local"},forged),"On this device");
});
