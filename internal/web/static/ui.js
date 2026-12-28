import {manageDialog,saving} from './dialogs.js';
export {saving};
export {setFieldText,fieldText} from './dialogs.js';

export const $ = (q, root = document) => root.querySelector(q);
export const $$ = (q, root = document) => [...root.querySelectorAll(q)];
export const esc = value => String(value ?? '').replace(/[&<>"']/g, c => ({
  '&':'&amp;', '<':'&lt;', '>':'&gt;', '"':'&quot;', "'":'&#39;'
})[c]);

// Icons use a common 24-unit grid and inherit the surrounding text color.
const paths = {
  grid:'M4 3h5a1 1 0 0 1 1 1v5a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1ZM15 3h5a1 1 0 0 1 1 1v5a1 1 0 0 1-1 1h-5a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1ZM4 14h5a1 1 0 0 1 1 1v5a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1v-5a1 1 0 0 1 1-1ZM15 14h5a1 1 0 0 1 1 1v5a1 1 0 0 1-1 1h-5a1 1 0 0 1-1-1v-5a1 1 0 0 1 1-1Z',
  history:'M3 5v5h5M3.3 10A9 9 0 1 1 5 18M12 7v5l3 2',
  key:'M13 12a5.6 5.6 0 1 0-2-3L3 17v4h4v-3h3v-3l3-3ZM16 7h.01',
  event:'M13.5 2 4 14h7l-.5 8L20 10h-7l.5-8Z',
  upload:'M12 16V3m-5 5 5-5 5 5M4 15v4a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-4',
  download:'M12 3v13m-5-5 5 5 5-5M4 15v4a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-4',
  http:'M21.5 12a9.5 9.5 0 1 1-19 0 9.5 9.5 0 1 1 19 0ZM2.5 12h19M12 2.5c-5.2 5.1-5.2 13.9 0 19 5.2-5.1 5.2-13.9 0-19Z',
  command:'M4 5l6 7-6 7m8 0h8',
  script:'M8 7l-5 5 5 5m8-10 5 5-5 5m-3-14-3 18',
  book:'M12 6C9 4 5 4 2 5v14c3-1 7-1 10 1 3-2 7-2 10-1V5c-3-1-7-1-10 1Zm0 0v14',
  settings:'M10 3V2h4v1l.5 1.6 2 .9 2-1 2.8 3-1.2 1.9.8 2 1.1.6v3l-2 .6-1 1.6.7 2-3.1 2.1-1.8-1.2-2 .5-.6 1.4h-3l-.7-2-2-.9-2 .7-2-3.3 1.3-1.6-.5-2-1.3-.7V9.5l2-.7 1-2-.5-1.6 3.2-2L9 4Zm5.5 9a3.5 3.5 0 1 1-7 0 3.5 3.5 0 1 1 7 0Z',
  panel:'M5 4h14a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2ZM9 4v16',
  server:'M5 3h14a2 2 0 0 1 2 2v3a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2ZM5 14h14a2 2 0 0 1 2 2v3a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-3a2 2 0 0 1 2-2ZM7 6.5h.1M7 17.5h.1',
  logout:'M10 4H5a2 2 0 0 0-2 2v12a2 2 0 0 0 2 2h5M9 12h12m-5-5 5 5-5 5',
  clock:'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0ZM12 7v5l3.5 2',
  calendar:'M5 5h14a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7a2 2 0 0 1 2-2ZM8 3v4m8-4v4M3 10h18m-13 4h.1m4 0h.1m4 0h.1M8 17.5h.1m4 0h.1',
  shield:'M12 2 4 5v6c0 6 5 9 8 11 3-2 8-5 8-11V5l-8-3Zm-3 10 2 2 4-4',
  check:'M5 12l4 4L19 6',
  success:'M21.5 12a9.5 9.5 0 1 1-19 0 9.5 9.5 0 1 1 19 0ZM8 12l2.8 2.8 5.5-5.5',
  plus:'M5 12h14M12 5v14',
  arrowRight:'M4 12h16m-6-6 6 6-6 6',
  upRight:'M6 18 18 6M7 6h11v11',
  chevron:'m9 5 7 7-7 7',
  down:'m6 9 6 6 6-6',
  search:'M17.5 10.5a7 7 0 1 1-14 0 7 7 0 1 1 14 0Zm-2 5L21 21',
  filter:'M3 6h18M6 12h12m-9 6h6',
  edit:'M15 5l4 4m-16 12 5-1L21 7a2 2 0 0 0 0-3l-1-1a2 2 0 0 0-3 0L4 16l-1 5Z',
  trash:'M3 6h18M9 6V3h6v3M5 6l1 13a2 2 0 0 0 2 2h8a2 2 0 0 0 2-2l1-13m-9 4v7m4-7v7',
  close:'M6 6l12 12M18 6 6 18',
  play:'M7 4v16l13-8L7 4Z',
  stop:'M5 5h14v14H5z',
  playCircle:'M21.5 12a9.5 9.5 0 1 1-19 0 9.5 9.5 0 1 1 19 0ZM10 8l6 4-6 4z',
  pause:'M8 5v14m8-14v14',
  refresh:'M20.5 9A9 9 0 1 0 20 16 M21 4v6h-6',
  copy:'M9 9h12v12H9zM5 15H3V3h12v2',
  file:'M5 3h9l5 5v13H5zM14 3v5h5M9 13h6m-6 4h5',
  info:'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0ZM12 11v5m0-9v.4',
  alert:'M10.2 4 2 18.5A1.8 1.8 0 0 0 3.6 21h16.8a1.8 1.8 0 0 0 1.6-2.5L13.8 4a2.1 2.1 0 0 0-3.6 0ZM12 10v4m0 3v.1',
  templates:'M3 4h18v5H3zM3 13h7v7H3zM14 13h7v7h-7z',
  list:'M9 6h12M9 12h12m-12 6h12M3 6h1m-1 6h1m-1 6h1',
  repeat:'M3 10V8a3 3 0 0 1 3-3h13m-3-3 3 3-3 3m5 6v2a3 3 0 0 1-3 3H5m3-3-3 3 3 3',
  spark:'M12 3v4l-4 5 4 5v4m9-9h-4l-5-4-5 4H3m4 0 5 4 5-4',
  sliders:'M3 6h5m4 0h9M3 12h11m4 0h3M3 18h5m4 0h9M8 4v4m8 2v4m-6 2v4',
  more:'M4 12h.01M12 12h.01M20 12h.01',
  layers:'m12 3 10 5-10 5L2 8l10-5ZM2 12l10 5 10-5M2 16l10 5 10-5',
  pulse:'M2 12h5l3-8 4 16 3-8h5',
  send:'M21 3 3 10l8 3 3 8 7-18Zm-10 10L21 3',
  folder:'M3 6a2 2 0 0 1 2-2h5l2.5 3H19a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2Z',
  subscription:'M4 4a16 16 0 0 1 16 16M4 10a10 10 0 0 1 10 10M6 17a1.5 1.5 0 1 0 0 3 1.5 1.5 0 0 0 0-3Z',
  inbox:'M3 13l3.2-9h11.6l3.2 9v7H3zM3 13h5l2 3h4l2-3h5',
  archive:'M4 8V5a2 2 0 0 1 2-2h12a2 2 0 0 1 2 2v3M3 8h18v4H3zM5 12v7a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2v-7m-9 4h4',
  lock:'M6 10h12a2 2 0 0 1 2 2v7a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2v-7a2 2 0 0 1 2-2Zm2 0V7a4 4 0 0 1 8 0v3m-4 4v3'
};
export function icon(name, size=18) {
  return '<svg aria-hidden="true" width="'+size+'" height="'+size+'" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="'+(name==='more'?4:1.85)+'" stroke-linecap="round" stroke-linejoin="round"><path d="'+(paths[name] || paths.info)+'"/></svg>';
}
export const types = {
  http:['HTTP 请求','blue','请求头与正文'],
  download:['文件下载','green','单连接或分片'],
  subscription:['内容订阅','cyan','RSS 或 JSON'],
  command:['本机指令','violet','运行指定程序'],
  script:['执行脚本','amber','Shell 或 Python'],
  event:['发送事件','pink','联动其他任务']
};
export const triggers = { manual:'仅手动', once:'指定时间', interval:'固定间隔', daily:'每天', weekly:'每周', cron:'Cron', event:'事件触发' };
export const statuses = { success:'成功', failed:'失败', queued:'排队中', running:'运行中', retrying:'等待重试', cancelled:'已取消', timeout:'超时', interrupted:'已中断', skipped:'已跳过' };
export const sources = {manual:'手动',schedule:'定时',event:'事件'};
export const week = ['日','一','二','三','四','五','六'];
export const zones = ['Local','Asia/Shanghai','Asia/Hong_Kong','Asia/Taipei','Asia/Tokyo','Asia/Singapore','America/New_York','America/Los_Angeles','Europe/London','Europe/Berlin','UTC'];
export const zone = Intl.DateTimeFormat().resolvedOptions().timeZone || 'Local';
export const pad = x => String(x).padStart(2,'0');
export function format(t, full=false) {
  if(!t) return '—';
  const d = new Date(t);
  return (full?d.getFullYear()+'-':'')+pad(d.getMonth()+1)+'-'+pad(d.getDate())+' '+[d.getHours(),d.getMinutes(),d.getSeconds()].map(pad).join(':');
}
export function duration(r,now=Date.now()) {
  if(!r.started) return '—';
  const ms = Math.max(0,new Date(r.ended||now) - new Date(r.started));
  if(ms<1000) return ms+' ms';
  if(ms<60000) return (ms/1000).toFixed(1)+' 秒';
  return Math.floor(ms/60000)+' 分 '+Math.floor(ms%60000/1000)+' 秒';
}
export function schedule(t) {
  switch(t.type){
    case 'once': return format(t.at);
    case 'daily': return '每天 '+t.clock;
    case 'weekly': return '周'+t.days.map(i=>week[i]).join('、')+' '+t.clock;
    case 'interval': {
      for (const [n,label] of [[86400,'天'],[3600,'小时'],[60,'分钟'],[1,'秒']]) {
        if (t.every%n===0) return '每 '+t.every/n+' '+label;
      }
      return '固定间隔';
    }
    case 'cron': return t.cron;
    case 'event': return '事件 · '+t.event;
    default: return '仅手动';
  }
}
export const typeIcon = k => `<span class="type-icon ${types[k]?.[1]||'green'}">${icon(k,19)}</span>`;
export const statusBadge = k => `<span class="badge ${esc(k)}">${esc(statuses[k]||k)}</span>`;
export const inputAttr = value => `value="${esc(value)}"`;
export function options(items, value) {
  return Object.entries(items).map(([id,name]) => `<option value="${esc(id)}" ${String(value)===id?"selected":""}>${esc(name)}</option>`).join('');
}
export function iconBtn(act,label,pic,id='',extra='') {
  return `<button type="button" title="${esc(label)}" aria-label="${esc(label)}" data-act="${act}" data-id="${esc(id)}" class="icon-btn" ${extra}>${icon(pic,17)}</button>`;
}
export function toast(text,bad=false) {
  const div=document.createElement('div');
  div.className='toast'+(bad?' bad':'');
  div.innerHTML=icon(bad?'alert':'success')+'<span>'+esc(text)+'</span>';
  const holder=$('#toasts');
  holder.append(div);
  if (holder.showPopover) {
    holder.popover='manual';
    if (!holder.matches(':popover-open')) holder.showPopover();
  }
  setTimeout(()=>{
    div.remove();
    if (!holder.children.length && holder.hidePopover) holder.hidePopover();
  },bad?6200:3500);
}
export function modal(dialog,title,body,footer='',kind='') {
  if(dialog.open){
    if(dialog.querySelector('#editor,[data-draft]')||dialog.hasAttribute('aria-busy'))throw new Error('请先完成当前编辑');
    dialog.close();
  }
  dialog.className=kind;
  dialog.removeAttribute('aria-busy');
  dialog.innerHTML=`<div class="modal-head"><h2 id="${dialog.id}Title">${esc(title)}</h2><button type="button" class="icon-btn dialog-close" data-dismiss aria-label="关闭" title="关闭 (Esc)">${icon("close",21)}</button></div>${body}${footer?`<div class="modal-foot">${footer}</div>`:""}`;
  manageDialog(dialog,sections=>confirmDiscard(dialog,title,sections));
  dialog.showModal();
}
export const cancelBtn='<button type="button" class="btn" data-dismiss>取消</button>';
function decision(title,message,yes,{danger=false,discard=false,sections=[],symbol='info'}={}) {
  const d=$('#confirm');
  if(d.open)return Promise.resolve(false);
  return new Promise(resolve=>{
    const body=`<div class="modal-body confirm-body">
      <div class="confirm-symbol">${icon(symbol,23)}</div>
      <div class="confirm-text">
        <p id="confirmMessage">${esc(message)}</p>
        ${sections.length?`<div class="change-list">${sections.map(label=>`<span>${esc(label)}</span>`).join('')}</div>`:''}
      </div>
    </div>`;
    const actions=discard?
      '<button type="button" class="btn discard-btn" id="accept">放弃修改</button><button type="button" class="btn primary" data-dismiss autofocus>继续编辑</button>':
      cancelBtn+'<button type="button" class="btn '+(danger?'danger':'primary')+'" id="accept">'+esc(yes)+'</button>';
    modal(d,title,body,actions,'small decision'+(discard?' discard':danger?' critical':''));
    d.setAttribute('aria-describedby','confirmMessage');
    let result=false;
    $('#accept',d).onclick=()=>{result=true;d.close()};
    d.addEventListener('close',()=>{
      d.removeAttribute('aria-describedby');
      resolve(result);
    },{once:true});
  });
}
function confirmDiscard(dialog,title,sections){
  const task=$('#taskName',dialog)?.value.trim();
  const message=sections.length?
    (task?'「'+task+'」':'当前任务')+'还有修改未保存。放弃后将丢失本次编辑的内容。':
    $('#runForm',dialog)?'本次运行的临时参数已修改。放弃后，任务的默认参数保持不变。':
    '「'+title+'」中的内容还没有保存。放弃后将丢失本次修改。';
  return decision('有未保存的修改',message,'放弃修改',{discard:true,sections,symbol:'edit'});
}
export function ask(title,message,yes='确认',danger=false,symbol){
  return decision(title,message,yes,{danger,symbol:symbol||(danger?'alert':'info')});
}
export async function guarded(button,action) {
  if(button.disabled||button.getAttribute('aria-disabled')==='true')return;
  // Native disabled drops focus before showModal can remember its opener.
  // Block duplicate actions without disturbing keyboard focus.
  button.setAttribute('aria-disabled','true');
  const release=button.form&&button.type==='submit'?saving(button):null;
  try{await action()}catch(err){toast(err.message,true)}finally{
    release?.();
    button.removeAttribute('aria-disabled');
  }
}
export async function copyText(value) {
  try {await navigator.clipboard.writeText(value);toast('已复制')}
  catch {modal($('#confirm'),'复制内容','<div class="modal-body"><textarea readonly>'+esc(value)+'</textarea></div>','<button class="btn" data-dismiss>完成</button>');$('#confirm textarea').select()}
}
export function artwork() {
  return `<svg viewBox="0 0 250 112" class="art" aria-hidden="true">
   <defs><linearGradient id="clockFace" x2="0.9" y2="1"><stop stop-color="#fafcff"/><stop offset="1" stop-color="#e1e9ff"/></linearGradient></defs>
   <ellipse cx="125" cy="99" rx="60" ry="6" fill="#eaf0ff"/>
   <g fill="none" stroke="#c8d7fc" stroke-width="1.6" stroke-linecap="round">
    <path stroke-dasharray="4 5" d="M22 59h37q12 0 12-12V36q0-10 12-10h87q10 0 10 12v28q0 9 9 9h37"/>
    <path d="M57 87h17q8 0 8-8v-7m78-30h27q5 0 5-5V21"/>
    <path d="M46 18v8m4-4h-8m170 17v10m-5-5h10M33 79h-6m3-3v6"/>
   </g>
   <g stroke="#b9cbff" stroke-width="1.4" fill="#f1f5ff">
    <rect x="29" y="40" width="35" height="32" rx="9" transform="rotate(-8 46 56)"/>
    <rect x="186" y="57" width="36" height="32" rx="9" transform="rotate(7 204 73)"/>
    <circle cx="191" cy="14" r="5"/><circle cx="54" cy="87" r="3.5"/>
   </g>
   <g fill="none" stroke="#7897fa" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="m39 53 5 4-4 5m7-1 7-1M198 73l4 4 8-8"/></g>
   <rect x="100" y="6" width="64" height="79" rx="12" fill="#dae4ff" stroke="#aec4ff" stroke-width="1.5" transform="rotate(10 132 46)"/>
   <rect x="84" y="15" width="69" height="78" rx="12" fill="url(#clockFace)" stroke="#9cb4fb" stroke-width="1.6" transform="rotate(-7 118 54)"/>
   <g stroke="#aec5ff" stroke-width="4" stroke-linecap="round"><path d="m97 34 39-5M99 46l23-3M100 58l14-2M102 70l12-2"/></g>
   <circle cx="143" cy="70" r="30" fill="#fff"/>
   <circle cx="143" cy="70" r="27" fill="#4c70f5"/>
   <path d="M143 54v16l11 7" stroke="white" stroke-width="3.8" stroke-linecap="round" stroke-linejoin="round" fill="none"/>
   <circle cx="143" cy="70" r="3.1" fill="white"/>
  </svg>`;
}
