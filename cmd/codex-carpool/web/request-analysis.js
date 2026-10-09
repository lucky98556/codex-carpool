/* Notification-only request analysis. The server aggregates the full range;
 * this client pages IP details; all geography is resolved offline server-side. */
window.__ccCreateRequestAnalysis=({api,state,text,escapeHTML,tokens,countryName=item=>item.country||item.name||'',openLogs,say})=>{
  const $=id=>document.getElementById(id),dialog=$('request-analysis-dialog'),e=escapeHTML;
  const ui={snapshot:null,applied:null,page:1,generation:0,monitor:null,monitorGeneration:0};
  const labels={scope:['分析范围','Scope'],period:['时间范围','Time range'],from:['开始时间','From'],to:['结束时间','To'],monitor:['启用全局异常监测','Enable global anomaly monitoring'],notify:['独立开关 · 仅提醒，不自动封禁','Independent switch · notify only, no automatic blocking'],trend:['请求趋势','Request trends'],legend:['请求量 / 失败量 / 独立 IP · 指向数据点查看详情','Requests / failures / unique IPs · hover or focus for details'],sources:['来源分布','Source distribution'],countries:['国家 / 地区','Country / region'],isps:['运营商','ISP'],geo:['分布按全部已解析请求加权；未解析来源单列，不用归属变化单独判定风险。','Weighted by all resolved requests. Unresolved sources are separate; geography alone is not a risk verdict.'],alerts:['异常中心','Anomaly center'],ips:['IP 来源明细','IP source details'],ipHint:['按请求量排序 · 新 / 常用按每个 Key 的前 7 天学习','Ranked by requests · new / common are learned per Key over the preceding 7 days'],ip:['IP / 来源','IP / source'],location:['归属 / 运营商','Location / ISP'],keys:['关联 Key','Associated Keys'],firstLast:['区间首次 / 最近访问','First / last in range'],frequency:['请求数 / 次每小时','Requests / per hour'],action:['操作','Action'],retention:['基于现存 30 天终态日志；清理日志会影响本面板，不改变累计用量与计费。时间分桶按 UTC，显示本地时间。','Based on retained terminal logs (30 days). Clearing logs affects this panel, not accumulated usage or billing. UTC time buckets; timestamps displayed locally.']};
  const name=key=>state.summary.keys?.find(item=>item.id===key)?.name||key;
  const date=at=>at?new Date(at).toLocaleString(text('zh-CN','en-US')):'—';
  const money=value=>'$'+(Number(value||0)/1e6).toFixed(4);
  const count=value=>Number(value||0).toLocaleString(text('zh-CN','en-US'));
  const localInput=date=>new Date(date.getTime()-date.getTimezoneOffset()*60000).toISOString().slice(0,19);
  const message=value=>{$('request-analysis-notice').textContent=value;};
  // Error banners belong to the current action, not the next successful query
  // or a reopened analysis dialog.
  function clearError(){const node=dialog.querySelector('.dialog-message');node.hidden=true;node.textContent='';}
  function localize(){
    document.querySelectorAll('#request-analysis-dialog [data-ra-text]').forEach(node=>{const pair=labels[node.dataset.raText];if(pair)node.textContent=text(...pair);});
    $('request-analysis-title').textContent=text('请求分析中心','Request analysis center');
    $('request-analysis-launch-label').textContent=text('请求分析','Request analysis');
    $('key-detail-request-analysis').querySelector('span').textContent=text('请求分析','Request analysis');
    for(const [id,zh,en] of [['close','关闭','Close'],['done','完成','Done'],['query','查询','Query'],['prev','上一页','Previous'],['next','下一页','Next'],['resolve','刷新本地归属','Refresh local locations']])$('request-analysis-'+id).textContent=text(zh,en);
    [...$('request-analysis-period').options].forEach((option,i)=>{option.textContent=text(...[['最近 24 小时','Last 24 hours'],['最近 7 天','Last 7 days'],['最近 30 天','Last 30 days'],['自定义','Custom']][i]);});
    [...$('request-analysis-source').options].forEach((option,i)=>{option.textContent=text(...[['全部 IP','All IPs'],['常用 IP 排行','Common IP ranking'],['新 IP 排行','New IP ranking']][i]);});$('request-analysis-source').setAttribute('aria-label',text('IP 来源排行','IP source ranking'));
    const scope=$('request-analysis-scope'),selected=scope.value;
    scope.innerHTML='<option value="">'+text('全部 Key','All Keys')+'</option>'+(state.summary.keys||[]).map(key=>'<option value="'+e(key.id)+'">'+e(key.name||key.id)+'</option>').join('');scope.value=selected;
    renderMonitor();if(ui.snapshot)render();
  }
  function preset(){const custom=$('request-analysis-period').value==='custom';for(const id of ['from','to'])$('request-analysis-'+id).readOnly=!custom;if(!custom){const to=new Date(),from=new Date(to.getTime()-Number($('request-analysis-period').value)*3600000);$('request-analysis-from').value=localInput(from);$('request-analysis-to').value=localInput(to);}}
  function params(){const from=new Date($('request-analysis-from').value),to=new Date($('request-analysis-to').value);if(!Number.isFinite(+from)||!Number.isFinite(+to)||from>=to)throw new Error(text('请选择有效的开始和结束时间。','Select a valid start and end time.'));return {key_id:$('request-analysis-scope').value,from:from.toISOString(),to:to.toISOString()};}
  function renderMonitor(){const s=ui.monitor||{},badge=$('request-analysis-badge'),input=$('request-analysis-monitor-enabled');badge.textContent=count(s.alert_count);badge.hidden=!s.enabled||!s.alert_count;if(!input.disabled)input.checked=!!s.enabled;$('request-analysis-monitor-status').textContent=!s.enabled?text('监测已关闭，历史提醒保留','Monitoring off; historical alerts retained'):s.last_error?text('检查未完成：','Check incomplete: ')+s.last_error:s.last_checked&&!String(s.last_checked).startsWith('0001')?text('每分钟检查 · 上次：','Checked every minute · last: ')+date(s.last_checked):text('等待首次检查（每分钟）','Awaiting first check (every minute)');}
  // Reads started before/during a settings save cannot overwrite its result.
  // The latest status read wins, independently of analysis paging generations.
  function acceptMonitor(status,generation){if(generation===ui.monitorGeneration&&!$('request-analysis-monitor-enabled').disabled){ui.monitor=status;renderMonitor();}}
  async function refreshStatus(){if($('request-analysis-monitor-enabled').disabled)return;const generation=++ui.monitorGeneration;try{acceptMonitor(await api('/request-monitor'),generation);}catch{ /* Analysis availability must not block quota/log refresh. */ }}
  function chart(points){
    if(!points.length)return '<p class="ra-empty">'+text('暂无请求数据','No request data')+'</p>';
    const width=1000,height=190,left=40,top=16,bottom=156,max=Math.max(1,...points.map(p=>Math.max(p.requests,p.failed,p.ips)));
    const x=i=>left+i*(width-left-18)/Math.max(1,points.length-1),y=v=>bottom-Number(v)/max*(bottom-top),colors=['var(--cc-primary)','var(--cc-danger)','#3b82f6'];
    const lines=['requests','failed','ips'].map((field,j)=>'<polyline fill="none" stroke="'+colors[j]+'" stroke-width="2.4" points="'+points.map((p,i)=>x(i)+','+y(p[field])).join(' ')+'"/>').join('');
    const hits=points.map((p,i)=>{const hint=date(p.at)+' · '+text('请求 ','Requests ')+count(p.requests)+' · '+text('失败 ','Failed ')+count(p.failed)+' · IP '+count(p.ips);return '<g><circle cx="'+x(i)+'" cy="'+y(p.requests)+'" r="3" fill="var(--cc-primary)"/><rect class="ra-chart-hit" tabindex="0" role="img" aria-label="'+e(hint)+'" x="'+(x(i)-Math.max(5,470/points.length))+'" y="10" width="'+Math.max(10,940/points.length)+'" height="150" fill="transparent"><title>'+e(hint)+'</title></rect></g>';}).join('');
    return '<svg viewBox="0 0 '+width+' '+height+'" role="img" aria-label="'+text('请求趋势','Request trends')+'">'+[0,.5,1].map(r=>'<path d="M40 '+y(r*max)+'H982" stroke="var(--cc-line)"/><text x="2" y="'+(y(r*max)+4)+'" fill="var(--cc-muted)" font-size="11">'+Math.round(r*max)+'</text>').join('')+lines+hits+'<text x="40" y="184" fill="var(--cc-muted)" font-size="11">'+e(date(points[0].at))+'</text><text x="982" y="184" text-anchor="end" fill="var(--cc-muted)" font-size="11">'+e(date(points.at(-1).at))+'</text></svg><div class="ra-chart-legend"><span>'+text('● 请求量','● Requests')+'</span><span>'+text('● 失败量','● Failures')+'</span><span>'+text('● 独立 IP','● Unique IPs')+'</span></div>';
  }
  function distribution(items,total){return items.length?items.map(item=>'<div class="ra-source"><div><span title="'+e(countryName(item))+'">'+e(countryName(item))+'</span><b>'+count(item.requests)+'</b><small>'+((item.requests/Math.max(1,total))*100).toFixed(1)+'%</small></div><i style="width:'+Math.max(1,item.requests/Math.max(1,total)*100)+'%"></i></div>').join(''):'<p class="ra-empty">'+text('暂无已解析来源','No resolved sources yet')+'</p>';}
  function render(){
    const s=ui.snapshot,o=s.overview,rate=o.requests?o.success/o.requests*100:0,hours=Math.max(1/3600,(new Date(s.to)-new Date(s.from))/3600000);
    $('request-analysis-subtitle').textContent=(ui.applied?.key_id?name(ui.applied.key_id):text('全部 Key','All Keys'))+' · '+date(s.from)+' — '+date(s.to);
    const metrics=[[text('请求数','Requests'),count(o.requests),text('成功 / 失败 / 拦截','Success / failed / blocked')+' '+count(o.success)+' / '+count(o.failed)+' / '+count(o.blocked)],[text('成功率','Success rate'),rate.toFixed(1)+'%',text('分母包含拦截请求','Denominator includes blocked requests')],[text('独立 IP','Unique IPs'),count(o.distinct_ips),text('未读取来源的请求：','Requests with no IP: ')+count(o.missing_ip_requests)],[text('新 IP','New IPs'),count(o.new_ips),text('对至少一个 Key 为新来源；非风险结论','New to at least one Key; not a risk verdict')],['Token',tokens(o.tokens),text('沿用日志已记录总 Token','Uses stored total Tokens')],[text('已核价 USD','Priced USD'),money(o.cost_micros),text('未完整核价请求：','Partly/unpriced requests: ')+count(o.unpriced_requests)]];
    $('request-analysis-metrics').innerHTML=metrics.map(([title,v,note])=>'<article><span>'+e(title)+'</span><strong>'+e(v)+'</strong><small>'+e(note)+'</small></article>').join('');
    $('request-analysis-chart').innerHTML=chart(s.points||[]);
    const chartDetail=document.createElement('p');chartDetail.className='ra-chart-detail';chartDetail.setAttribute('aria-live','polite');chartDetail.textContent=text('绿色：请求 · 红色：失败 · 蓝色：IP','Green: requests · red: failures · blue: IPs');$('request-analysis-chart').append(chartDetail);
    $('request-analysis-chart').querySelectorAll('.ra-chart-hit').forEach(node=>{node.onpointerenter=node.onfocus=()=>{chartDetail.textContent=node.getAttribute('aria-label');};});
    const located=o.located_requests||0,coverage=o.requests?located/o.requests*100:0;
    $('request-analysis-coverage').textContent=text('解析覆盖率 ','Resolved coverage ')+coverage.toFixed(1)+'%';
    $('request-analysis-countries').innerHTML=distribution(s.countries||[],o.requests);$('request-analysis-isps').innerHTML=distribution(s.isps||[],o.requests);
    message(text('未解析 / 内网 / 缺失来源：','Unresolved / local / missing sources: ')+count(o.requests-located)+text(' 次请求。归属为辅助参考，无法代替真实身份判断。',' requests. Geography is approximate and does not identify a person.'));
    if(!o.requests)message(text('当前区间没有留存的终态请求。新 Key 或历史样本不足时仅显示学习中，不强行告警。','No retained terminal requests in this range. New Keys or insufficient history remain in learning; no forced alerts.'));
    const learning=(s.baselines||[]).filter(b=>b.learning).length;
    $('request-analysis-learning').innerHTML='<details><summary>'+text('来源基线已就绪 / 学习中：','Source baselines ready / learning: ')+((s.baselines||[]).length-learning)+' / '+learning+'</summary>'+(s.baselines||[]).map(b=>'<p>'+e(name(b.key_id))+' · '+text(b.learning?'学习中':'已就绪',b.learning?'Learning':'Ready')+' · '+count(b.requests)+text(' 次 / ',' requests / ')+b.active_days+text(' 个活跃日；小时 P95 ',' active days; hourly P95 ')+count(b.hourly_p95)+'</p>').join('')+'<small>'+text('来源基线为区间前 7 天；实时告警使用触发窗口前 7 天，每条告警自带当时基线。至少 50 次请求、3 个活跃日后才告警。','Source baseline: 7 days preceding this range. Live alerts use the 7 days before their own window, with evidence stored per finding. Alerts require ≥50 requests across ≥3 active days.')+'</small></details>';
    const alerts=s.alerts||[],kind={new_ip_volume:text('新来源持续访问','Sustained new source'),many_ips:text('来源 IP 明显增多','Unusually many source IPs'),traffic_spike:text('请求流量突增','Request traffic spike')};
    $('request-analysis-alert-count').textContent=text('按最近发现时间 ','By last seen: ')+count(s.alert_total)+text(' 条 · 最近 50 条',' · latest 50');
    $('request-analysis-alerts').innerHTML=alerts.length?alerts.map((a,i)=>'<article class="ra-alert"><div><b>'+e(kind[a.kind]||a.kind)+'</b><span>'+e(name(a.key_id))+'</span></div><p>'+e(a.ip||'')+' '+text('最近 1 小时：','Last hour: ')+count(a.observed)+' · '+text('历史基线：','Baseline: ')+count(a.baseline)+' · '+text('触发阈值 ≥','Threshold ≥')+count(a.threshold)+'</p><small>'+text('最近发现：','Last seen: ')+e(date(a.last_seen))+'</small><button type="button" data-ra-alert="'+i+'">'+text('查看请求日志','View request logs')+'</button></article>').join(''):'<p class="ra-empty">'+text('当前区间暂无提醒。学习中不强行告警。','No alerts in this range. Insufficient history does not force an alert.')+'</p>';
    $('request-analysis-ips').innerHTML=(s.ips||[]).length?s.ips.map((ip,i)=>{const l=ip.location||{},location=l.status==='local'?text('内网 / 保留地址','Local / reserved'):l.status==='resolved'?[countryName(l),l.region,l.city].filter(Boolean).join(' · '):text('归属待解析','Location unresolved');return '<tr><td><b>'+e(ip.ip)+'</b><div class="ra-tags">'+(ip.common?'<span>'+text('常用','Common')+'</span>':'')+(ip.new?'<span>'+text('新来源','New source')+'</span>':'')+'</div></td><td><span>'+e(location)+'</span><small>'+e(l.isp||'—')+'</small></td><td>'+ip.keys.map(key=>e(name(key))).join('<br>')+'</td><td><span>'+e(date(ip.first))+'</span><small>'+e(date(ip.last))+'</small></td><td><b>'+count(ip.requests)+'</b><small>'+count((ip.requests/hours).toFixed(1))+text(' 次/小时',' /hour')+'</small></td><td><b>'+tokens(ip.tokens)+'</b><small>'+money(ip.cost_micros)+'</small></td><td><button type="button" data-ra-ip="'+i+'">'+text('日志','Logs')+'</button></td></tr>';}).join(''):'<tr><td colspan="7" class="ra-empty">'+text('暂无 IP 记录','No IP records')+'</td></tr>';
    $('request-analysis-page').textContent=text('共 ','Total ')+count(s.ip_total)+' IP · '+text('第 ','Page ')+s.page+' / '+Math.max(1,s.total_pages);
    $('request-analysis-prev').disabled=s.page<=1;$('request-analysis-next').disabled=s.page>=s.total_pages;
    $('request-analysis-alerts').querySelectorAll('[data-ra-alert]').forEach(button=>button.onclick=()=>{const a=alerts[+button.dataset.raAlert];openLogs({key_id:a.key_id,ip:a.ip,from:a.window_from,to:a.window_to});});
    $('request-analysis-ips').querySelectorAll('[data-ra-ip]').forEach(button=>button.onclick=()=>openLogs({...ui.applied,ip:s.ips[+button.dataset.raIp].ip}));
    renderMonitor();
  }
  // Never leave another Key's source/alert panels visible if a new scoped
  // query fails. Only a completed response can repopulate those panels.
  function clearPanels(){for(const id of ['metrics','chart','countries','isps','coverage','learning','alerts','alert-count','ips','page'])$('request-analysis-'+id).replaceChildren();$('request-analysis-prev').disabled=true;$('request-analysis-next').disabled=true;}
  async function load(reset=false){
    if(reset){ui.applied=params();ui.page=1;ui.snapshot=null;clearPanels();}if(!ui.applied)return;
    const generation=++ui.generation,monitorGeneration=$('request-analysis-monitor-enabled').disabled?null:++ui.monitorGeneration,language=text('zh','en'),query=new URLSearchParams({...ui.applied,page:String(ui.page),lang:language,source:$('request-analysis-source').value}),button=$('request-analysis-query');button.disabled=true;clearError();
    if(!ui.snapshot)message(text('正在聚合完整区间…','Aggregating the complete range…'));
    try{const s=await api('/request-analysis?'+query);if(generation!==ui.generation||!dialog.open)return;ui.snapshot=s;ui.page=s.page;acceptMonitor(s.monitor,monitorGeneration);render();}catch(error){if(generation===ui.generation){ui.page=ui.snapshot?.page||1;message(text('分析未完成：','Analysis incomplete: ')+error.message);say(error.message);}}finally{if(generation===ui.generation)button.disabled=false;}
  }
  function open(key=''){ui.generation++;ui.snapshot=null;ui.applied=null;clearError();localize();$('request-analysis-scope').value=key;$('request-analysis-source').value='';$('request-analysis-period').value='24';preset();clearPanels();$('request-analysis-subtitle').textContent=key?name(key):text('全部 Key','All Keys');dialog.showModal();load(true).catch(error=>say(error.message));}
  function close(){ui.generation++;dialog.close();}
  $('request-analysis-open').onclick=()=>open();$('key-detail-request-analysis').onclick=()=>open(state.selected);
  $('request-analysis-close').onclick=close;$('request-analysis-done').onclick=close;dialog.addEventListener('cancel',()=>{ui.generation++;});
  $('request-analysis-period').onchange=preset;$('request-analysis-query').onclick=()=>{if($('request-analysis-period').value!=='custom')preset();return load(true).catch(error=>say(error.message));};
  $('request-analysis-source').onchange=()=>{ui.page=1;load().catch(error=>say(error.message));};
  $('request-analysis-prev').onclick=()=>{ui.page--;load().catch(error=>say(error.message));};$('request-analysis-next').onclick=()=>{ui.page++;load().catch(error=>say(error.message));};
  $('request-analysis-resolve').onclick=()=>load().catch(error=>say(error.message));$('request-analysis-monitor-enabled').onchange=async event=>{
    const input=event.target;input.disabled=true;ui.monitorGeneration++;clearError();
    try{ui.monitor=await api('/request-monitor',{method:'PUT',body:JSON.stringify({enabled:input.checked})});}catch(error){say(error.message);}finally{ui.monitorGeneration++;input.disabled=false;renderMonitor();}
  };
  try{new MutationObserver(()=>{localize();if(dialog.open)load(false).catch(error=>say(error.message));}).observe(window.parent.document.documentElement,{attributes:true,attributeFilter:['lang','data-locale','data-language']});}catch{}
  localize();return {refreshStatus,refreshLocations:()=>{if(dialog.open)load().catch(error=>say(error.message));}};
};
