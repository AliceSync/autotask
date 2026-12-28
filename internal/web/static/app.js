import { $, $$, esc, icon, types, triggers, statuses, sources, typeIcon, statusBadge, format, duration, schedule, zone, options, iconBtn, toast, modal, cancelBtn, ask, guarded, copyText, artwork } from './ui.js';
import { editor, capture, loadDefinition, template } from './editor.js';

import { renderInbox } from './subscriptions.js';

let focusSource='';
const pages = {
  tasks:['任务总览','grid'], history:['运行历史','history'], inbox:['订阅收件箱','inbox'], events:['事件中心','event'],
  secrets:['密钥管理','key'], templates:['任务模板','templates'], settings:['实例设置','settings']
};
const navLink = page => `<a href="#${page}" data-page="${page}">${icon(pages[page][1],19)}${pages[page][0]}${page==='inbox'?'<span id="unreadBadge" hidden></span>':''}</a>`;
const filters = {task:'all', type:'', q:'', status:'', source:'', runQuery:'', taskId:'', page:0, historyPage:0};
let session = sessionStorage.getItem('autotask-session') || '';
let page='tasks', state=null, tag='', loggedIn=false, pending=null, revision=0;
let activeRecord='', lag=0;
const shell=$('#shell'), gate=$('#gate'), stage=$('#stage'), dialog=$('#modal');
const ctx={
  api, refresh:()=>refresh(true), get state(){return state},
  newSecret:callback=>secretForm('', $('#overlay'), callback),
  showNew(){
    Object.assign(filters,{task:'all',type:'',q:'',page:0});
    if(page!=='tasks')location.hash='tasks';
    else if(state)dashboard();
  }
};
const btn=(act,text,pic,primary=false,id='')=>`<button class="btn${primary?' primary':''}" data-act="${act}" data-id="${esc(id)}">${pic?icon(pic):''}${esc(text)}</button>`;
const title=(text,buttons='')=>`<div class="page-head"><h1>${esc(text)}</h1><div class="actions">${buttons}</div></div>`;
const hint=(text)=>`<p class="hint">${esc(text)}</p>`;
const taskById=id=>state.tasks.find(t=>t.id===id);
const active=id=>state.runs.find(r=>r.taskId===id && !r.ended);
const label=(txt,val)=>`<div class="datum"><span>${esc(txt)}</span><strong>${esc(val)}</strong></div>`;

$$('[data-icon]').forEach(el=>el.innerHTML=icon(el.dataset.icon,el.closest('.side-end')?19:17));
$('#address').textContent=location.host;
$('#loginArt').innerHTML=artwork();
$('#nav').innerHTML=`<span class="nav-title">工作空间</span>${['tasks','history','inbox','events','secrets'].map(navLink).join('')}
  <span class="nav-title">工具</span>${navLink('templates')}
  <button data-act="import">${icon('upload',19)}抓包导入</button>
  <button data-act="definition">${icon('file',19)}导入任务</button>`;

function extractLogin(value) {
  value=value.trim();
  if(value.includes('#login=')) return new URLSearchParams(value.slice(value.indexOf('#')+1)).get('login')||'';
  return value;
}
function lock(message='') {
  loggedIn=false; state=null; tag=''; session=''; revision++;
  activeRecord='';focusSource='';
  sessionStorage.removeItem('autotask-session');
  $$('dialog').forEach(d=>{d.close();d.replaceChildren()});
  $('#actionMenu')?.remove();
  $('#toasts').replaceChildren();
  shell.hidden=true; gate.hidden=false;
  stage.replaceChildren();
  $('#loginError').textContent=message;
  $('#token').value='';
  $('#token').focus();
}
async function api(path,method='GET',data,plain=false) {
  const headers={};
  if(session) headers.Authorization='Bearer '+session;
  let body;
  if(method!=='GET'){
    headers['Content-Type']=plain?'text/plain; charset=UTF-8':'application/json';
    body=plain?data:JSON.stringify(data??{});
  }
  if(path==='/state' && tag) headers['If-None-Match']=tag;
  let res;
  try{
    res=await fetch('/api'+path,{method,headers,body,credentials:'omit',cache:'no-store',signal:AbortSignal.timeout(path.endsWith('/verify')?128000:25000)});
  }catch{throw new Error('无法连接本机服务，请检查 AutoTask 是否仍在运行')}
  if(res.status===304) return null;
  const value=await res.json().catch(()=>({error:'本机服务返回了无法识别的内容'}));
  if(!res.ok){
    if(res.status===401 && path!=='/login') lock(value.error);
    throw new Error(value.error || '操作未完成');
  }
  if(path==='/state' && session) tag=res.headers.get('ETag')||'';
  return value;
}
async function login(value) {
  $('#loginError').textContent='';
  const button=$('#login button');
  button.disabled=true;
  try{
    const result=await api('/login','POST',{token:extractLogin(value)});
    session=result.session;
    sessionStorage.setItem('autotask-session',session);
    $('#token').value='';
    await refresh(true);
  }catch(err){lock(err.message)}
  finally{button.disabled=false}
}
$('#login').onsubmit=ev=>{ev.preventDefault(); login($('#token').value)};
function clock() {
  const now=new Date(Date.now()+lag);
  $('#clock').textContent=now.toLocaleTimeString('zh-CN',{hour12:false});
  if(!loggedIn) return;
  $$('[data-elapsed]').forEach(node=>{
    const rec=state.runs.find(r=>r.id===node.dataset.elapsed);
    if(rec) node.textContent=duration(rec);
  });
}
async function refresh(force=false) {
  if(!session) return;
  if(pending){
    if(!force) return pending;
    await pending.catch(()=>{});
    if(!session) return;
  }
  const gen=revision;
  const task=(async()=>{
    try{
      const value=await api('/state');
      if(gen!==revision || !session) return;
      if(value){
        state=value;
        lag=new Date(state.now).getTime()-Date.now();
      }
      if(!state) return;
      const first=!loggedIn;
      loggedIn=true;gate.hidden=true;shell.hidden=false;
      if(first) navigate();
      else if(value || force) render(true);
      updateBar();
      if(activeRecord && dialog.open && value) await loadRecord(activeRecord,true);
    }catch(err) {
      if(!loggedIn) throw err;
      $('#notice').textContent=err.message+'。稍后将自动重连。';
      $('#notice').hidden=false;
    }
  })();
  pending=task;
  try{await task}finally{if(pending===task)pending=null}
}
function updateBar() {
  const unread=$('#unreadBadge');
  unread.textContent=String(state.inbox.unread);unread.hidden=!state.inbox.unread;
  const s=$('#scheduler');
  s.className=state.paused?'paused':'';
  s.title=state.paused?'恢复调度':'暂停调度';
  s.innerHTML=`<i></i>${state.paused?'调度已暂停':'调度运行中'}${icon(state.paused?'play':'pause',14)}`;
  $('#version').textContent='v'+state.version+(state.capabilities.utls?' · uTLS':' · 标准版');
  const notice=$('#notice');
  notice.hidden=!(state.fault||state.paused);
  notice.textContent=state.fault?'保存状态失败，调度已受限。请检查磁盘空间和数据目录权限。':
    state.paused?'全局调度已暂停。恢复后，每项错过的计划最多补交一次。':'';
  clock();
}
function navigate(){
  if(!loggedIn) return;
  const key=location.hash.slice(1);
  page=Object.hasOwn(pages,key)?key:'tasks';
  $('#actionMenu')?.remove();
  shell.classList.remove('mobile-open');
  $$('[data-page]').forEach(el=>{
    el.classList.toggle('selected',el.dataset.page===page);
    if(el.dataset.page===page) el.setAttribute('aria-current','page');else el.removeAttribute('aria-current');
  });
  $('#crumb').textContent=pages[page][0];
  document.title=pages[page][0]+' · AutoTask';
  render(false);
  window.scrollTo(0,0);
}
window.addEventListener('hashchange',navigate);
function render(update) {
  if(!state) return;
  if(update && page==='tasks' && $('#taskTable')){
    $('#stats').innerHTML=stats();
    taskTable();
    return;
  }
  if(update && page==='history' && $('#runTable')){
    runTable();
    return;
  }
  if(update && page==='events' && $('#subscribers')){
    subscribers();
    return;
  }
  switch(page){
    case 'tasks':dashboard();break;
    case 'history':historyView();break;
    case 'inbox':
      renderInbox(ctx,stage,title('订阅收件箱',btn('template','新建订阅','plus',true,'feed')),update,focusSource);
      focusSource='';break;
    case 'events':eventsView();break;
    case 'secrets':secretsView();break;
    case 'templates':templatesView();break;
    case 'settings':settingsView();break;
  }
}
function stats() {
  const recent=state.runs.filter(r=>r.ended && Date.now()+lag-new Date(r.ended)<86400000 && ['success','failed','timeout'].includes(r.status));
  const completed=recent.filter(r=>r.status==='success').length;
  const cards=[
    ['全部任务',state.tasks.length,'layers','blue','当前保存的全部任务'],
    ['自动执行',state.tasks.filter(t=>t.enabled).length,'calendar','violet','已开启定时或事件触发的任务'],
    ['运行中',state.runs.filter(r=>r.status==='running'||r.status==='retrying').length,'pulse','amber','包含等待重试的任务'],
    ['成功率',recent.length?Math.round(completed/recent.length*100)+'%':'—','success','green','最近保留记录中，过去 24 小时成功次数占成功、失败和超时总次数的比例']
  ];
  return cards.map(([name,n,pic,color,tip])=>`<div class="metric card" title="${tip}">
    <div><span>${name}${name==='成功率'?'<small>24h</small>':''}</span><strong>${n}</strong></div>
    <span class="metric-icon ${color}">${icon(pic,23)}</span></div>`).join('');
}
function searchBox(id,placeholder,value) {
  return `<div class="search">${icon('search',17)}<input type="search" id="${id}" aria-label="${placeholder}" placeholder="${placeholder}" value="${esc(value)}" autocomplete="off"><kbd>/</kbd></div>`;
}
function quickCreate(){
  return `<section class="quick"><h2>快速创建</h2><div class="quick-grid">${Object.entries(types).map(([k,[name,,desc]])=>`
    <button class="card quick-tile" data-act="new" data-id="${k}">${typeIcon(k)}<div><strong>${name}</strong><small>${desc}</small></div>${icon('upRight',15)}</button>`).join('')}</div></section>`;
}
function dashboard(){
  stage.innerHTML=title('任务总览',btn('import','导入请求','upload')+btn('new','新建任务','plus',true))+
  `<section class="metrics" id="stats">${stats()}</section>
  <section class="card table-card">
    <div class="toolbar"><div class="tabs" id="taskTabs"></div><div class="controls">
      ${searchBox('q','搜索任务',filters.q)}
      <label class="filter">${icon('filter',16)}<select id="typeFilter" aria-label="按操作类型筛选">${options({'':'全部类型',...Object.fromEntries(Object.entries(types).map(([k,a])=>[k,a[0]]))},filters.type)}</select>${icon('down',14)}</label>
    </div></div>
    <div id="taskTable"></div>
  </section>${quickCreate()}`;
  $('#q').oninput=ev=>{filters.q=ev.target.value;filters.page=0;taskTable()};
  $('#typeFilter').onchange=ev=>{filters.type=ev.target.value;filters.page=0;taskTable()};
  taskTable();
}
function empty(name,text,action='',pic='') {
  return `<div class="empty">${pic?`<span class="empty-icon">${icon(pic,30)}</span>`:artwork()}<h3>${esc(name)}</h3><p>${esc(text)}</p>${action}</div>`;
}
function paginate(list,key,limit) {
  const count=list.length, pages=Math.max(1,Math.ceil(count/limit));
  const n=filters[key]=Math.min(pages-1,Math.max(0,filters[key]));
  return [list.slice(n*limit,n*limit+limit),count>limit?`<div class="pager"><span>共 ${count} 条</span>
    <button data-act="prev" class="btn small-btn" data-id="${key}" ${n?'':'disabled'}>上一页</button>${n+1} / ${pages}
    <button class="btn small-btn" data-act="next" data-id="${key}" ${n===pages-1?'disabled':''}>下一页</button></div>`:''];
}
function taskTable(){
  const q=filters.q.trim().toLowerCase();
  const tabs=[['all','全部任务'],['on','已启用'],['off','未启用']];
  $('#taskTabs').innerHTML=tabs.map(([k,label])=>`<button data-act="filter" data-id="${k}" class="${filters.task===k?'selected':''}">${label}${k==='all'?`<b>${state.tasks.length}</b>`:''}</button>`).join('');
  const visible=state.tasks.filter(t=>(!filters.type||filters.type===t.type) && (filters.task==='all'||t.enabled===(filters.task==='on')) && (!q||[t.name,t.notes,schedule(t.trigger),types[t.type][0]].join(' ').toLowerCase().includes(q)));
  const root=$('#taskTable');
  if(!state.tasks.length){root.innerHTML=empty('还没有任务','从下方选择一种操作，或新建任务并设置执行计划。',btn('new','创建第一个任务','plus',true));return}
  if(!visible.length){root.innerHTML=empty('没有匹配的任务','试试其他关键字，或清除当前筛选条件。',btn('reset','清除筛选'),'search');return}
  const [rows,pager]=paginate(visible,'page',12);
  root.innerHTML=`<div class="table-scroll"><table class="tasks"><thead><tr><th>任务名称</th><th>触发计划</th><th>下次执行</th><th>最近结果</th><th>启用</th><th class="right">操作</th></tr></thead><tbody>${rows.map(taskRow).join('')}</tbody></table></div>${pager}`;
}
function readableSize(value){
  const bytes=Math.max(0,Number(value)||0);
  const index=bytes>=2**30?3:bytes>=2**20?2:bytes>=1024?1:0;
  return (bytes/1024**index).toLocaleString('zh-CN',{maximumFractionDigits:2})+' '+['B','KiB','MiB','GiB'][index];
}
function transferLabel(p){
  if(p.mode==='clock')return '正在对时';
  if(p.mode==='probe')return '探测分片';
  if(p.total>0)return Math.min(100,Math.floor(p.received*100/p.total))+'%';
  return readableSize(p.received);
}
function taskStatus(rec){
  const p=rec.result?.transfer;
  return statusBadge(rec.status)+(p&&rec.status==='running'?`<small class="mini-progress">${esc(transferLabel(p))}</small>`:'');
}
function transferDetails(rec){
  const p=rec.result?.transfer;
  if(!p)return '';
  const title={probe:'分片探测',parts:'分片下载',single:'单连接下载',backup:'密文归档',archive:'版本归档',clock:'服务端对时'}[p.mode]||'传输进度';
  const total=p.total?'/ '+readableSize(p.total):'';
  const done=rec.status==='success';
  const percent=p.total ? Math.min(100,Math.floor(p.received*100/p.total)) : done ? 100 : 0;
  const stats=p.mode==='parts'?`已完成 ${p.completed} / ${p.parts} 片${p.reused?` · 复用 ${p.reused} 片`:''} · 重试 ${p.retries} 次`:'';
  const usage=`${!rec.ended?'当前 '+p.active+' 条 · ':''}峰值 ${p.peak} 条连接`;
  return `<section class="transfer-box transfer-detail">
    <div class="field-head"><strong>${icon(['backup','archive'].includes(p.mode)?'backup':'download',17)} ${title}</strong>
      <span class="digits">${done?'已完成':rec.ended?'已停止':esc(transferLabel(p))}</span></div>
    <progress aria-label="接收进度" max="100" ${p.total||rec.ended?'value="'+percent+'"':''}></progress>
    <div class="transfer-stats digits"><span>${readableSize(p.received)} ${total}</span><span>${usage}</span></div>
    ${stats?hint(stats):''}
    ${p.fallback?hint(p.fallback):''}
    ${(rec.type==='backup'||rec.result.file?.endsWith('/backup.bwenc'))&&done?hint('已保存密文和 SHA-256 清单。未解密或验证密码库内容。'):''}
  </section>`;
}
function taskRow(t){
  const last=state.runs.find(r=>r.taskId===t.id);
  const running=active(t.id), disabled=t.trigger.type==='manual';
  const next=t.blocked?'需要配置':t.next?format(t.next):t.enabled&&t.trigger.type==='event'?'等待事件':!disabled?'未启用':'—';
  return `<tr>
    <td><button class="row-name" data-act="edit" data-id="${esc(t.id)}" title="${esc(t.notes||t.name)}">${typeIcon(t.type)}<span><strong>${esc(t.name)}</strong><small>${t.destination==='archive'?'版本归档':types[t.type][0]}${t.unread?' · '+t.unread+' 未读':''}${t.checkpoint?' · 有续传缓存':''}</small></span></button></td>
    <td><span class="truncate" title="${esc(t.trigger.zone||'')}">${esc(schedule(t.trigger))}</span></td>
    <td>${t.blocked?`<button class="warn-text" data-act="why" data-id="${esc(t.id)}" title="${esc(t.blocked)}">${icon('alert',14)} ${next}</button>`:`<span class="digits">${next}</span>`}</td>
    <td>${last?`<button title="查看运行详情" data-act="record" data-id="${esc(last.id)}">${taskStatus(last)}</button>`:'<span class="muted">未运行</span>'}</td>
    <td>${disabled?'<span class="muted">—</span>':`<button class="switch" role="switch" aria-checked="${t.enabled}" aria-label="${esc(t.name)} 自动执行" title="${t.enabled?'暂停自动执行':'启用自动执行'}" data-act="toggle" data-id="${esc(t.id)}"></button>`}</td>
    <td><div class="row-actions">${running?iconBtn('cancel','取消运行','stop',running.id):iconBtn('run','立即运行','play',t.id)}
      ${iconBtn('edit','编辑任务','edit',t.id)}${iconBtn('more','更多操作','more',t.id)}</div></td>
    </tr>`;
}

function historyView(){
  stage.innerHTML=title('运行历史',btn('refresh','刷新','refresh'))+
   `<section class="card table-card"><div class="toolbar spaced"><div class="controls">
      ${searchBox('runQuery','搜索任务或运行 ID',filters.runQuery)}
      <select aria-label="按状态筛选" id="statusFilter">${options({'':'全部状态',...statuses},filters.status)}</select>
      <select aria-label="按来源筛选" id="sourceFilter">${options({'':'全部来源',...sources},filters.source)}</select>
    </div><span class="muted">保留最近 ${state.historyLimit} 条已结束记录</span></div>
    <div id="runTable"></div></section>`;
  $('#runQuery').oninput=ev=>{filters.runQuery=ev.target.value;filters.historyPage=0;runTable()};
  $('#statusFilter').onchange=ev=>{filters.status=ev.target.value;filters.historyPage=0;runTable()};
  $('#sourceFilter').onchange=ev=>{filters.source=ev.target.value;filters.historyPage=0;runTable()};
  runTable();
}
function runTable(){
  const q=filters.runQuery.toLowerCase().trim();
  const visible=state.runs.filter(r=>(!filters.status||filters.status===r.status) && (!filters.source||filters.source===r.source) && (!filters.taskId||r.taskId===filters.taskId) && (!q||[r.name,r.id,r.eventName].join(' ').toLowerCase().includes(q)));
  const [rows,pager]=paginate(visible,'historyPage',20);
  const filter=filters.taskId?`<div class="subfilter">任务 · ${esc(taskById(filters.taskId)?.name||filters.taskId)}${iconBtn('clearTask','取消限定','close')}</div>`:'';
  const body=rows.length?`<div class="table-scroll"><table><thead><tr><th>任务名称</th><th>状态</th><th>触发来源</th><th>提交时间</th><th>耗时</th><th>尝试</th><th class="right">操作</th></tr></thead><tbody>
  ${rows.map(r=>`<tr><td><button data-act="record" data-id="${esc(r.id)}" class="row-name">${typeIcon(r.type)}<span><strong>${esc(r.name)}</strong><small>${esc(r.id.substring(0,10))}</small></span></button></td>
    <td>${taskStatus(r)}</td><td title="${esc(r.eventName)}">${sources[r.source]}</td><td class="digits">${format(r.queued)}</td>
    <td class="digits" data-elapsed="${esc(r.id)}">${duration(r)}</td><td>${r.attempts}</td>
    <td><div class="row-actions">${!r.ended?iconBtn('cancel','取消运行','stop',r.id):taskById(r.taskId)?iconBtn('run','运行当前版本','play',r.taskId):''}<button class="text-btn" data-act="record" data-id="${esc(r.id)}">详情</button></div></td></tr>`).join('')}</tbody></table></div>${pager}`:
    state.runs.length?empty('没有符合条件的记录','请修改筛选条件。',btn('resetLogs','清除筛选'),'filter'):
      empty('暂无运行记录','任务提交后，可在这里追踪执行过程。','', 'history');
  $('#runTable').innerHTML=filter+body;
}
async function loadRecord(id,update=false) {
  const r=await api('/runs/'+encodeURIComponent(id));
  if(update && (activeRecord!==id || !dialog.open)) return;
  const v=r.result;
  const fields=label('触发来源',sources[r.source]+(r.eventName?' · '+r.eventName:''))+label('任务版本','v'+r.revision)+
    label('提交时间',format(r.queued,true))+label('尝试次数',r.attempts)+label('开始时间',format(r.started,true))+label('结束时间',format(r.ended,true))+
    label('耗时',duration(r))+(v.httpStatus?label('HTTP',v.protocol+' · '+v.httpStatus):'')+(v.exitCode!=null?label('退出码',v.exitCode):'')+
    (v.file?label('文件大小',readableSize(v.size)):'');
  const body=`<div class="modal-body stack">
    <div class="summary-line">${typeIcon(r.type)}<strong>${esc(r.name)}</strong>${statusBadge(r.status)}</div>
    ${transferDetails(r)}
    ${v.subscription?`<div class="transfer-box"><div class="field-head"><strong>${icon('subscription',16)} ${esc(v.subscription.format)}</strong>
      <button class="text-btn" data-act="readFeed" data-id="${esc(r.taskId)}">查看收件箱 ${icon('arrowRight',15)}</button></div>
      ${hint(v.subscription.unchanged?'来源未更新，未重复获取正文':`读取 ${v.subscription.total} 条 · 同批重复 ${v.subscription.duplicates} 条 · 匹配 ${v.subscription.matched} 条 · 收录 ${v.subscription.added} 条`)}
    </div>`:''}
    <div class="data-grid">${fields}</div>
    ${v.file?`<div class="result-block"><small>已保存文件</small><code>${esc(state.directory+'/'+(v.file.startsWith('backups/')?'':'downloads/')+v.file)}</code></div>`:''}
    <div class="result-block"><small>运行 ID</small><code>${esc(r.id)}</code></div>
    ${r.parentId?`<button class="text-btn align-start" data-act="record" data-id="${esc(r.parentId)}">查看上游执行 ${icon('upRight',14)}</button>`:''}
    ${r.error?`<div class="warning">${esc(r.error)}</div>`:''}
    ${v.summary?`<p class="result-block">${esc(v.summary)}</p>`:''}
    ${v.sha256?`<div class="result-block"><small>SHA-256</small><code>${esc(v.sha256)}</code>
      ${v.file&&r.status==='success'?`<button class="text-btn align-start" data-act="verify" data-id="${esc(r.id)}">${icon('shield',15)} 复验本机文件</button><span role="status" class="verify-note"></span>`:''}</div>`:''}
    ${v.output?`<div><h3>输出预览</h3><pre class="console">${esc(v.output)}</pre></div>`:''}
  </div>`;
  const foot=`<button data-dismiss class="btn">关闭</button>${!r.ended?btn('cancel','取消运行','stop',false,r.id):taskById(r.taskId)?btn('run','运行当前版本','play',true,r.taskId):''}`;
  if(update){
    $('.modal-body',dialog).outerHTML=body;
    $('.modal-foot',dialog).innerHTML=foot;
    $('[data-dismiss]', $('.modal-foot',dialog)).onclick=()=>dialog.close();
  }else modal(dialog,'运行详情',body,foot,'medium');
  activeRecord=r.ended?'':id;
}
function eventsView() {
  stage.innerHTML=title('事件中心')+`<div class="split">
    <form id="eventForm" class="card padded stack">
      <div><h2>发送本机事件</h2>${hint('将数据传递给所有已启用的同名订阅任务。')}</div>
      <label>事件名称<input id="eventName" placeholder="例如 report.ready" maxlength="64" required list="eventNames"></label>
      <datalist id="eventNames"></datalist>
      <label>事件数据 <small>可选</small><textarea rows="7" class="mono" id="eventData" placeholder="填写文本或 JSON，不要传入密码等敏感信息"></textarea></label>
      <p class="hint">订阅任务可以使用 <code>{{event}}</code> 和 <code>{{event_data}}</code>。每条事件链中，同一个任务最多执行一次。</p>
      <button class="btn primary align-start" type="submit">${icon('send')}发送事件</button>
      <div id="eventResult" role="status" hidden></div>
    </form>
    <section class="card padded"><div class="section-head"><h2>事件订阅</h2>${btn('subscribe','新建订阅','plus')}</div><div id="subscribers"></div></section>
  </div>`;
  subscribers();
  $('#eventForm').onsubmit=async ev=>{
    ev.preventDefault();
    await guarded($('#eventForm button'),async()=>{
      const name=$('#eventName').value.trim(), data=$('#eventData').value;
      const count=state.tasks.filter(t=>t.enabled && t.trigger.type==='event'&& t.trigger.event===name).length;
      if(!await ask('发送事件',`「${name}」当前有 ${count} 个已启用的订阅。确认触发这些任务？`,'发送'))return;
      const result=await api('/events','POST',{name,data});
      const el=$('#eventResult');el.hidden=false;el.className='note';
      el.textContent=`匹配 ${result.matched} 项，提交 ${result.queued} 项，跳过 ${result.skipped} 项。`;
      await refresh(true);
    });
  };
}
function subscribers() {
  const tasks=state.tasks.filter(t=>t.trigger.type==='event');
  $('#eventNames').innerHTML=[...new Set(tasks.map(t=>t.trigger.event))].map(k=>`<option value="${esc(k)}"></option>`).join('');
  $('#subscribers').innerHTML=tasks.length?tasks.map(t=>`<div class="sub-row">
    ${typeIcon(t.type)}<div><button class="text-btn" data-act="eventName" data-id="${esc(t.trigger.event)}">${esc(t.trigger.event)}</button>
    <small>${esc(t.name)} · ${t.enabled?'已启用':'未启用'}</small></div>${iconBtn('edit','编辑订阅','edit',t.id)}</div>`).join(''):
    empty('暂无订阅','将任务的触发方式设为「事件触发」。','','event');
}
function secretsView() {
  stage.innerHTML=title('密钥管理',btn('secret','添加密钥','plus',true))+
  `<div class="note">${icon('lock',17)}<span>密钥在本机加密存储。通过 <code>{{secret.NAME}}</code> 在 HTTPS 请求头、正文或程序标准输入中引用。运行时使用密钥会隐藏输出。</span></div>
  <section class="card table-card">${state.secrets.length?`<div class="table-scroll"><table><thead><tr><th>名称</th><th>引用方式</th><th class="right">操作</th></tr></thead><tbody>
    ${state.secrets.map(k=>`<tr><td>${esc(k)}</td><td><code>{{secret.${esc(k)}}}</code> ${iconBtn('copySecret','复制引用','copy',k)}</td><td><div class="row-actions">${iconBtn('secret','更新密钥','edit',k)}${iconBtn('dropSecret','删除密钥','trash',k)}</div></td></tr>`).join('')}</tbody></table></div>`:empty('还没有密钥','密钥值只可写入和替换，保存后无法从页面读回。',btn('secret','添加密钥','plus'),'key')}</section>`;
}
function secretForm(name='',target=dialog,onSave=null){
  modal(target,name?'更新密钥':'添加密钥',`<form id="secretForm" class="modal-body stack" autocomplete="off">
    <label>密钥名称<input id="secretName" pattern="[A-Za-z_][A-Za-z0-9_]{0,47}" placeholder="例如 MY_API_KEY" value="${esc(name)}" ${name?'readonly':''} required></label>
    <label>密钥值<input id="secretValue" type="password" autocomplete="new-password" placeholder="保存后无法再次查看" required></label>
    ${hint('如需在 Authorization 中使用 Bearer，请在请求头里写 Bearer {{secret.MY_API_KEY}}。')}
    </form>`,cancelBtn+'<button type="submit" form="secretForm" id="putSecret" class="btn primary">保存密钥</button>','small');
  target.addEventListener('close',()=>{
    if(!target.open)target.replaceChildren();
  },{once:true});
  $('#secretForm').onsubmit=ev=>{
    ev.preventDefault();
    guarded($('#putSecret'),async()=>{
      const key=$('#secretName').value.trim(), value=$('#secretValue').value;
      if(state.secrets.includes(key) && !await ask('替换密钥','所有使用该密钥的任务将从下次运行开始使用新值。','替换'))return;
      await api('/secrets/'+encodeURIComponent(key),'PUT',{value});
      $('#secretValue').value='';
      target.close();await refresh(true);if(onSave)onSave(key);toast('密钥已保存');
    });
  };
}

function templatesView(){
  const presets=[
    ['split','download','大文件分片下载','自动检查 Range，默认 4 条连接、每片 4 MiB，失败可单片重试。'],
    ['feed','subscription','订阅 RSS、Atom 和 JSON Feed','每 30 分钟检查新文章，首次收录前 20 条。可按关键词筛选。'],
    ['list','subscription','订阅 JSON 列表','按字段路径读取版本列表，首次建立基准。有新版本时发送 releases.new 和新增数量。'],
    ['archive','download','接口响应归档','每天 21:00 保存独立版本和校验清单。默认保留全部，支持按份数清理。'],
    ['backup','download','Bitwarden-go 密文备份','每 30 分钟对时、签名并保存密文。请先设置你的 HTTPS 地址和备份密钥。'],
    ['daily','http','工作日接口检查','周一至周五 09:00 发送 GET 请求，检查响应状态码。'],
    ['report','download','每日文件下载','每天 18:00 下载文件，按日期命名并限制大小。'],
    ['version','http','联动 1 · 查询版本','提取 /data/version。首次和版本变化时发送 version.ready 事件。'],
    ['versionFile','download','联动 2 · 按版本下载','订阅 version.ready，将版本编码进下载地址。请先配置并启用此订阅。'],
    ['json','http','发送 JSON 通知','使用参数填充 JSON 正文，手动发送 POST 请求。'],
    ['event','event','定时发送事件','每小时触发 report.ready，联动已订阅的任务。'],
    ['local','command','查看磁盘空间','通过独立参数调用本机 df，记录输出。'],
    ['script','script','处理事件数据','订阅 report.ready，将事件数据作为独立位置参数。']
  ];
  stage.innerHTML=title('任务模板',btn('definition','导入任务','file'))+
    `<div class="note">${icon('info',17)}模板只会打开编辑器，不会自动保存或执行。使用前请复核请求地址、指令和时间。</div>
    <div class="template-grid">${presets.map(([id,type,name,desc])=>`<section class="card padded">
      <div class="summary-line">${typeIcon(type)}<span>${types[type][0]}</span></div><h2>${name}</h2><p>${desc}</p>
      <button class="text-btn" data-act="template" data-id="${id}">使用模板 ${icon('arrowRight',16)}</button></section>`).join('')}</div>`;
}
function capacity(){
  const {workers,downloads,connections}=state.limits;
  const groups=[['并发任务','layers',state.running,workers],['同时下载','download',state.downloading,downloads],['下载连接','pulse',state.connections,connections]];
  return `<section class="card capacity padded">
    <div class="section-head"><h2>并发管理</h2>${btn('limits','调整并发','sliders')}</div>
    <div class="capacities">${groups.map(([name,ico,current,limit])=>`<div>
      <div class="field-head"><span>${icon(ico,16)} ${name}</span><strong class="digits">${current} <small>/ ${limit}</small></strong></div>
      <progress aria-label="${name}" max="${limit}" value="${Math.min(limit,current)}"></progress>
    </div>`).join('')}</div>
    ${hint('当前占用 / 上限。文件下载与密文备份共用下载配额，分片并发在每个文件任务中设置。')}
  </section>`;
}
function limitsForm(){
  activeRecord='';
  const old=state.limits;
  const input=(key,caption,limit,desc)=>`<label>${caption} <small>1–${limit}</small><input type="number" min="1" max="${limit}" id="limit-${key}" value="${old[key]}" required><small>${desc}</small></label>`;
  modal(dialog,'调整并发',`<form class="modal-body stack" id="limitForm">
    ${input('workers','并发任务上限',16,'全部任务共享。重试等待也占用任务名额。')}
    ${input('downloads','同时下载文件数',16,'每个文件或版本归档占一个下载名额。')}
    ${input('connections','下载连接总数',32,'多个分片和单连接传输共享。按并行请求计数，HTTP/2 可复用连接。普通 HTTP 请求只受任务数限制。')}
    <div class="note" id="limitNote"></div>
    <p class="hint">保存后立即生效并持久化。调低上限不会中止已开始的任务和传输。显式启动参数在下次启动时可临时覆盖。</p>
  </form>`,cancelBtn+'<button class="btn primary" form="limitForm" id="applyLimits">保存设置</button>','small');
  const form=$('#limitForm');
  const read=key=>Number($('#limit-'+key,form).value);
  const note=()=>{$('#limitNote').textContent=`当前配置最多同时调度 ${Math.max(0,Math.min(16,read('workers'),read('downloads')))} 个下载任务，共享 ${Math.max(0,Math.min(32,read('connections')))} 条连接。`};
  form.oninput=note;note();
  form.onsubmit=ev=>{
    ev.preventDefault();
    guarded($('#applyLimits'),async()=>{
      await api('/limits','PUT',{revision:old.revision,workers:read('workers'),downloads:read('downloads'),connections:read('connections')});
      if(form.isConnected)dialog.close();
      await refresh(true);toast('并发设置已保存');
    });
  };
}
function settingsView(){
  const c=state.capabilities;
  stage.innerHTML=title('实例设置',btn('logout','退出登录','logout'))+capacity()+
   `<div class="split">
    <section class="card padded stack">
      <h2>调度器</h2>
      <div class="data-grid">
        ${label('程序版本','v'+state.version)}${label('监听地址',location.host)}
        ${label('启动时间',format(state.started,true))}${label('浏览器时区',zone)}
        ${label('并发上限',state.workers+' 项')}${label('保留历史',state.historyLimit+' 条')}
        ${label('全局调度',state.paused?'已暂停':'运行中')}${label('当前排队',state.runs.filter(r=>r.status==='queued').length+' 项')}
      </div>
      <div class="result-block"><small>私有数据目录</small><code>${esc(state.directory)}</code></div>
      <div class="result-block"><small>下载目录</small><code>${esc(state.directory)}/downloads</code></div>
      <div class="result-block"><small>版本归档目录</small><code>${esc(state.directory)}/backups</code></div>
      <div>${btn('pause',state.paused?'恢复调度':'暂停调度',state.paused?'play':'pause',state.paused)}</div>
      ${hint('暂停会阻止新任务提交。已经排队和运行的任务继续执行。恢复后，错过的计划每项最多补交一次。')}
    </section>
    <section class="card padded stack"><h2>运行权限</h2>
      ${[['本机指令与脚本',c.exec,'-allow-exec','以当前用户权限运行，没有沙箱隔离。'],['私网与回环请求',c.private,'-allow-private','允许访问本机及私有地址，始终禁止链路本地地址。'],['uTLS 兼容模式',c.utls,'autotask-utls','使用浏览器 ClientHello 兼容配置，并验证服务器证书。']].map(([name,on,flag,text])=>`<div class="setting-row">
        <div><strong>${name}</strong><span class="badge ${on?'success':'skipped'}">${on?'可用':'关闭'}</span></div>${hint(text)}<code>${flag}</code></div>`).join('')}
      <div class="note">为保护本机，权限只在程序启动时设置。更改权限后，需要重新启动实例。</div>
    </section>
   </div>`;
}
function help() {
  modal(dialog,'使用指南',`<div class="modal-body stack guide">
    <h3>第一次使用</h3>
    <p>新建任务，选择执行内容并保存。默认仅手动运行。定时或事件任务需要打开「自动执行」。点击列表中的播放按钮可以单独运行一次，不会改变原计划。</p>
    <h3>从现有请求开始</h3>
    <p>在浏览器开发者工具的网络面板复制 cURL、Copy as fetch 或导出 HAR。选择「导入请求」，复核解析结果，再创建草稿。只处理你有权使用的数据，检查查询、路径、正文和头部是否仍有敏感信息。</p>
    <h3>参数与密钥</h3>
    <p>在「参数与策略」中声明参数。例如定义 <code>city</code> 后，用 <code>{{url:city}}</code> 填充查询，<code>{{path:city}}</code> 填充路径，<code>{{json:city}}</code> 生成带引号的 JSON 字符串。普通参数不会加密。</p>
    <p><code>{{date}}</code> 是计划时区日期，<code>{{now}}</code> 是带偏移的时间，<code>{{unix}}</code> 是秒时间戳。还可使用 <code>{{task_id}}</code>、<code>{{run_id}}</code>、<code>{{event}}</code>、<code>{{event_data}}</code>。</p>
    <h3>分片与并发</h3><p>在「实例设置」调整总任务、下载文件和下载连接上限。在「网络请求 → 保存文件」选择自动分片，设置单文件并发、分片大小和重试。当前进度及回退原因可在运行详情查看。启用续传需提供预期 SHA-256，重新运行时复核分片，清除缓存可使用任务菜单。</p>
    <h3>订阅与收件箱</h3><p>新建网络请求后选择「订阅收件箱」。RSS、Atom 和 JSON Feed 会自动识别，普通 JSON 数组可映射字段。用「预览样本」在本机试解析。若希望定期检查，请设置触发计划。订阅只在有新条目时发出成功事件，收件箱保留最新 500 条。</p>
    <h3>版本归档</h3><p>将文件输出设为「版本归档」后，每次成功请求都会创建一份带校验清单的副本。选择 Bitwarden-go 签名认证时，先对时再下载，只保存服务端返回的密文。备份密钥也用于恢复，请单独妥善保管。不要将用户登录密码或其他服务令牌填入这里。</p>
    <h3>事件与重试</h3>
    <p>先创建一个订阅命名事件的任务并启用，再在「事件中心」发送同名事件。也可在上游任务的「参数与策略」中设置后续事件。后续事件默认携带上游运行 ID，成功时也可改为文件路径、SHA-256、状态码或非敏感 JSON 字段。不应对存在重复扣款、重复发送等风险的操作启用自动重试。</p>
    <h3>快捷键</h3><p><kbd>N</kbd> 新建任务　<kbd>/</kbd> 聚焦搜索　<kbd>Esc</kbd> 关闭弹窗　<kbd>Ctrl / ⌘ + S</kbd> 保存编辑</p>
    <p class="hint">更多离线构建、API 与权限说明见项目中的 README.md 和 docs 目录。</p></div>`,'<button class="btn primary" data-dismiss>知道了</button>','medium');
}

async function runTask(id){
  const task=await api('/tasks/'+id);
  const t=taskById(id);
  if(t?.blocked)throw new Error(t.blocked);
  if(state.paused)throw new Error('调度已暂停，请先恢复');
  const a=task.action, items=Object.entries(task.params||{});
  const summary=a.request?a.request.method+' '+a.request.url:a.event?a.event.name:a.program.path;
  const output=a.output||{},type=output.type==='inbox'?'subscription':['archive','file'].includes(output.type)?'download':a.type;
  activeRecord='';
  modal(dialog,'立即运行',`<form class="modal-body stack" id="runForm">
    <div class="summary-line">${typeIcon(type)}<div><strong>${esc(task.name)}</strong><small>${output.type==='archive'?'版本归档':types[type][0]} · v${task.revision}</small></div></div>
    <div class="result-block"><small>执行目标</small><code>${esc(summary)}</code></div>
    ${a.auth?`<div class="note column">${a.auth.type==='bitwarden-go'?'对时并签名，下载原始密文，不解密。':a.auth.type==='bearer'?'使用 Bearer 认证。':'附加密钥头 '+esc(a.auth.header)+'。'}密钥引用 ${esc(a.auth.secretRef)}</div>`:''}
    ${output.type==='archive'?hint(output.keep?'归档成功后仅保留最近 '+output.keep+' 份同源历史。':'每次创建独立归档，保留所有版本。'):''}
    ${output.type==='inbox'?hint('收录新条目，不访问文章或附件。'+(output.baseline?'首次仅建立基准。':'首次最多收录 '+output.firstLimit+' 条。')):''}
    ${output.replace?hint('校验通过后允许替换同名文件。'):''}
    ${output.connections>1?hint(`单文件最多 ${output.connections} 条连接 · 每片 ${output.chunkMB} MiB · 允许自动回退到单连接`):''}
    ${output.resume?hint(t?.checkpoint?'将先重新探测文件，复核并复用可用的缓存分片。':'已开启断点续传，取消或中断时保留分片缓存。'):''}
    ${a.program?`<div class="warning">本次将以当前账户权限执行本机程序。请确认代码和参数来自可信来源。</div>
      ${a.program.script?`<pre class="console">${esc(a.program.script)}</pre>`:''}
      ${a.program.args?.length?`<code>${esc(JSON.stringify(a.program.args))}</code>`:''}`:''}
    ${items.length?'<h3>本次参数</h3>':''}
    ${items.map(([key,value])=>`<label>${esc(key)}<input data-param="${esc(key)}" value="${esc(value)}"></label>`).join('')}
    ${task.policy.retries?`<div class="warning">执行失败时将最多重试 ${task.policy.retries} 次。</div>`:''}
    ${hint('只执行一次，临时参数不会写回任务。原有自动计划保持不变。')}
  </form>`,cancelBtn+'<button class="btn primary" form="runForm" id="runNow">'+icon('play',16)+'确认运行</button>','medium');
  $('#runForm').onsubmit=ev=>{
    ev.preventDefault();guarded($('#runNow'),async()=>{
      const params=Object.fromEntries($$('[data-param]',dialog).map(el=>[el.dataset.param,el.value]));
      const v=await api('/tasks/'+id+'/run','POST',{revision:task.revision,params});
      dialog.close();toast('已提交执行');await refresh(true);
      await loadRecord(v.id);
    });
  };
}
function more(el,id){
  $('#actionMenu')?.remove();
  const menu=document.createElement('div');
  menu.id='actionMenu';menu.className='card';
  const entries=[['logs','运行历史','history'],['duplicate','复制任务','copy'],['export','导出定义','download']];
  if(taskById(id)?.destination==='inbox')entries.unshift(['readFeed','查看收件箱','inbox']);
  if(taskById(id)?.checkpoint && !active(id))entries.push(['clearParts','清除续传缓存','close']);
  entries.push(['delete','删除任务','trash']);
  menu.innerHTML=entries.map(([act,name,pic])=>`<button data-act="${act}" data-id="${esc(id)}">${icon(pic,16)}${name}</button>`).join('');
  document.body.append(menu);
  const box=el.getBoundingClientRect();
  menu.style.left=Math.max(8,box.right-menu.offsetWidth)+'px';
  menu.style.top=(box.bottom+menu.offsetHeight+8<innerHeight?box.bottom+4:box.top-menu.offsetHeight-4)+'px';
  $('button',menu).focus();
}
async function exportTask(id){
  if(!await ask('导出任务定义','导出文件不含密钥库中的值，但会包含普通参数、地址、脚本和正文。分享前请复核文件。','导出'))return;
  const v=await api('/tasks/'+id+'/export');
  const url=URL.createObjectURL(new Blob([JSON.stringify(v,null,2)],{type:'application/json'}));
  const a=document.createElement('a');a.href=url;a.download='autotask-'+id+'.json';a.click();
  setTimeout(()=>URL.revokeObjectURL(url),2000);
}
async function action(el) {
  const {act,id}=el.dataset;
  const t=taskById(id);
  const path='/tasks/'+encodeURIComponent(id||'');
  switch(act){
    case 'menu':
      shell.classList.toggle(matchMedia('(max-width: 900px)').matches?'mobile-open':'compact');
      break;
    case 'new': editor(ctx,null,id||'http');break;
    case 'edit': editor(ctx,await api(path));break;
    case 'import':
      capture(ctx,(draft,target)=>{
        const action={type:'http',request:draft.request,output:{type:target==='list'?'inbox':target}};
        if(target==='list')action.processor=template('list').action.processor;
        if(target==='inbox')action.processor={type:'feed'};
        editor(ctx,{name:'',action,trigger:{type:'manual'}},'http',draft);
      });break;
    case 'definition': loadDefinition(ctx);break;
    case 'template': editor(ctx,template(id));break;
    case 'help': help();break;
    case 'limits':limitsForm();break;
    case 'why': if(t) toast(t.blocked,true);break;
    case 'more':more(el,id);break;
    case 'export':await exportTask(id);break;
    case 'duplicate': {
      const spec=await api(path);
      delete spec.id;spec.enabled=false;spec.name+=' · 副本';
      editor(ctx,spec);break;
    }
    case 'clearParts':
      if(t?.checkpoint && await ask('清除续传缓存',`要清除「${t.name}」的未完成分片吗？已发布文件会保留，下次下载从头开始。`,'清除缓存',true)){
        await api(path+'/checkpoint','DELETE',{revision:t.revision});toast('已清除续传缓存');await refresh(true);
      }break;
    case 'delete':
      if(t && await ask('删除任务',`确定删除「${t.name}」？${t.checkpoint?'未完成的续传缓存将被清除。':''}已发布文件、收件箱条目和运行历史将保留。`,'删除',true)){
        await api(path,'DELETE',{revision:t.revision});toast('已删除任务');await refresh(true);
      }break;
    case 'toggle':
      if(!t)return;
      if(!t.enabled && t.blocked)throw new Error(t.blocked);
      if(!t.enabled && !await ask('启用自动执行',`「${t.name}」将按「${schedule(t.trigger)}」自动执行。请确认操作内容和时间。`,'启用'))return;
      await api(path+'/enabled','POST',{revision:t.revision,enabled:!t.enabled});
      toast(t.enabled?'已停用自动执行':'已启用自动执行');await refresh(true);break;
    case 'pause':{
      const paused=!state.paused;
      if(!await ask(paused?'暂停全局调度':'恢复全局调度',paused?'暂停将阻止新任务、事件和后续任务提交。已经排队或运行的任务继续执行。':'每项已错过的计划最多补交一次。',paused?'暂停':'恢复'))return;
      await api('/pause','POST',{paused});await refresh(true);break;
    }
    case 'run': await runTask(id);break;
    case 'verify':{
      const note=el.nextElementSibling;
      note.textContent='正在读取本机文件并计算 SHA-256…';
      try{
        await api('/runs/'+encodeURIComponent(id)+'/verify','POST');
        note.textContent='复验通过，大小和 SHA-256 与本次记录一致。';
        note.classList.remove('error');
      }catch(e){
        note.textContent=e.message;
        note.classList.add('error');
      }
      break;
    }
    case 'cancel':
      if(await ask('取消运行','将停止当前操作和剩余重试。已经发生的外部操作无法撤销。','停止运行',true)){
        await api('/runs/'+id+'/cancel','POST');toast('已请求停止');await refresh(true);
      }break;
    case 'record':await loadRecord(id);break;
    case 'readFeed':
      if(dialog.open)dialog.close();
      focusSource=id;
      if(page==='inbox')render(false);else location.hash='inbox';
      break;
    case 'logs':
      Object.assign(filters,{taskId:id,historyPage:0,runQuery:'',status:'',source:''});
      location.hash='history';break;
    case 'clearTask':filters.taskId='';filters.historyPage=0;runTable();break;
    case 'filter':filters.task=id;filters.page=0;taskTable();break;
    case 'reset':Object.assign(filters,{task:'all',type:'',q:'',page:0});dashboard();break;
    case 'resetLogs':Object.assign(filters,{taskId:'',historyPage:0,runQuery:'',status:'',source:''});historyView();break;
    case 'prev':case 'next':filters[id]+=act==='prev'?-1:1;page==='tasks'?taskTable():runTable();break;
    case 'refresh':await refresh(true);toast('已刷新');break;
    case 'subscribe':editor(ctx,{name:'',trigger:{type:'event'},action:{type:'http'}});break;
    case 'eventName':$('#eventName').value=id;$('#eventData').focus();break;
    case 'secret':secretForm(id);break;
    case 'copySecret':await copyText('{{secret.'+id+'}}');break;
    case 'dropSecret':
      if(await ask('删除密钥','确定移除 '+id+'？引用它的停用任务将无法执行。','删除',true)){
        await api('/secrets/'+encodeURIComponent(id),'DELETE');toast('密钥已移除');await refresh(true);
      }break;
    case 'logout':
      if(await ask('退出登录','退出后控制台将锁定，已启用的调度会继续运行。','退出登录')){
        try{await api('/logout','POST')}finally{lock()}
      }break;
  }
}
document.addEventListener('click',ev=>{
  const el=ev.target.closest('[data-act]');
  const menu=$('#actionMenu');
  if(menu)menu.remove();
  if(!loggedIn || !el || el.disabled) return;
  if(el.dataset.act!=='menu') shell.classList.remove('mobile-open');
  if(el.dataset.act==='more'){action(el);return}
  guarded(el,()=>action(el));
});
dialog.addEventListener('close',()=>{
  if(!dialog.open){activeRecord='';dialog.replaceChildren()}
});
document.addEventListener('keydown',ev=>{
  if(ev.key==='Escape'){shell.classList.remove('mobile-open');$('#actionMenu')?.remove()}
  if(!loggedIn || document.querySelector('dialog[open]') || ev.ctrlKey||ev.metaKey||ev.altKey||ev.target.matches('input,select,textarea')) return;
  if(ev.key==='/'){
    const q=$('#q')||$('#runQuery')||$('#inboxSearch');if(q){ev.preventDefault();q.focus()}
  }
  if(ev.key.toLowerCase()==='n')editor(ctx);
});
window.addEventListener('resize',()=>$('#actionMenu')?.remove());
document.addEventListener('scroll',()=>$('#actionMenu')?.remove(),true);
document.addEventListener('visibilitychange',()=>{if(!document.hidden && loggedIn) refresh()});
let lastPoll=0;
setInterval(()=>{
  if(!loggedIn || document.hidden)return;
  const interval=state?.downloading>0?900:2400;
  if(Date.now()-lastPoll>=interval){lastPoll=Date.now();refresh()}
},300);
setInterval(clock,1000);
async function boot(){
  if(location.hash.startsWith('#login=')){
    const token=extractLogin(location.hash);
    history.replaceState(null,'',location.pathname);
    await login(token);
  }else if(session){
    try{await refresh(true)}catch(err){lock(err.message)}
  }else lock();
}
boot();
