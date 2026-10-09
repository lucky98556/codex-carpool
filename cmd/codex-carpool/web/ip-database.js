/* Only manual actions contact the ip2region project; normal IP lookups are
 * offline. Keep polling a requested update even if its dialog is closed. */
window.__ccCreateIPDatabase=({api,text})=>{
  const $=id=>document.getElementById('ip-database-'+id),dialog=$('dialog');
  let status=null,generation=0,fetching=false,timer=null;
  const labels={title:['IP 归属数据库','IP location database'],description:['使用本地 ip2region IPv4 / IPv6 数据库。仅手动检查或更新时访问项目仓库，不发送用户请求 IP。','Uses local ip2region IPv4 / IPv6 databases. Only manual checks or updates contact the project repository; user IPs are never sent.'],version:['当前版本','Current revision'],date:['数据库日期','Database date'],size:['数据库大小','Database size'],source:['数据来源','Data source'],hint:['免费数据不定期更新，归属仅供参考。国家名称按面板语言显示；省市和运营商保留数据库原文。更新失败保留原库。','Free data is updated irregularly and locations are approximate. Country names follow the panel language; regions, cities and ISPs retain database names. Failed updates retain the existing database.']};
  function localize(){
    for(const [key,pair] of Object.entries(labels))$('label-'+key).textContent=text(...pair);
    $('open-label').textContent=text('IP 归属库','IP database');
    for(const [id,zh,en] of [['close','关闭','Close'],['done','完成','Done'],['check','检查更新','Check updates'],['update','更新数据库','Update database']])$(id).textContent=text(zh,en);
    render();
  }
  function render(){
    const s=status||{};
    $('version').textContent=s.revision?s.revision.slice(0,12):'—';$('version').title=s.revision||'';
    $('date').textContent=s.database_date?new Date(s.database_date).toLocaleString(text('zh-CN','en-US')):'—';
    $('size').textContent=s.bytes?(Number(s.bytes)/1048576).toFixed(1)+' MiB':'—';
    $('source').textContent=s.source==='downloaded'?text('在线更新后的本地库','Updated local database'):s.source==='embedded'?text('插件内置库','Bundled database'):'—';
    const notice=$('notice');notice.textContent=s.last_error?text('检查/更新失败，原库继续使用：','Check/update failed; existing database retained: ')+s.last_error:s.updating?text('检查/更新中，原库仍可正常查询…','Checking/updating; existing lookups remain available…'):s.last_checked?text(s.update_available?'发现新版，可点击更新。上次检查：':'已是最新数据库。上次检查：',s.update_available?'Update available. Last checked: ':'Database is current. Last checked: ')+new Date(s.last_checked).toLocaleString(text('zh-CN','en-US')):text('尚未在线检查；当前数据库可离线使用。','Not checked online; the current database works offline.');
    notice.dataset.error=s.last_error?'true':'false';
    $('check').disabled=fetching||!!s.updating;$('update').disabled=fetching||!!s.updating||!s.update_available;
  }
  function accept(s){
    // The shared API adapter owns cache revisions for every log view, not
    // just database updates initiated by this particular dialog.
    status=s;
    render();
  }
  function poll(){clearTimeout(timer);timer=null;if(status?.updating)timer=setTimeout(()=>read().catch(()=>{}),1200);}
  async function read(){
    const token=++generation;fetching=true;render();
    try{const s=await api('/ip-database');if(token===generation)accept(s);}
    catch(error){if(token===generation){status={...(status||{}),updating:false,last_error:text('读取数据库状态失败：','Cannot read database status: ')+error.message};render();}}
    finally{if(token===generation){fetching=false;if(status)render();poll();}}
  }
  async function run(action){
    if(fetching||status?.updating)return;
    const token=++generation;clearTimeout(timer);fetching=true;render();
    try{const s=await api('/ip-database/'+action,{method:'POST'});if(token===generation)accept(s);}
    catch(error){if(token===generation){status={...(status||{}),last_error:error.message};render();}}
    finally{if(token===generation){fetching=false;render();poll();}}
  }
  $('open').onclick=()=>{localize();dialog.showModal();read().catch(()=>{});};
  $('close').onclick=$('done').onclick=()=>dialog.close();
  $('check').onclick=()=>run('check');$('update').onclick=()=>run('update');
  try{new MutationObserver(localize).observe(window.parent.document.documentElement,{attributes:true,attributeFilter:['lang','data-locale','data-language']});}catch{}
  localize();return {read};
};
