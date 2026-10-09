// Dependency-free tests for manual database management, not real CPA layout.
const {test}=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs'),vm=require('node:vm');
const source=fs.readFileSync(require('node:path').join(__dirname,'../cmd/codex-carpool/web/ip-database.js'),'utf8');
const tick=()=>new Promise(resolve=>setImmediate(resolve));
function setup(){
  const nodes=new Map(),timers=new Map();let nextTimer=0;
  const node=id=>{if(!nodes.has(id))nodes.set(id,{textContent:'',disabled:false,open:false,dataset:{},showModal(){this.open=true},close(){this.open=false}});return nodes.get(id)};
  const document={getElementById:node,documentElement:{}},window={parent:{document}};
  vm.runInNewContext(source,{window,document,setTimeout:fn=>{const id=++nextTimer;timers.set(id,fn);return id},clearTimeout:id=>timers.delete(id)});
  const h={node,timers,calls:[],fail:false,status:{source:'embedded',revision:'old',bytes:1234,database_date:'2026-10-08T00:00:00Z',updating:false,update_available:false}};
  const api=async(path,options={})=>{
    h.calls.push([path,options.method||'GET']);if(h.fail)throw Error('service unavailable');
    if(options.method==='POST')h.status={...h.status,updating:true};
    return {...h.status};
  };
  h.ui=window.__ccCreateIPDatabase({api,text:zh=>zh});
  h.open=async()=>{node('ip-database-open').onclick();await tick()};
  h.poll=async()=>{const [id,fn]=timers.entries().next().value||[];if(fn){timers.delete(id);await fn();await tick()}};
  return h;
}
test('opening is read-only; check reports availability without starting a download',async()=>{
  const h=setup();assert.equal(h.calls.length,0);await h.open();
  assert.deepEqual(h.calls,[['/ip-database','GET']]);assert.equal(h.node('ip-database-update').disabled,true);
  await h.node('ip-database-check').onclick();assert.equal(h.node('ip-database-check').disabled,true);
  h.status={...h.status,updating:false,update_available:true,last_checked:'2026-10-09T00:00:00Z'};await h.poll();
  assert.equal(h.node('ip-database-update').disabled,false);assert.match(h.node('ip-database-notice').textContent,/发现新版/);
  assert.equal(h.calls.filter(([p])=>p.endsWith('/update')).length,0);
});
test('a requested update keeps reading status while closed and shows the new revision',async()=>{
  const h=setup();h.status.update_available=true;await h.open();await h.node('ip-database-update').onclick();
  assert.equal(h.node('ip-database-update').disabled,true);h.node('ip-database-close').onclick();
  h.status={...h.status,updating:false,update_available:false,source:'downloaded',revision:'new',last_checked:'2026-10-09T00:00:00Z'};await h.poll();
  assert.equal(h.node('ip-database-version').textContent,'new');assert.equal(h.timers.size,0);
  await h.open();assert.equal(h.node('ip-database-update').disabled,true);
});
test('a failed database check retains the current revision and displays an error',async()=>{
  const h=setup();await h.open();await h.node('ip-database-check').onclick();
  h.status={...h.status,updating:false,last_error:'HTTP 403'};await h.poll();
  assert.equal(h.node('ip-database-version').textContent,'old');assert.match(h.node('ip-database-notice').textContent,/HTTP 403/);
  h.fail=true;await h.ui.read();assert.match(h.node('ip-database-notice').textContent,/service unavailable/);assert.equal(h.timers.size,0);
});
