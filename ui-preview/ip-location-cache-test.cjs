// Exercise the production cache block without a duplicate implementation or
// a native CPA server. Browser integration is verified separately.
const {test}=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs'),vm=require('node:vm');
const source=fs.readFileSync(require('node:path').join(__dirname,'../cmd/codex-carpool/web/app.js'),'utf8');
const start=source.indexOf('  const logIPLocations='),end=source.indexOf('  function renderLogs(){',start);
assert.ok(start>=0&&end>start);
const tick=()=>new Promise(resolve=>setImmediate(resolve));
const deferred=()=>{let resolve;const promise=new Promise(done=>{resolve=done});return {promise,resolve};};
function setup(){
  const h={revision:'old',country:'Old country',language:'en',calls:[],analysisRefreshes:0};
  // The same IP is visible in global logs, Key logs and an open detail.
  h.nodes=Array.from({length:3},()=>({dataset:{logIp:'8.8.8.8'},textContent:'',title:''}));
  const api=async path=>{
    h.calls.push(path);
    if(path==='/ip-database')return h.statusResponse?h.statusResponse():{revision:h.revision};
    if(path.startsWith('/ip-locations?')){
      if(h.locationResponse)return h.locationResponse(path);
      const locations={};for(const ip of new URLSearchParams(path.split('?')[1]).getAll('ip'))locations[ip]={status:'resolved',country:h.country,expires_at:new Date(Date.now()+7*86400000).toISOString()};
      return {locations};
    }
    throw Error('Unexpected API: '+path);
  };
  const context={api,URLSearchParams,document:{querySelectorAll:()=>h.nodes},value:v=>String(v??'').trim(),locale:()=>h.language,uiText:(zh,en)=>h.language==='zh'?zh:en,requestAnalysisUI:{refreshLocations:()=>h.analysisRefreshes++}};
  vm.runInNewContext(source.slice(start,end)+`;globalThis.cache={hydrate:hydrateLogIPLocations,read:readLogIPDatabaseStatus,locations:logIPLocations,pending:pendingLogIPs,revision:()=>logIPRevision};`,context);
  h.cache=context.cache;h.logs=[{client_ip:'8.8.8.8'}];h.geoCalls=()=>h.calls.filter(path=>path.startsWith('/ip-locations?')).length;
  return h;
}

test('cached log IPs detect a database update from another browser and repaint every visible view',async()=>{
  const h=setup();await h.cache.hydrate(h.logs);assert.equal(h.geoCalls(),1);
  h.revision='new';h.country='New country';await h.cache.hydrate(h.logs);await tick();
  assert.equal(h.geoCalls(),2);assert.equal(h.cache.revision(),'new');assert.equal(h.analysisRefreshes,1);
  for(const node of h.nodes){assert.equal(node.textContent,'New country');assert.equal(node.title,'New country');}
  assert.ok(h.calls.every(path=>path.startsWith('/ip-')));
});

test('the first database-dialog status read also invalidates previously populated log caches',async()=>{
  const h=setup();await h.cache.hydrate(h.logs);
  h.revision='new';h.country='New country';await h.cache.read(true);await tick();
  assert.equal(h.geoCalls(),2);assert.equal(h.cache.locations.get('8.8.8.8').country,'New country');
  assert.equal(h.analysisRefreshes,1);
  assert.match(source,/path==='\/ip-database'\?readLogIPDatabaseStatus\(true\):api\(path,opt\)/);
});

test('unchanged revisions, locale changes and concurrent views retain the shared IP cache',async()=>{
  const h=setup();await Promise.all([h.cache.hydrate(h.logs),h.cache.hydrate(h.logs)]);
  assert.equal(h.calls.filter(path=>path==='/ip-database').length,1);assert.equal(h.geoCalls(),1);
  h.language='zh';await h.cache.hydrate(h.logs);await h.cache.read(true);await tick();
  assert.equal(h.geoCalls(),1);assert.equal(h.analysisRefreshes,0);
});

test('a delayed old location reply cannot overwrite the updated database cache',async()=>{
  const h=setup(),old=deferred();let queries=0;
  h.locationResponse=()=>++queries===1?old.promise:{locations:{'8.8.8.8':{status:'resolved',country:'New country',expires_at:new Date(Date.now()+86400000).toISOString()}}};
  const first=h.cache.hydrate(h.logs);await tick();assert.equal(queries,1);
  h.revision='new';await h.cache.read(true);await tick();assert.equal(queries,2);
  old.resolve({locations:{'8.8.8.8':{status:'resolved',country:'Old country',expires_at:new Date(Date.now()+86400000).toISOString()}}});await first;await tick();
  assert.equal(h.cache.locations.get('8.8.8.8').country,'New country');assert.equal(h.cache.pending.size,0);
});

test('a delayed old status cannot roll back the revision accepted by a fresh dialog read',async()=>{
  const h=setup();await h.cache.hydrate(h.logs);
  const old=deferred();let reads=0;h.statusResponse=()=>++reads===1?old.promise:{revision:'new'};h.country='New country';
  const refresh=h.cache.hydrate(h.logs);await tick();await h.cache.read(true);
  assert.equal(h.cache.revision(),'new');old.resolve({revision:'old'});await refresh;await tick();
  assert.equal(h.cache.revision(),'new');assert.equal(h.cache.locations.get('8.8.8.8').country,'New country');
});

test('dialog polling does not reuse a pre-update log status request',async()=>{
  const h=setup();await h.cache.hydrate(h.logs);
  const old=deferred();let reads=0;h.statusResponse=()=>++reads===1?old.promise:{revision:'old',updating:true};
  const logRead=h.cache.read();const poll=await h.cache.read(true);
  assert.equal(poll.updating,true);assert.equal(reads,2);old.resolve({revision:'old',updating:false});await logRead;
});

test('a failed local status read keeps cached lookups usable and a later successful read refreshes them',async()=>{
  const h=setup();h.statusResponse=()=>Promise.reject(Error('status unavailable'));
  await h.cache.hydrate(h.logs);assert.equal(h.cache.locations.get('8.8.8.8').country,'Old country');
  h.statusResponse=null;h.revision='new';h.country='New country';await h.cache.hydrate(h.logs);await tick();
  assert.equal(h.cache.locations.get('8.8.8.8').country,'New country');assert.equal(h.geoCalls(),2);
});

test('empty IP views do not read database status or request locations',async()=>{
  const h=setup();await h.cache.hydrate([]);await h.cache.hydrate([{client_ip:''}]);assert.equal(h.calls.length,0);
});
