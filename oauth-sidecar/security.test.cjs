'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const crypto = require('node:crypto');
const http = require('node:http');
const {spawn} = require('node:child_process');
const {once} = require('node:events');

test('real sidecar rejects malformed grants and isolates REST/MCP audiences', async t => {
 const dir = fs.mkdtempSync(path.join(os.tmpdir(),'fns-sidecar-ci-'));
 const upstream=http.createServer((req,res)=>{
  res.setHeader('Content-Type','application/json');
  if(req.url==='/api/user/login')res.end(JSON.stringify({code:1,status:true,data:{uid:7,email:'ci@example.com',username:'ci-user',token:'fixture-only'}}));
  else res.end(JSON.stringify({code:1,status:true,data:{}}));
 });
 upstream.listen(0,'127.0.0.1');await once(upstream,'listening');
 const reserved=http.createServer();reserved.listen(0,'127.0.0.1');await once(reserved,'listening');
 const port=reserved.address().port;await new Promise(r=>reserved.close(r));
 const origin=`http://127.0.0.1:${port}`;
 const child=spawn(process.execPath,[path.join(__dirname,'server.js')],{env:{...process.env,LISTEN_PORT:String(port),PUBLIC_ORIGIN:origin,UPSTREAM_HOST:'127.0.0.1',UPSTREAM_PORT:String(upstream.address().port),DATA_DIR:dir},stdio:['ignore','pipe','pipe']});
 t.after(async()=>{child.kill();upstream.close();fs.rmSync(dir,{recursive:true,force:true});});
 for(let n=0;n<100;n++){try{const r=await fetch(origin+'/.well-known/oauth-authorization-server');if(r.ok)break;}catch{} await new Promise(r=>setTimeout(r,30));}
 const metadata=await (await fetch(origin+'/.well-known/oauth-authorization-server')).json();
 assert.deepEqual(metadata.code_challenge_methods_supported,['S256']);
 async function post(endpoint,data){return fetch(origin+endpoint,{method:'POST',headers:{'Content-Type':'application/x-www-form-urlencoded'},body:new URLSearchParams(data),redirect:'manual'});}
 const register=await fetch(origin+'/oauth/register',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({redirect_uris:['http://127.0.0.1:8765/callback?bound=1'],token_endpoint_auth_method:'none',scope:'notes:read vaults:read'})});
 assert.equal(register.status,201);const client=await register.json();
 const initial=fs.readFileSync(path.join(dir,'state.json'),'utf8');
 for(const id of ['constructor','toString','__proto__','missing']){
  for(const refresh of ['constructor','toString','__proto__','missing']){
   const response=await post('/oauth/token',{grant_type:'refresh_token',client_id:id,refresh_token:refresh});
   assert.equal(response.status,401);assert.equal((await response.json()).access_token,undefined);
  }
 }
 for(const refresh of ['constructor','toString','__proto__','missing']){
  const response=await post('/oauth/token',{grant_type:'refresh_token',client_id:client.client_id,refresh_token:refresh});
  assert.equal(response.status,400);assert.equal((await response.json()).access_token,undefined);
 }
 assert.equal(fs.readFileSync(path.join(dir,'state.json'),'utf8'),initial);
 const verifier=crypto.randomBytes(32).toString('base64url');
 const params={client_id:client.client_id,redirect_uri:'http://127.0.0.1:8765/callback?bound=1',response_type:'code',scope:'notes:read vaults:read',state:'fixture-state',code_challenge:crypto.createHash('sha256').update(verifier).digest('base64url'),code_challenge_method:'S256',resource:origin+'/api'};
 for(const bad of [{scope:'typo:read'},{scope:'notes:write'},{resource:'https://other.example/api'},{code_challenge:''},{code_challenge_method:'plain'},{code_challenge_method:' S256'},{code_challenge_method:'S256 '},{redirect_uri:'http://127.0.0.1:8765/callback?bound=2'}]){
  const response=await post('/oauth/authorize',{...params,...bad,credentials:'fixture',password:'fixture'});assert.equal(response.status,400);
 }
 const auth=await post('/oauth/authorize',{...params,credentials:'fixture',password:'fixture'});assert.equal(auth.status,302);
 const target=new URL(auth.headers.get('location'));assert.equal(target.searchParams.get('iss'),origin);
 const tokenResp=await post('/oauth/token',{grant_type:'authorization_code',client_id:client.client_id,code:target.searchParams.get('code'),redirect_uri:params.redirect_uri,code_verifier:verifier,resource:params.resource});assert.equal(tokenResp.status,200);
 const token=await tokenResp.json();const claims=JSON.parse(Buffer.from(token.access_token.split('.')[1],'base64url'));
 assert.equal(claims.aud,origin+'/api');assert.equal(claims.sub,'7');assert.equal(claims.scope,'notes:read vaults:read');
 const wrong=await post('/oauth/token',{grant_type:'refresh_token',client_id:client.client_id,refresh_token:token.refresh_token,resource:origin+'/api/mcp'});assert.equal(wrong.status,400);
 const reduced=await post('/oauth/token',{grant_type:'refresh_token',client_id:client.client_id,refresh_token:token.refresh_token,scope:'notes:read',resource:params.resource});assert.equal(reduced.status,400);
 const refreshed=await post('/oauth/token',{grant_type:'refresh_token',client_id:client.client_id,refresh_token:token.refresh_token,resource:params.resource});assert.equal(refreshed.status,200);
 const rotated=await refreshed.json();assert.notEqual(rotated.refresh_token,token.refresh_token);assert.equal(JSON.parse(Buffer.from(rotated.access_token.split('.')[1],'base64url')).aud,params.resource);
 assert.equal((await post('/oauth/token',{grant_type:'refresh_token',client_id:client.client_id,refresh_token:token.refresh_token})).status,400);
 const codeOnlyResp=await fetch(origin+'/oauth/register',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({redirect_uris:[params.redirect_uri],token_endpoint_auth_method:'none',scope:params.scope,grant_types:['authorization_code']})});
 const codeOnly=await codeOnlyResp.json();assert.equal(codeOnlyResp.status,201);
 const codeOnlyAuth=await post('/oauth/authorize',{...params,client_id:codeOnly.client_id,credentials:'fixture',password:'fixture'});assert.equal(codeOnlyAuth.status,302);
 const onlyTarget=new URL(codeOnlyAuth.headers.get('location'));
 const onlyResponse=await post('/oauth/token',{grant_type:'authorization_code',client_id:codeOnly.client_id,code:onlyTarget.searchParams.get('code'),redirect_uri:params.redirect_uri,code_verifier:verifier,resource:params.resource});assert.equal(onlyResponse.status,200);assert.equal((await onlyResponse.json()).refresh_token,undefined);
 assert.equal((await post('/oauth/token',{grant_type:'refresh_token',client_id:codeOnly.client_id,refresh_token:'not-granted'})).status,400);
 const denied=await post('/oauth/authorize',{...params,action:'deny'});assert.equal(new URL(denied.headers.get('location')).searchParams.get('iss'),origin);
 const noScope=await fetch(origin+'/oauth/register',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({redirect_uris:['http://127.0.0.1:8765/callback'],token_endpoint_auth_method:'none',scope:'typo:read'})});assert.equal(noScope.status,400);
});
