// Dependency-free interaction tests for the production module. A small DOM
// stand-in checks response ordering; assembled-panel browser QA checks layout.
const {test}=require('node:test');
const assert=require('node:assert/strict');
const fs=require('node:fs');
const path=require('node:path');
const vm=require('node:vm');
const source=fs.readFileSync(path.join(__dirname,'../cmd/codex-carpool/web/request-analysis.js'),'utf8');
const tick=()=>new Promise(resolve=>setImmediate(resolve));
function deferred(){let resolve,reject;const promise=new Promise((yes,no)=>{resolve=yes;reject=no;});return {promise,resolve,reject};}

function setup(){
  const nodes=new Map(),error={hidden:true,textContent:''};
  function node(id){
    if(!nodes.has(id))nodes.set(id,{
      value:'',textContent:'',innerHTML:'',hidden:false,disabled:false,checked:false,open:false,options:[],
      querySelector:selector=>selector==='.dialog-message'?error:{textContent:''},querySelectorAll:()=>[],
      setAttribute(){},append(){},addEventListener(){},replaceChildren(){this.textContent='';this.innerHTML='';},
      showModal(){this.open=true;},close(){this.open=false;}
    });
    return nodes.get(id);
  }
  node('request-analysis-period').options=Array.from({length:4},()=>({}));
  node('request-analysis-source').options=Array.from({length:3},()=>({}));
  const document={getElementById:node,querySelectorAll:()=>[],createElement:()=>node('created'),documentElement:{}};
  const window={parent:{document}};
  vm.runInNewContext(source,{document,window,URLSearchParams});
  const h={node,error,enabled:true,analysisReply:null,getReply:null,putReply:null,calls:[]};
  h.status=()=>({enabled:h.enabled,last_checked:new Date().toISOString(),alert_count:2});
  h.snapshot=()=>({from:new Date(Date.now()-3600000).toISOString(),to:new Date().toISOString(),
    overview:{requests:10,success:10,failed:0,blocked:0,tokens:123,cost_micros:456,distinct_ips:0,new_ips:0,missing_ip_requests:10,located_requests:0,unpriced_requests:0},
    points:[],ips:[],countries:[],isps:[],baselines:[],alerts:[],alert_total:0,ip_total:0,page:1,total_pages:0,monitor:h.status()});
  const api=async (url,options={})=>{
    h.calls.push({url,method:options.method||'GET'});
    if(url==='/request-monitor'){
      if(options.method==='PUT'){
        if(h.putReply)return h.putReply(options);
        h.enabled=JSON.parse(options.body).enabled;return h.status();
      }
      return h.getReply?h.getReply():h.status();
    }
    if(url.startsWith('/request-analysis?'))return h.analysisReply?h.analysisReply():h.snapshot();
    throw new Error('Unexpected API: '+url);
  };
  h.client=window.__ccCreateRequestAnalysis({api,state:{summary:{keys:[{id:'key',name:'Key'}]},selected:'key'},
    text:zh=>zh,escapeHTML:String,tokens:String,openLogs(){},say(message){error.hidden=false;error.textContent=message;}});
  h.open=async()=>{node('request-analysis-open').onclick();await tick();};
  h.query=()=>node('request-analysis-query').onclick();
  h.toggle=enabled=>{const input=node('request-analysis-monitor-enabled');input.checked=enabled;return input.onchange({target:input});};
  return h;
}

test('a pre-save analysis response cannot reverse the saved monitor switch or badge',async()=>{
  const h=setup();await h.open();
  const read=deferred(),old=h.snapshot();h.analysisReply=()=>read.promise;
  const query=h.query();await h.toggle(false);
  read.resolve(old);await query;
  assert.equal(h.enabled,false);
  assert.equal(h.node('request-analysis-monitor-enabled').checked,false);
  assert.equal(h.node('request-analysis-badge').hidden,true);
  assert.match(h.node('request-analysis-monitor-status').textContent,/监测已关闭/);
});

test('a pre-save status response cannot overwrite a successful save',async()=>{
  const h=setup();await h.open();
  const read=deferred(),old=h.status();h.getReply=()=>read.promise;
  const refresh=h.client.refreshStatus();await h.toggle(false);read.resolve(old);await refresh;
  assert.equal(h.node('request-analysis-monitor-enabled').checked,false);
  assert.equal(h.node('request-analysis-badge').hidden,true);
});

test('analysis rendering during a pending save preserves the chosen switch value',async()=>{
  const h=setup();await h.open();
  const write=deferred();h.putReply=()=>write.promise;
  const save=h.toggle(false);
  await h.query();
  assert.equal(h.node('request-analysis-monitor-enabled').disabled,true);
  assert.equal(h.node('request-analysis-monitor-enabled').checked,false);
  const reads=h.calls.length;await h.client.refreshStatus();assert.equal(h.calls.length,reads);
  const read=deferred(),old=h.snapshot();h.analysisReply=()=>read.promise;
  const query=h.query();h.enabled=false;write.resolve(h.status());await save;
  read.resolve(old);await query;
  assert.equal(h.node('request-analysis-monitor-enabled').disabled,false);
  assert.equal(h.node('request-analysis-monitor-enabled').checked,false);
});

test('a failed monitor save restores the last accepted state and leaves a visible error',async()=>{
  const h=setup();await h.open();h.putReply=()=>Promise.reject(new Error('save failed'));
  await h.toggle(false);
  assert.equal(h.enabled,true);
  assert.equal(h.node('request-analysis-monitor-enabled').checked,true);
  assert.equal(h.node('request-analysis-monitor-enabled').disabled,false);
  assert.equal(h.error.hidden,false);assert.equal(h.error.textContent,'save failed');
});

test('the latest status read wins when older reads finish later',async()=>{
  const h=setup();await h.open();
  const read=deferred(),old=h.status();h.getReply=()=>read.promise;
  const first=h.client.refreshStatus();h.enabled=false;h.getReply=null;
  await h.client.refreshStatus();read.resolve(old);await first;
  assert.equal(h.node('request-analysis-monitor-enabled').checked,false);
});

test('a pending analysis response does not clear a newer settings failure',async()=>{
  const h=setup();await h.open();
  const read=deferred();h.analysisReply=()=>read.promise;
  const query=h.query();h.putReply=()=>Promise.reject(new Error('save failed'));
  await h.toggle(false);read.resolve(h.snapshot());await query;
  assert.equal(h.error.hidden,false);assert.equal(h.error.textContent,'save failed');
});

test('successful retry and reopening clear the previous query error',async()=>{
  const h=setup();await h.open();h.analysisReply=()=>Promise.reject(new Error('query failed'));
  await h.query();assert.equal(h.error.hidden,false);assert.equal(h.error.textContent,'query failed');
  h.analysisReply=null;await h.query();assert.equal(h.error.hidden,true);assert.equal(h.error.textContent,'');
  h.analysisReply=()=>Promise.reject(new Error('second failure'));await h.query();
  h.node('request-analysis-close').onclick();
  const read=deferred();h.analysisReply=()=>read.promise;
  h.node('request-analysis-open').onclick();assert.equal(h.error.hidden,true);assert.equal(h.error.textContent,'');
  read.resolve(h.snapshot());await tick();assert.equal(h.error.hidden,true);
});
