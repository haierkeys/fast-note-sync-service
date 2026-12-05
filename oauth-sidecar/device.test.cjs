'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const http = require('node:http');
const {spawn} = require('node:child_process');
const {once} = require('node:events');

test('device grant binds consent, client and resource and enforces polling and expiry', async t => {
 const dir=fs.mkdtempSync(path.join(os.tmpdir(),'fns-device-'));
 const clock=path.join(dir,'clock'); fs.writeFileSync(clock,'0');
 const preload=path.join(dir,'clock.cjs');
 fs.writeFileSync(preload,`const fs=require('node:fs');const now=Date.now;Date.now=()=>now()+Number(fs.readFileSync(${JSON.stringify(clock)},'utf8'));`);
 const upstream=http.createServer((req,res)=>{res.setHeader('content-type','application/json');if(req.url==='/api/user/login'){let b='';req.on('data',x=>b+=x);req.on('end',()=>{const p=JSON.parse(b);res.end(JSON.stringify(p.password==='correct'?{status:true,data:{uid:7,email:'user@example.com',token:'fixture'}}:{status:false}));});}else res.end('{}');});
 upstream.listen(0,'127.0.0.1');await once(upstream,'listening');
 const reserved=http.createServer();reserved.listen(0,'127.0.0.1');await once(reserved,'listening');const port=reserved.address().port;await new Promise(r=>reserved.close(r));
 const origin=`http://127.0.0.1:${port}`;
 const child=spawn(process.execPath,['--require',preload,path.join(__dirname,'server.js')],{env:{...process.env,LISTEN_PORT:String(port),PUBLIC_ORIGIN:origin,UPSTREAM_HOST:'127.0.0.1',UPSTREAM_PORT:String(upstream.address().port),DATA_DIR:dir},stdio:['ignore','pipe','pipe']});
 t.after(()=>{child.kill();upstream.close();fs.rmSync(dir,{recursive:true,force:true});});
 for(let n=0;n<100;n++){try{if((await fetch(origin+'/.well-known/oauth-authorization-server')).ok)break;}catch{}await new Promise(r=>setTimeout(r,30));}
 const grant='urn:ietf:params:oauth:grant-type:device_code';
 const metadata=await (await fetch(origin+'/.well-known/oauth-authorization-server')).json();assert.equal(metadata.device_authorization_endpoint,origin+'/oauth/device/code');assert(metadata.grant_types_supported.includes(grant));
 async function register(){const r=await fetch(origin+'/oauth/register',{method:'POST',headers:{'content-type':'application/json'},body:JSON.stringify({grant_types:[grant,'refresh_token'],token_endpoint_auth_method:'none',scope:'notes:read'})});assert.equal(r.status,201);return r.json();}
 const client=await register(),other=await register();
 async function post(endpoint,body,headers={}){return fetch(origin+endpoint,{method:'POST',headers:{'content-type':'application/x-www-form-urlencoded',...headers},body:new URLSearchParams(body)});}
 async function device(){const r=await post('/oauth/device/code',{client_id:client.client_id,scope:'notes:read',resource:origin+'/api'});assert.equal(r.status,200);return r.json();}
 async function poll(d,extra={}){return post('/oauth/token',{grant_type:grant,client_id:client.client_id,device_code:d.device_code,...extra});}
 async function consent(d,action,password='correct'){const page=await fetch(d.verification_uri_complete);assert.equal(page.status,200);const html=await page.text();assert(html.includes(d.user_code));assert(html.includes(origin+'/api'));assert(html.includes('notes:read'));const csrf=html.match(/name="csrf" value="([^"]+)"/)[1];const cookie=page.headers.get('set-cookie').split(';')[0];return post('/oauth/device',{csrf,action,credentials:'user',password},{cookie});}
 assert.equal((await post('/oauth/device/code',{client_id:client.client_id,scope:'notes:write',resource:origin+'/api'})).status,400);
 const d=await device();assert(d.device_code.length>=43);assert.equal((await (await poll(d,{client_id:other.client_id})).json()).error,'invalid_grant');assert.equal((await (await poll(d,{resource:origin+'/api/mcp'})).json()).error,'invalid_target');assert.equal((await (await poll(d)).json()).error,'authorization_pending');assert.equal((await (await poll(d)).json()).error,'slow_down');
 assert.equal((await post('/oauth/device',{action:'approve',csrf:'bad',credentials:'user',password:'correct'})).status,400);
 assert.equal((await consent(d,'approve','wrong')).status,401);assert.equal((await consent(d,'approve')).status,200);
 fs.writeFileSync(clock,'11000');const tokenResponse=await poll(d,{resource:origin+'/api'});assert.equal(tokenResponse.status,200);const token=await tokenResponse.json();const claims=JSON.parse(Buffer.from(token.access_token.split('.')[1],'base64url'));assert.equal(claims.aud,origin+'/api');assert.equal(claims.scope,'notes:read');assert.equal(claims.email,'user@example.com');assert(token.refresh_token);assert.equal((await (await poll(d)).json()).error,'invalid_grant');
 const denied=await device();assert.equal((await consent(denied,'deny')).status,200);assert.equal((await (await poll(denied)).json()).error,'access_denied');
 const expired=await device();fs.writeFileSync(clock,'612000');assert.equal((await (await poll(expired)).json()).error,'expired_token');
});
