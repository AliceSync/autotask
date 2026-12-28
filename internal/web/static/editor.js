import { $, $$, esc, icon, triggers, options, inputAttr, week, zone, zones, pad, toast, modal, cancelBtn, guarded, ask, copyText, saving, fieldText, setFieldText } from './ui.js';

import {inspection} from './run.js';
import {syncPermissionHints} from './permissions.js';
import {signingPanel, mountSigning, sameRule} from './signing.js';
import {catalog} from './templates.js';
import {collectionPanel, getCollection, previewItems} from './subscriptions.js';

import {authTypes,authFields,identityFields,refreshCredentials,extraAuth,allowsFollow} from './credentials.js';
import {networkFields,readNetwork,mountNetwork,mountVault,refreshKeys} from './network.js';
import {noticePanel,readNotice,mountNotice} from './notifications.js';

const actions={http:'网络请求',command:'本机指令',script:'执行脚本',event:'发送事件'};
const outputs={response:['检查响应','pulse'],file:['保存文件','download'],archive:['版本归档','archive'],inbox:['订阅收件箱','subscription']};
const verbs=['GET','POST','PUT','PATCH','DELETE','HEAD','OPTIONS'];
const choices = list => Object.fromEntries(list.map(v=>[v,v]));
const check = value => value?'checked':'';
const number = (id,label,value,min,max) => `<label>${label}<input type="number" id="${id}" min="${min}" max="${max}" ${inputAttr(value)} required></label>`;
const tiny = (id,caption,pic='plus') => `<button type="button" class="text-btn" id="${id}">${icon(pic,15)}${caption}</button>`;
const tick = (id,caption,enabled) => `<label class="check"><input id="${id}" type="checkbox" ${check(enabled)}>${caption}</label>`;
const rowAdd = (id,label,button='添加')=>`<div class="field-head"><strong>${label}</strong>${tiny('add'+id,button)}</div><div class="row-list" id="${id}"></div>`;
const templates = ['{{date}}','{{now}}','{{unix}}','{{run_id}}','{{task_id}}','{{event}}','{{event_data}}'];
const chips = values=>values.map(k=>`<button type="button" class="chip mono" title="复制引用" data-copy="${esc(k)}">${esc(k)}</button>`).join('');
const browserTime = value =>{
  const t=new Date(value || Date.now()+3600000);
  return t.getFullYear()+'-'+pad(t.getMonth()+1)+'-'+pad(t.getDate())+'T'+pad(t.getHours())+':'+pad(t.getMinutes())+':'+pad(t.getSeconds());
};
function row(box,name='',value='',kind='headers',focus=false){
  const div=document.createElement('div');
  div.className='pair'+(kind==='args'?' arg':'');
  const key=kind==='headers'?'头名称':kind==='params'?'参数名':'查询名称';
  const val=kind==='headers'?'请求头值':kind==='params'?'默认值':kind==='args'?'单个参数':'查询值';
  const multi=kind==='params'||kind==='args'||kind==='query';
  div.innerHTML=`${kind==='args'?'':`<input class="pair-key mono" aria-label="${key}" placeholder="${key}" ${inputAttr(name)} spellcheck="false">`}
    ${multi?`<textarea rows="1" class="pair-val mono" placeholder="${val}" aria-label="${val}" spellcheck="false"></textarea>`:`<input class="pair-val mono" aria-label="${val}" placeholder="${val}" ${inputAttr(value)} spellcheck="false">`}
    <button type="button" class="icon-btn remove" title="移除此行" aria-label="移除此行">${icon('close',16)}</button>`;
  if(multi)setFieldText($('.pair-val',div),value);
  $('.remove',div).onclick=()=>{div.remove();box.dispatchEvent(new Event('input',{bubbles:true}))};
  box.append(div);
  if(focus)$('input,textarea',div).focus();
  return div;
}
function pairs(box,strict=true){
  return $$('.pair',box).map(el=>{
    const name=$('.pair-key',el)?.value.trim(),value=fieldText($('.pair-val',el));
    if(!name && value && strict)throw new Error('请补全参数名或请求头名称');
    return {name,value};
  }).filter(v=>v.name);
}
function queryEditor(urlInput) {
  const original=urlInput.value.trim();
  const dialog=$('#overlay');
  const at=original.indexOf('?');
  const base=at<0?original:original.slice(0,at);
  if(!base){toast('请先填写请求地址',true);urlInput.focus();return}
  modal(dialog,'编辑查询参数',`<div class="modal-body stack">
    <p class="hint">保存时会重新编码查询字符串。需要保留签名或原始编码时，请直接编辑 URL。</p>
    ${rowAdd('queryPairs','查询参数','添加参数')}
    <p class="hint">支持重复名称。动态参数可填写 <code>{{url:city}}</code>。</p></div>`,
    cancelBtn+'<button class="btn primary" id="commitQuery" data-draft>应用到地址</button>','medium');
  const box=$('#queryPairs');
  if(at>=0)for(const [key,val] of new URLSearchParams(original.slice(at+1)))row(box,key,val,'query');
  if(!box.children.length)row(box,'','','query',true);
  $('#addqueryPairs').onclick=()=>row(box,'','','query',true);
  $('#commitQuery').onclick=()=>guarded($('#commitQuery'),async()=>{
    const encode=v=>encodeURIComponent(v).replace(/%7B%7Burl%3A([A-Za-z0-9_]+)%7D%7D/g,'{{url:$1}}');
    const args=pairs(box).map(p=>encode(p.name)+'='+encode(p.value));
    urlInput.value=base+(args.length?'?'+args.join('&'):'');
    urlInput.dispatchEvent(new Event('input',{bubbles:true}));dialog.close();
  });
}
function requestPanel(ctx,r,a,trusted) {
  const tls={standard:'标准 TLS · Go',chrome:'Chrome · uTLS',firefox:'Firefox · uTLS',safari:'Safari · uTLS'};
  return `<section id="requestPanel" class="stack">
    <div><h3>响应处理</h3><div class="kind-grid destinations">${Object.entries(outputs).map(([k,[label,pic]])=>`<button type="button" data-output="${k}">${icon(pic,17)}${label}</button>`).join('')}</div></div>
    <div>
      <div class="field-head"><strong>请求地址 <em>*</em></strong><div class="inline">${tiny('query','查询参数','sliders')}${tiny('paste','导入请求','upload')}</div></div>
      <div class="url-row"><select aria-label="HTTP 方法" class="mono" id="method">${options(choices(verbs),r.method||'GET')}</select><input id="url" aria-label="请求地址" class="mono" ${inputAttr(r.url)} placeholder="https://api.example.com/path" spellcheck="false" maxlength="16384"></div>
    </div>
    <div id="importWarnings" class="warning" hidden></div>
    ${authPanel(ctx,a.auth||{},trusted)}
    <details class="fold" id="networkOptions" ${[a.network?.proxy?.mode,a.network?.dns?.mode].some(m=>m&&m!=='inherit')?'open':''}>
      <summary>${icon('http',17)} 代理与 DNS <small data-route-label></small>${icon('down',16)}</summary>
      ${networkFields(ctx,a.network,'task',trusted)}
    </details>
    <details class="fold" id="headerFields" ${r.headers?.length?'open':''}><summary>${icon('list',17)} 请求头 <small id="headCount"></small>${icon('down',16)}</summary><div>${rowAdd('headers','请求头','添加请求头')}
      <p class="hint">认证头请用密钥引用，如 <code>Bearer {{secret.TOKEN}}</code>。可重复添加同名请求头。</p>
      <div class="chips" id="restorable"></div>
      <div class="chips" id="keyTokens"></div>
      <div class="chips">${tiny('addInlineSecret','添加密钥','key')}</div>
    </div></details>
    <div id="bodyField"><div class="field-head"><label for="body">请求正文 <small>可选</small></label>${tiny('pretty','格式化 JSON','script')}</div>
      <textarea id="body" rows="4" class="mono" placeholder="文本、表单或 JSON" spellcheck="false"></textarea></div>
    <div id="downloadFields" class="stack">
      <div class="cols skew">
        <label>保存文件名 <em id="fileRequired">*</em><input class="mono" id="saveAs" ${inputAttr(r.saveAs)} placeholder="report-{{date}}.csv"></label>
        ${number('maxMB','大小上限 (MiB)',r.maxMB||(a.output?.type==='archive'?128:64),1,4096)}
      </div>
      <div class="transfer-box" id="partOptions">
        <div class="field-head"><strong>${icon('layers',16)} 下载方式</strong>
          <select id="transferMode" aria-label="下载方式">${options({single:'单连接',parts:'分片下载'},r.connections>1?'parts':'single')}</select>
        </div>
        <div id="partFields">
          <div class="cols three">
            ${number('fileConnections','单文件并发',r.connections>1?r.connections:4,2,16)}
            ${number('chunkMB','每片 (MiB)',r.chunkMB||4,1,128)}
            ${number('partRetries','单片重试',r.partRetries??2,0,5)}
          </div>
          <label class="range-choice">分片策略<select id="rangePolicy">${options({auto:'自动 · 不满足校验条件则单连接',strict:'严格 · 无法安全分片则失败',range:'优先分片 · 允许缺少版本标记'},r.rangePolicy||'auto')}</select></label>
          <p class="hint" id="partHint"></p>
          <p class="warning" id="rangeWarning" hidden>缺少强 ETag 和预期摘要时，各分片可能来自不同版本。动态生成的文件建议使用单连接。</p>
          <div class="resume-field">${tick('resume','断点续传 · 取消或重启后保留已完成分片',r.resume)}
            <p class="hint">需填写预期 SHA-256。缓存中的分片按原始字节存储，下次运行逐片复核，可在任务菜单清除。</p></div>
          <p class="hint">分片需无正文 GET，文件大于一片且服务端支持 Range。自动和严格模式还需强 ETag 或预期 SHA-256。</p>
        </div>
        <p id="singleHint" class="hint">一次请求获取文件。一次性链接、动态生成的文件建议保持单连接。</p>
      </div>
      <label>SHA-256 <small id="sumHint">可选</small><input class="mono" id="sha256" ${inputAttr(r.sha256)} maxlength="64" placeholder="预期的 64 位十六进制校验值"></label>
      <div class="cols">
        <label>最小字节数 <small>可选</small><input id="minBytes" type="number" min="0" max="4294967296" placeholder="0" ${inputAttr(r.minBytes)}></label>
        <label>预期媒体类型 <small>可选</small><input class="mono" id="mediaType" maxlength="128" placeholder="application/octet-stream" ${inputAttr(r.mediaType)}></label>
      </div>
      <div id="oneFile">
        ${tick('replace','校验通过后允许替换同名文件',r.replace)}
        <p class="hint">保存到 <code>${esc(ctx.state.directory)}/downloads</code>。文件不会自动执行。</p>
      </div>
    </div>
    ${archivePanel(ctx,r)}${collectionPanel(a.processor,a.output)}
    <details class="fold" id="transportFields" ${a.identity||r.tls&&r.tls!=='standard'||r.preview||r.follow||r.contains?'open':''}>
      <summary>${icon('shield',17)} TLS、客户端证书与响应 ${icon('down',16)}</summary>
      <div class="stack">
        <div class="cols">
          <label>TLS 兼容配置<select id="tls">${options(tls,r.tls||'standard')}</select></label>
          <label id="expectField">成功状态码<input class="mono" id="expect" ${inputAttr(r.expect||'200-299')} placeholder="200-299,304"></label>
        </div>
        <p class="hint" data-tls-hint></p>
        ${identityFields(ctx,a.identity,trusted)}
        ${tick('follow','跟随同源重定向，最多 5 次',r.follow)}
        <div class="stack" id="httpFields">
          <label>响应包含 <small>可选</small><textarea id="contains" rows="1" placeholder="在响应前 2 MiB 中查找指定文本"></textarea></label>
          ${tick('preview','保存响应前 8 KiB 到运行详情（可能包含敏感信息）',r.preview)}
        </div>
      </div>
    </details>
  </section>`;
}
function authPanel(ctx,b,trusted){
  return `<div id="authPanel" class="auth-panel">
    <div class="cols">
      <label>认证方式<select id="authType">${options(authTypes,b.type||'none')}</select></label>
      <div id="authKey">
        <div class="field-head"><label for="authSecret"><span id="authKeyName">认证密钥</span> <em>*</em></label>${tiny('addAuthSecret','添加密钥','key')}</div>
        <select class="mono" id="authSecret"></select>
      </div>
      <p id="authHint" class="hint">可在下方添加请求头和密钥引用。</p>
      <label id="headerNameField">密钥头名称<input class="mono" id="authHeader" placeholder="X-Api-Key" maxlength="128" ${inputAttr(b.header)}></label>
    </div>
    <p class="hint" id="authAdvice" hidden></p>
    ${authFields(ctx,b,trusted)}
    ${signingPanel()}
  </div>`;
}

function archivePanel(ctx,o){
  return `<div id="archiveFields" class="stack">
    <label>保留策略<select id="retention">${options({all:'保留所有版本',recent:'仅保留最近若干份'},o.keep?'recent':'all')}</select></label>
    <div id="keepFields">
      ${number('archiveKeep','保留份数（2–1000）',o.keep||50,2,1000)}
      <p class="warning">新归档保存后将清理同一任务、来源、文件名和认证配置下超出数量的旧归档。请独立保留重要副本。</p>
    </div>
    <div class="result-block"><small>每次新建目录</small><code>${esc(ctx.state.directory)}/archives/任务ID/时间-运行ID/<span id="archiveName"></span></code></div>
    <p class="hint">随附 SHA-256 清单和本机回执，可在运行详情中复验。</p>
  </div>`;
}

function programPanel(ctx,p,kind,route){
  return `<section id="programPanel" class="stack">
    <div class="warning permission-hint" data-exec-hint>
      <span></span><button type="button" class="text-btn" data-act="permissions">调整权限 ${icon('chevron',14)}</button></div>
    <label id="commandPath">程序绝对路径 <em>*</em><input class="mono" id="path" placeholder="/usr/bin/printf" ${inputAttr(kind==='command'?p.path:'')}></label>
    <div id="scriptFields" class="stack">
      <label>解释器绝对路径 <em>*</em><input id="interpreter" class="mono" list="interpreters" ${inputAttr(kind==='script'&&p.path?p.path:'/bin/sh')}></label>
      <datalist id="interpreters"><option>/bin/sh</option><option>/bin/bash</option><option>/usr/bin/python3</option></datalist>
      <label>脚本内容 <em>*</em><textarea rows="7" class="mono code-area" id="script" placeholder="仅填写你信任的本机脚本" spellcheck="false"></textarea></label>
      <p class="hint">脚本代码不做模板替换。请在下方添加参数，通过 Shell 的 <code>"$1"</code> 或 Python 的 <code>sys.argv[1]</code> 使用。</p>
    </div>
    <div>${rowAdd('args','程序参数','添加参数')}<p class="hint">每行传递一个独立参数，支持 <code>{{name}}</code>。不要给参数额外加引号。</p></div>
    <label>工作目录 <small>可选</small><input class="mono" id="dir" placeholder="默认 /" ${inputAttr(p.dir)}></label>
    <label>标准输入 <small>可选</small><textarea rows="2" class="mono" id="stdin" placeholder="可使用参数和密钥引用"></textarea></label>
    ${tick('logOutput','保存标准输出和错误输出，合计最多 8 KiB',p.logOutput)}
    ${tick('passNetwork','为程序设置任务网络 · HTTP 代理环境变量',route)}
    <div id="programRoute" class="stack" ${route?'':'hidden'}>
      <p class="hint">对支持 HTTP_PROXY、HTTPS_PROXY 或 ALL_PROXY 的程序生效。使用代理或 DoH 时会提供本次运行专用的临时回环地址，程序还需支持代理认证。直连并使用系统 DNS 时设置 NO_PROXY 为 *。</p>
      <p class="warning">程序可以自行联网或忽略代理变量。这里无法强制隔离其流量，不会修改系统网络设置。</p>
    </div>
  </section>`;
}
function triggerPanel(t){
  const unit=[86400,3600,60,1].find(v=>(t.every||3600)%v===0);
  const days=t.days||[1,2,3,4,5];
  return `<section class="editor-panel stack" data-panel="trigger" hidden>
    <div><h3>触发方式</h3>
      <div class="mode-grid">${Object.entries(triggers).map(([k,name],i)=>`<button type="button" data-mode="${k}">${icon(['play','calendar','repeat','clock','history','script','event'][i],17)}${name}</button>`).join('')}</div>
    </div>
    <p class="note" id="manualHint">仅在列表中确认运行或通过本机管理接口触发，不会自动执行。</p>
    <label id="onceFields">执行时间 <em>*</em><input type="datetime-local" step="1" id="at" ${inputAttr(browserTime(t.at))}><small>按浏览器本地时区 ${esc(zone)} 选择，只触发一次。</small></label>
    <div id="intervalFields" class="cols">${number('everyAmount','每隔',(t.every||3600)/unit,1,31536000)}<label>单位<select id="everyUnit">${options({1:'秒',60:'分钟',3600:'小时',86400:'天'},unit)}</select></label></div>
    <div id="weekFields"><h3>选择星期</h3><div class="weekdays">${[1,2,3,4,5,6,0].map(d=>`<label><input type="checkbox" value="${d}" ${check(days.includes(d))}><span>周${week[d]}</span></label>`).join('')}</div></div>
    <label id="clockFields">执行时间<input id="timeOfDay" type="time" ${inputAttr(t.clock||'09:00')}></label>
    <div id="cronFields"><label>Cron 表达式<input class="mono" id="cron" ${inputAttr(t.cron||'0 9 * * 1-5')} placeholder="0 9 * * 1-5"></label>
      <p class="hint">分　时　日　月　星期（0 和 7 均为周日）</p>
      <div class="chips">${[['*/15 * * * *','每 15 分钟'],['0 9 * * 1-5','工作日 09:00'],['0 0 1 * *','每月 1 日']].map(([v,n])=>`<button type="button" data-cron="${v}" class="chip">${n}</button>`).join('')}</div>
    </div>
    <label id="listenFields">订阅事件名称 <em>*</em><input class="mono" id="listen" ${inputAttr(t.event)} placeholder="report.ready" maxlength="64"><small>收到同名事件时执行。可在操作参数中使用 {{event_data}}。</small></label>
    <label id="zoneFields">计划时区<input id="zone" list="zones" ${inputAttr(t.zone||zone)} placeholder="Asia/Shanghai"><datalist id="zones">${[...new Set([zone,...zones])].map(z=>`<option>${esc(z)}</option>`).join('')}</datalist><small>接受 IANA 时区名。Local 使用运行程序的系统时区。</small></label>
    <section id="previewBox"><h3>${icon('calendar',17)} 接下来将执行</h3><div id="timePreview"></div><small>基于当前时间预览，停机期间错过的计划最多补交一次。</small></section>
  </section>`;
}
function policyPanel(p){
  return `<section class="editor-panel stack" data-panel="policy" hidden>
    <div>${rowAdd('params','任务参数','添加参数')}
      <p class="hint">参数以字母或下划线开头，手动执行时可临时覆盖。普通参数按明文保存，凭据请使用密钥管理。</p>
      <div id="paramTokens" class="chips"></div>
    </div>
    <div class="note column"><strong>变量引用</strong><p>使用 <code>{{name}}</code> 插入原值，<code>{{url:name}}</code> 编码查询，<code>{{path:name}}</code> 编码路径，<code>{{json:name}}</code> 生成带引号的 JSON 字符串。点击下方变量可复制。</p>
      <div class="chips">${chips(templates)}</div>
    </div>
    <hr>
    <h3>执行策略</h3><div class="cols three">
      ${number('timeout','超时（秒）',p.timeout||60,1,86400)}
      ${number('retries','失败重试次数',p.retries||0,0,5)}
      ${number('backoff','初次退避（秒）',p.backoff||3,1,3600)}
    </div>
    <p class="hint">每次尝试单独计时，重试间隔逐次加倍，最长 1 小时。会产生重复副作用的操作请保持 0 次重试。</p>
    <hr>
    <h3>后续事件 <small>可选</small></h3>
    <div class="cols">
      <label>成功后发送<input id="successEvent" ${inputAttr(p.successEvent)} maxlength="64" placeholder="job.done"></label>
      <label>失败后发送<input id="failureEvent" ${inputAttr(p.failureEvent)} maxlength="64" placeholder="job.failed"></label>
    </div>
    <p id="subscriptionEventHint" class="hint">仅有新内容时发送一次成功事件。订阅使用密钥时只可发送数量或运行 ID。首条缺少指定链接或附件时不发对应事件。</p>
    <div id="handoffFields" class="stack">
      <label>传给成功事件的数据<select id="successData"></select></label>
      <label id="pointerField">JSON Pointer<input id="jsonPointer" class="mono" maxlength="512" placeholder="/data/items/0/id" ${inputAttr(p.jsonPointer)}>
        <small>选择非敏感的单个字符串、数字或布尔值。仅允许未引用密钥的 HTTP 请求，响应最多 2 MiB。字段不存在时本次任务失败。</small></label>
      <div id="changeField">${tick('onlyOnChange','仅变化时发送',p.onlyOnChange)}
        <p class="hint">首次发送，之后只发送与上次已提交的值不同的数据。重启或调整时间保留比较记录，修改请求、参数或传递字段后重置。</p>
      </div>
      <p class="hint">下游任务订阅同名事件，并使用 <code>{{event_data}}</code> 接收结果。来自远程服务的内容需要按不可信数据处理。</p>
    </div>
    <p class="hint">默认传递本次运行 ID。失败事件始终传递运行 ID。取消不发出后续事件。每条事件链最多 8 层、64 个任务。</p>
  </section>`;
}

export const copyName=name=>Array.from(name).slice(0,95).join('').trimEnd()+' · 副本';

// Inline bindings can survive a destination change even when credential
// selectors were cleared. Never display any header values or query string.
function inlineKeys(action){
  const r=action?.request,p=action?.program;
  const values=r?[r.body,...(r.headers||[]).map(h=>h.value)]:[p?.stdin];
  const names=new Set();
  for(const raw of values){
    for(const m of (raw||'').matchAll(/\{\{(?:(?:json|url|path):)?secret\.([A-Za-z_][A-Za-z0-9_]{0,47})\}\}/g))names.add(m[1]);
  }
  return [...names].sort();
}
function bindingNotice(spec,action){
  const names=inlineKeys(action);
  if(!names.length)return '';
  const r=action.request,p=action.program,old=spec.id&&spec.action;
  const same=old&&(r?r.url===old.request?.url&&r.method===old.request.method:
    p?.path===old.program?.path&&p.script===(old.program.script||'')&&p.dir===(old.program.dir||'')&&
    JSON.stringify(p.args)===JSON.stringify(old.program.args||[]));
  if(same){
    const before=new Set(inlineKeys(old));
    if(names.every(name=>before.has(name)))return '';
  }
  const keys=names.join('、');
  if(r){
    let origin;
    try{origin=new URL(r.url).origin}catch{throw new Error('请检查请求地址')}
    return '请求头或正文引用了密钥「'+keys+'」。运行时将把这些值发送到 '+origin+'，请核对接收方和请求路径。';
  }
  return '标准输入引用了密钥「'+keys+'」。运行时将交给本机程序 '+p.path+'，请核对程序、脚本和参数。';
}

export function editor(ctx,input=null,kind='http',imported=null) {
  const d=$('#modal');
  const spec=input||{};
  const a=spec.action||{},t=spec.trigger||{},p=spec.policy||{};
  const r={...a.request,...a.output},prog=a.program||{};
  let destination=a.output?.type||({download:'file',subscription:'inbox'}[kind]||'response');
  kind=a.type||(Object.hasOwn(actions,kind)?kind:'http');
  let mode=t.type||'manual', submitting=false, previewTimer=0, seq=0;
  const top=`<nav class="editor-tabs tabs" aria-label="任务配置">
    <button type="button" data-tab="action">${icon('layers',16)}执行内容</button>
    <button type="button" data-tab="trigger">${icon('clock',16)}触发计划</button>
    <button type="button" data-tab="policy">${icon('sliders',16)}参数与策略</button>
    <button type="button" data-tab="notify">${icon('send',16)}推送通知</button>
  </nav>`;
  const content=`<form id="editor" class="modal-body" autocomplete="off" novalidate>
    <section class="editor-panel stack" data-panel="action">
      ${spec.imported?'<div class="warning">导入的定义可能包含本机代码、目标地址和密钥引用。请逐项核对可信来源后再运行。</div>':''}
      <div class="cols skew">
        <label>任务名称 <em>*</em><input id="taskName" maxlength="100" placeholder="给任务起个名字" ${inputAttr(spec.name)}></label>
        <label>说明 <small>可选</small><textarea id="notes" rows="1" maxlength="4096" placeholder="用途或备注"></textarea></label>
      </div>
      <div><h3>操作类型</h3>
      <div class="kind-grid">${Object.entries(actions).map(([k,label])=>`<button type="button" data-kind="${k}">${icon(k,19)}${label}</button>`).join('')}</div></div>
      ${requestPanel(ctx,r,a,Boolean(spec.id))}${programPanel(ctx,prog,kind,Boolean(a.program&&a.network))}
      <section id="emitPanel" class="stack">
        <label>发出事件名称 <em>*</em><input class="mono" id="emitName" maxlength="64" placeholder="report.ready" ${inputAttr(a.event?.name)}></label>
        <label>事件数据 <small>可选</small><textarea rows="6" id="emitData" class="mono" placeholder="文本或 JSON，可引用参数"></textarea></label>
        <div class="note">仅发送给已启用、订阅同名事件的本机任务。事件内容作为数据传递，不应包含密钥。</div>
      </section>
      <button type="button" class="next-panel" data-next="trigger">${icon('clock',18)}<strong>触发计划</strong><span id="modeCaption"></span>${icon('chevron',16)}</button>
    </section>
    ${triggerPanel(t)}${policyPanel(p)}
    <section class="editor-panel" data-panel="notify">${noticePanel(ctx,spec.notify)}</section>
  </form>
  <p class="editor-error error" role="alert" id="editorError"></p>`;
  const foot=`<div class="grow"><label class="check" id="autoControl"><input type="checkbox" id="enabled" ${check(spec.enabled)}>自动执行</label>
    <button type="button" data-next="trigger" id="manualLink" class="text-btn">${icon('clock',16)} 仅手动执行</button></div>
    <button type="button" class="btn" id="inspectTask">预检</button>${cancelBtn}<button class="btn primary" form="editor" id="saveTask">保存任务</button>`;
  modal(d,spec.id?'编辑任务':'新建任务',top+content,foot,'drawer');
  $('.modal-head .dialog-close',d).insertAdjacentHTML('beforebegin',`<span class="draft-status" data-unsaved role="status" hidden>未保存</span><span class="grow"></span>
    <button type="button" class="permission-shortcut" data-act="permissions" title="在这里调整实例权限，草稿将保留">${icon('shield',16)}运行权限</button>`);
  syncPermissionHints(ctx.state.capabilities,d);
  const form=$('#editor'), value=id=>fieldText($('#'+id,form)), yes=id=>$('#'+id,form).checked;
  for(const [id,raw] of Object.entries({notes:spec.notes,body:r.body,contains:r.contains,
    script:prog.script,stdin:prog.stdin,emitData:a.event?.data,
    exchangeBody:a.auth?.exchange?.body||'{{secret}}',jwtClaims:a.auth?.jwt?.claims})){
    setFieldText($('#'+id,form),raw);
  }
  const initialAt=value('at');
  if((spec.id||spec.imported)&&!t.zone)$('#zone',form).value='Local';
  const save=$('#saveTask');
  const error=$('#editorError');
  const feedback=msg=>{error.textContent=msg};
  const modeCaption=$('#modeCaption');
  function tab(id){
    $$('[data-tab]',d).forEach(btn=>{
      btn.classList.toggle('selected',btn.dataset.tab===id);
      btn.setAttribute('aria-pressed',String(btn.dataset.tab===id));
    });
    $$('[data-panel]',form).forEach(panel=>panel.hidden=panel.dataset.panel!==id);
    form.scrollTop=0;
    if(id==='trigger') preview();
    if(id==='policy') updateParams();
  }
  function visible(id,show){$('#'+id,d).hidden=!show}
  function updateParts(){
    const multi=value('transferMode')==='parts';
    visible('partFields',multi);
    visible('singleHint',!multi);
    visible('rangeWarning',multi&&value('rangePolicy')==='range');
    $('#sumHint').textContent=multi&&yes('resume')?'断点续传必填':'可选';
    const note=$('#partHint');
    const invalid=value('method')!=='GET'||Boolean(value('body'));
    note.className=invalid?'error':'hint';
    const limit=ctx.state.limits.connections,requested=Number(value('fileConnections'));
    note.textContent=invalid?'分片需要 GET 且正文为空，请修改请求或选择单连接。':
      `全部下载共享 ${limit} 条连接，本文件最多同时使用 ${Math.max(0,Math.min(limit,requested,16))} 条。可在「实例设置」调整。`;
  }
  function authKeys(selected=''){
    const names=ctx.state.secrets;
    const keys=Array.from(new Set([selected,...names].filter(Boolean)));
    const keySelect=$('#authSecret');
    keySelect.replaceChildren(new Option('请选择已授权的密钥',''),...keys.map(k=>new Option(names.includes(k)?k:k+'（待添加）',k)));
    keySelect.value=selected;
  }
  const signing=mountSigning(ctx,form,a.auth?.signing,()=>{
    authKeys();$('#enabled').checked=false;form.dispatchEvent(new Event('draftchange',{bubbles:true}));
    updateNetwork();feedback('');toast('已切换签名规则，需重新选择密钥。自动执行已关闭。');
  });
  const network=()=>kind==='http';
  const file=()=>network()&&['file','archive'].includes(destination);
  const subscription=()=>network()&&destination==='inbox';
  const comparable=field=>['json','http_status'].includes(field)||(file()&&field==='sha256');
  function handoff(reset=false){
    const data=$('#successData');
    if(reset){
      const selected=data.value||p.successData||'run_id';
      const fields={run_id:'运行 ID'};
      if(file())Object.assign(fields,{file:'相对文件路径',sha256:'文件 SHA-256'});
      if(network()&&!subscription())fields.http_status='HTTP 状态码';
      if(network()&&destination==='response'&&value('authType')==='none'&&!yes('mtls'))fields.json='指定 JSON 响应字段';
      if(subscription()){
        fields.count='本批新增数量';
        if(value('authType')==='none'&&!yes('mtls'))Object.assign(fields,{first_title:'首条新内容的标题',first_link:'首条新内容的链接',first_attachment:'首条新内容的附件地址',items:'本批新条目 · JSON（最多 16 KiB）'});
      }
      data.innerHTML=options(fields,selected);
    }
    visible('subscriptionEventHint',subscription());
    visible('handoffFields',Boolean(value('successEvent').trim()));
    visible('pointerField',data.value==='json');
    visible('changeField',comparable(data.value));
  }
  function countHeads(){
    const count=$$('#headers .pair-key',form).filter(el=>el.value.trim()).length;
    $('#headCount').textContent=count?String(count)+' 项':'可选';
  }
  function updateNetwork(){
    const auth=value('authType');
    $$('[data-output]',form).forEach(el=>el.setAttribute('aria-pressed',String(el.dataset.output===destination)));
    visible('authKey',auth!=='none');
    visible('authHint',auth==='none');
    visible('headerNameField',auth==='header');
    visible('sigPanel',auth==='hmac');
    signing.update();
    refreshCredentials(form);
    visible('expectField',!subscription());
    visible('bodyField',!subscription());
    const method=$('#method',form);
    if(subscription())method.value='GET';
    method.disabled=subscription();
    $('#url',form).placeholder=subscription()?'https://example.invalid/feed':'https://api.example.invalid/path';
    $('#saveAs').placeholder=destination==='archive'?'payload.bin':'report-{{date}}.csv';
    $('#archiveName').textContent=value('saveAs').trim()||'payload.bin';
    visible('fileRequired',destination==='file');
    visible('httpFields',destination==='response');
    visible('downloadFields',file());
    visible('oneFile',destination==='file');
    visible('archiveFields',destination==='archive');
    visible('collectionFields',destination==='inbox');
    visible('keepFields',value('retention')==='recent');
    visible('mappingFields',value('processor')==='json-list');
    visible('firstField',value('initialSync')!=='baseline');
    countHeads();updateParts();handoff(true);
  }
  function changeKind(type) {
    kind=type;
    $$('[data-kind]',form).forEach(el=>el.setAttribute('aria-pressed',String(el.dataset.kind===kind)));
    visible('requestPanel',network());
    const local=['script','command'].includes(kind);
    visible('programPanel',local);
    const panel=$('#networkOptions',form);
    if(local)$('#programRoute',form).append(panel);
    else $('#authPanel',form).after(panel);
    visible('programRoute',yes('passNetwork'));
    visible('commandPath',kind==='command');
    visible('scriptFields',kind==='script');
    visible('emitPanel',kind==='event');
    updateNetwork();
  }
  function changeMode(type){
    mode=type;
    $$('[data-mode]',form).forEach(el=>el.setAttribute('aria-pressed',String(el.dataset.mode===mode)));
    visible('manualHint',mode==='manual');
    visible('manualLink',mode==='manual');
    visible('autoControl',mode!=='manual');
    visible('onceFields',mode==='once');
    visible('intervalFields',mode==='interval');
    visible('weekFields',mode==='weekly');
    visible('clockFields',['daily','weekly'].includes(mode));
    visible('cronFields',mode==='cron');
    visible('listenFields',mode==='event');
    visible('zoneFields',mode!=='once');
    visible('previewBox',!['manual','event'].includes(mode));
    modeCaption.textContent=triggers[mode];
    if(mode==='manual')$('#enabled').checked=false;
    preview();
  }
  function getTrigger(){
    const trigger={type:mode,zone:value('zone').trim()||'Local'};
    if(!t.zone&&trigger.zone==='Local'&&(spec.id||spec.imported))delete trigger.zone;
    if(mode==='once'){
      if(t.at&&value('at')===initialAt){
        // Preserve the original offset, fractional seconds and DST fold.
        trigger.at=t.at;
        trigger.zone=t.zone;
      }else{
        const raw=value('at'), dt=new Date(raw);
        if(!raw||Number.isNaN(dt.getTime()))throw new Error('请选择一次性执行时间');
        if(browserTime(dt)!==(raw.length===16?raw+':00':raw))throw new Error('本地时区不存在这个时间，请检查夏令时或选择其他时刻');
        trigger.at=dt.toISOString();trigger.zone=zone;
      }
    }
    if(mode==='interval')trigger.every=Number(value('everyAmount'))*Number(value('everyUnit'));
    if(mode==='weekly')trigger.days=$$('#weekFields input:checked').map(el=>Number(el.value));
    if(['daily','weekly'].includes(mode))trigger.clock=value('timeOfDay');
    if(mode==='cron')trigger.cron=value('cron').trim();
    if(mode==='event')trigger.event=value('listen').trim();
    return trigger;
  }
  function preview(){
    clearTimeout(previewTimer);
    const req=++seq;
    if(mode==='manual'||mode==='event')return;
    const box=$('#timePreview',form);
    box.textContent='正在计算…';
    previewTimer=setTimeout(async()=>{
      if(!form.isConnected)return;
      try{
        const dates=await ctx.api('/preview','POST',getTrigger());
        if(req!==seq || !form.isConnected)return;
        const tz=mode==='once'?zone:value('zone').trim();
        box.innerHTML=dates.map((item,i)=>{
          const date=tz && tz!=='Local'?new Date(item).toLocaleString('zh-CN',{timeZone:tz,weekday:'short',year:'numeric',month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',second:'2-digit',hour12:false}):item.replace('T',' ');
          return `<div><small>${i+1}</small><span>${esc(date)}</span></div>`;
        }).join('');
      }catch(err){
        if(req===seq)box.innerHTML=`<p class="error">${esc(err.message)}</p>`;
      }
    },260);
  }
  function updateParams(){
    $('#paramTokens',form).innerHTML=chips(pairs($('#params',form),false).map(v=>'{{'+v.name+'}}'));
  }
  function fillRequest(draft) {
    const req=draft.request;
    if(subscription()&&(req.method!=='GET'||req.body))destination='response';
    if(file()&&req.method==='HEAD')destination='response';
    const removedConditions=[];
    const headers=(req.headers||[]).filter(h=>{
      if(!['archive','inbox'].includes(destination)||!managedCondition.test(h.name))return true;
      removedConditions.push(h.name);
      return false;
    });
    $('#authType').value='none';signing.reset();
    $('#mtls').checked=false;clearCredentials(true);
    $('#headerFields').open=!!(headers.length||draft.removed?.length);
    $('#url').value=req.url;
    $('#method').value=req.method;
    setFieldText($('#body'),req.body);updateParts();
    $('#headers').replaceChildren();
    headers.forEach(h=>row($('#headers'),h.name,h.value));
    $('#importWarnings').hidden=!(draft.warnings?.length||draft.removed?.length||removedConditions.length);
    $('#importWarnings').textContent=[...(draft.warnings||[]),...(removedConditions.length?['该处理方式自动管理范围与条件请求，已忽略 '+removedConditions.join('、')]:[]),...(draft.removed?.length?['已移除 '+draft.removed.join('、')]:[])].join('。');
    updateNetwork();
    const removed=$('#restorable');
    removed.replaceChildren();
    (draft.removed||[]).forEach(name=>{
      const button=document.createElement('button');
      button.type='button';button.className='chip';button.textContent='+ 补填 '+name;
      button.onclick=()=>{
        const line=row($('#headers'),name,'');
        const input=$('.pair-val',line);
        input.placeholder='{{secret.KEY}}';input.focus();button.remove();
      };
      removed.append(button);
    });
  }
  function serialize(checking=false) {
    const name=value('taskName').trim()||(checking?'预检草稿':'');
    if(!name){tab('action');$('#taskName').focus();throw new Error('请填写任务名称')}
    const action={type:kind};
    if(network()){
      if(!value('url').trim()){tab('action');$('#url').focus();throw new Error('请填写 HTTP 请求地址')}
      const auth=value('authType');
      const req=action.request={
        url:value('url').trim(),method:value('method'),headers:pairs($('#headers')),
        body:subscription()?'':value('body'),tls:value('tls'),
        expect:subscription()?'200':value('expect').trim(),follow:allowsFollow(auth)&&yes('follow')
      };
      if(auth!=='none'){
        if(!value('authSecret')){tab('action');$('#authSecret').focus();throw new Error('请核对目标地址并选择认证密钥')}
        action.auth={type:auth,secretRef:'{{secret.'+value('authSecret')+'}}'};
        if(auth==='header')action.auth.header=value('authHeader').trim();
        if(auth==='hmac')action.auth.signing=signing.get();
      }
      try{extraAuth(action,form)}catch(e){tab('action');throw e}
      if(file()){
        const saveAs=value('saveAs').trim();
        if(destination==='file'&&!saveAs){tab('action');$('#saveAs').focus();throw new Error('请填写下载文件名')}
        const output=action.output={type:destination,saveAs,maxMB:Number(value('maxMB')),sha256:value('sha256').trim(),
          minBytes:Number(value('minBytes')),mediaType:value('mediaType').trim(),connections:1};
        if(destination==='file')output.replace=yes('replace');
        else output.keep=value('retention')==='recent'?Number(value('archiveKeep')):0;
        if(value('transferMode')==='parts'){
          if(req.method!=='GET'||req.body){tab('action');$('#transferMode').focus();throw new Error('分片需要无正文的 GET 请求')}
          Object.assign(output,{connections:Number(value('fileConnections')),chunkMB:Number(value('chunkMB')),partRetries:Number(value('partRetries')),resume:yes('resume'),rangePolicy:value('rangePolicy')});
          if(output.resume&&!/^[a-f0-9]{64}$/i.test(output.sha256)){tab('action');$('#sha256').focus();throw new Error('断点续传需要可信来源提供的 64 位预期 SHA-256')}
        }
      }else if(subscription()){
        Object.assign(action,getCollection(value));
      }else{
        action.output={type:'response'};
        Object.assign(req,{contains:value('contains'),preview:auth==='none'&&!action.identity&&yes('preview')});
      }
    }else if(kind==='event')action.event={name:value('emitName').trim(),data:value('emitData')};
    else action.program={
      path:value(kind==='script'?'interpreter':'path').trim(),script:kind==='script'?value('script'):'',
      args:$$('#args .pair-val').map(fieldText),dir:value('dir').trim(),stdin:value('stdin'),logOutput:yes('logOutput')
    };
    if(network()||(action.program&&yes('passNetwork'))){
      try{
        const net=readNetwork(form);
        if(action.program||net.proxy.mode!=='inherit'||net.dns.mode!=='inherit')action.network=net;
      }catch(e){tab('action');$('#networkOptions').open=true;throw e}
    }
    let trigger;
    try{trigger=getTrigger()}catch(e){tab('trigger');throw e}
    const enabled=mode!=='manual' && $('#enabled').checked;
    const params=Object.create(null);
    for(const pair of pairs($('#params'))){
      if(Object.hasOwn(params,pair.name)){tab('policy');throw new Error('任务参数名不能重复')}
      params[pair.name]=pair.value;
    }
    const policy={timeout:Number(value('timeout')),retries:Number(value('retries')),backoff:Number(value('backoff')),
      successEvent:value('successEvent').trim(),failureEvent:value('failureEvent').trim()};
    if(policy.successEvent && value('successData')!=='run_id'){
      policy.successData=value('successData');
      if(comparable(policy.successData)&&yes('onlyOnChange'))policy.onlyOnChange=true;
      if(policy.successData==='json'){
        policy.jsonPointer=value('jsonPointer');
        if(!policy.jsonPointer.startsWith('/')){tab('policy');$('#jsonPointer').focus();throw new Error('请填写以 / 开头的 JSON Pointer')}
      }
    }
    const required=['timeout','retries','backoff'];
    if(file()){
      required.push('maxMB','minBytes');
      if(destination==='archive'&&value('retention')==='recent')required.push('archiveKeep');
      if(value('transferMode')==='parts')required.push('fileConnections','chunkMB','partRetries');
    }
    if(action.auth?.type==='jwt')required.push('jwtTTL');
    if(subscription()&&value('initialSync')!=='baseline')required.push('firstLimit');
    if(mode==='interval')required.push('everyAmount');
    for(const id of required){
      const input=$('#'+id);
      if(!input.checkValidity()){
        tab(input.closest('[data-panel]').dataset.panel);input.focus();
        throw new Error(input.closest('label').textContent+'需为 '+input.min+' 至 '+input.max+' 的整数');
      }
    }
    let notify;
    try{notify=readNotice(form)}catch(e){tab('notify');throw e}
    return {name,notes:value('notes'),action,trigger,enabled,params,policy,notify};
  }
  $('#inspectTask').onclick=()=>guarded($('#inspectTask'),async()=>{
    feedback('');
    try{
      const data=serialize(true);
      const checked=await ctx.api('/check','POST',data);
      if(!form.isConnected||!d.open||$('dialog[open]:not(#modal)'))return;
      const details=inspection(ctx,data,checked);
      const dates=(checked.dates||[]).map(v=>v.replace('T',' ')).join('\n');
      modal($('#overlay'),'任务预检',`<div class="modal-body stack">
        <div class="note">仅按当前时间和默认参数展开。没有执行任务、连接目标或读取密钥值。ID 和事件数据使用示例值。</div>
        <div class="review-content">${details}</div>
        ${dates?`<div><h3>计划预览（含时区偏移）</h3><pre class="console">${esc(dates)}</pre></div>`:''}
        <p>${esc(triggers[data.trigger.type])} · ${data.enabled?'自动执行开启':'自动执行关闭'} · 每次超时 ${data.policy.timeout} 秒 · 重试 ${data.policy.retries} 次</p>
      </div>`,'<button type="button" class="btn primary" data-dismiss>返回编辑</button>','medium');
    }catch(err){feedback(err.message)}
  });
  async function submit() {
    if(submitting) return;
    submitting=true;save.setAttribute('aria-disabled','true');feedback('');
    let release;
    try{
      const data=serialize();
      const binding=bindingNotice(spec,data.action);
      if(binding&&!data.enabled&&!await ask('核对密钥接收方',binding+'保存草稿不会运行任务。','核对并保存'))return;
      const out=data.action.output;
      if(out?.keep&&(!spec.id||out.keep!==a.output?.keep||data.action.request.url!==a.request?.url||data.action.auth?.secretRef!==a.auth?.secretRef||out.saveAs!==a.output?.saveAs||!sameRule(data.action.auth?.signing,a.auth?.signing))&&!await ask('确认历史清理范围',`此任务下次成功后将仅保留最近 ${out.keep} 份归档。仅清理同一任务、来源、文件名和认证配置的历史。请另行保留重要副本。`,'确认保留策略',true))return;
      if(data.enabled && !await ask('保存并启用自动执行',`${binding}请确认「${data.name}」的执行内容、触发计划及重试规则均符合预期。启用后，到达触发条件时会自动执行。`,'保存并启用'))return;
      if(!d.open||!form.isConnected)return;
      release=saving(save);
      let copied=false;
      if(spec.id){
        try{
          await ctx.api('/tasks/'+spec.id,'PUT',{revision:spec.revision,spec:data});
        }catch(err){
          if(![404,409].includes(err.status)||!d.open||!form.isConnected)throw err;
          const reason=err.status===404?'原任务已删除。':'另一个页面已修改原任务。';
          feedback(reason+'当前编辑内容仍在这里。');
          if(!await ask('无法覆盖原任务',reason+'可以把这里的内容另存为停用的副本。取消后可继续编辑。','另存为停用副本'))return;
          if(!d.open||!form.isConnected)return;
          const name=copyName(data.name);
          await ctx.api('/tasks','POST',{...data,name,enabled:false});
          copied=true;
        }
      }else await ctx.api('/tasks','POST',data);
      if(!d.open||!form.isConnected)return;
      d.close();
      toast(copied?'已另存为停用副本':data.enabled?'任务已保存并启用':'任务已保存');
      if(!spec.id||copied)ctx.showNew();
      await ctx.refresh();
    }catch(err){feedback(err.message)}
    finally{release?.();submitting=false;save.removeAttribute('aria-disabled')}
  }
  const shortcut=ev=>{
    if((ev.ctrlKey||ev.metaKey)&&ev.key.toLowerCase()==='s'&&!ev.isComposing){
      ev.preventDefault();
      if(!ev.repeat)submit();
    }
  };
  d.addEventListener('keydown',shortcut);
  d.addEventListener('close',()=>{
    clearTimeout(previewTimer);
    d.removeEventListener('keydown',shortcut);
  },{once:true});
  $$('[data-tab]',d).forEach(el=>el.onclick=()=>tab(el.dataset.tab));
  $$('[data-next]',d).forEach(el=>el.onclick=()=>tab(el.dataset.next));
  $$('[data-kind]',form).forEach(el=>el.onclick=()=>{changeKind(el.dataset.kind)});
  $$('[data-output]',form).forEach(el=>el.onclick=()=>{
    destination=el.dataset.output;updateNetwork();
  });
  $('#previewItems').onclick=()=>previewItems(ctx,value);
  $$('[data-mode]',form).forEach(el=>el.onclick=()=>{changeMode(el.dataset.mode)});
  $$('[data-cron]',form).forEach(el=>el.onclick=()=>{$('#cron').value=el.dataset.cron;preview()});
  function clearCredentials(clearIdentity=false){
    authKeys();
    for(const id of ['refreshKey','awsAccess','awsSession'])$('#'+id,form).value='';
    if(clearIdentity)for(const id of ['certKey','privateKey'])$('#'+id,form).value='';
  }
  form.addEventListener('input',ev=>{
    feedback('');
    if(ev.target.closest('[data-panel="trigger"]'))preview();
    if(ev.target.closest('#params'))updateParams();
    if(ev.target.matches('#transferMode,#fileConnections,#method,#body,#resume,#rangePolicy'))updateParts();
    if(ev.target.matches('#successEvent,#successData'))handoff();
    if(ev.target.closest('#headers'))countHeads();
    if(ev.target.matches('#authType,#url')){
      const changedURL=ev.target.id==='url';
      if(changedURL&&['authSecret','refreshKey','awsAccess','awsSession','certKey','privateKey'].some(id=>value(id)))toast('请求地址已变更，请核对接收方并重新选择认证密钥');
      clearCredentials(changedURL);
    }
    if(ev.target.matches('#tokenEndpoint,#grant,#clientAuth')){
      if(value('authSecret')||value('refreshKey'))toast('令牌设置已变更，请重新选择密钥');
      authKeys();$('#refreshKey',form).value='';
    }
    if(ev.target.matches('#authType,#processor,#initialSync,#retention,#grant,#clientAuth,#mtls'))updateNetwork();
    if(ev.target.matches('#tokenPlacement,#tokenHeader,#tokenPrefix'))refreshCredentials(form);
    if(ev.target.id==='passNetwork'){
      visible('programRoute',yes('passNetwork'));
      if(yes('passNetwork'))$('#networkOptions').open=true;
    }
    if(ev.target.id==='saveAs')$('#archiveName').textContent=value('saveAs').trim()||'payload.bin';
  });
  form.addEventListener('click',ev=>{
    const el=ev.target.closest('[data-copy]');
    if(el)copyText(el.dataset.copy);
  });
  for(const name of ['args','params','headers']){
    $('#add'+name).onclick=()=>{row($('#'+name),'','',name,true)};
  }
  (r.headers||[]).forEach(h=>row($('#headers'),h.name,h.value));
  if(!r.headers?.length)row($('#headers'));
  (prog.args||[]).forEach(arg=>row($('#args'),'',arg,'args'));
  Object.entries(spec.params||{}).forEach(([key,val])=>row($('#params'),key,val,'params'));
  if(!Object.keys(spec.params||{}).length)row($('#params'),'','','params');
  function keyTokens(){
    $('#keyTokens',form).innerHTML=chips(ctx.state.secrets.map(k=>'{{secret.'+k+'}}'));
  }
  keyTokens();
  mountNetwork(ctx,form);
  mountNotice(ctx,form,()=>{refreshKeys(ctx,form);keyTokens();authKeys(value('authSecret'))},spec.notify);
  mountVault(ctx,form,()=>{keyTokens();authKeys(value('authSecret'))});
  // Only an existing task may preselect a credential. New and imported
  // destinations must be paired with an authorized key by the operator.
  authKeys(spec.id && a.auth ? a.auth.secretRef.slice(9,-2) : '');
  $('#addAuthSecret').onclick=()=>ctx.newSecret(key=>{
    if(!form.isConnected)return;
    refreshKeys(ctx,form);keyTokens();authKeys(key);form.dispatchEvent(new Event('draftchange',{bubbles:true}));
  });
  $('#addInlineSecret').onclick=()=>ctx.newSecret(()=>{
    if(form.isConnected){refreshKeys(ctx,form);keyTokens();authKeys(value('authSecret'))}
  });
  $('#query').onclick=()=>queryEditor($('#url'));
  $('#paste').onclick=()=>capture(ctx,draft=>{fillRequest(draft);form.dispatchEvent(new Event('draftchange',{bubbles:true}))},true);
  $('#pretty').onclick=()=>{
    const area=$('#body');
    try{
      area.value=JSON.stringify(JSON.parse(area.value),null,2);
      if(!pairs($('#headers'),false).some(h=>h.name.toLowerCase()==='content-type')){
        row($('#headers'),'Content-Type','application/json');
      }
    }catch{toast('请填写有效 JSON。含动态模板的正文建议保留原文。',true)}
  };
  form.onsubmit=ev=>{ev.preventDefault();submit()};
  if(imported)fillRequest(imported);
  changeKind(kind);changeMode(mode);tab('action');
  if(matchMedia('(pointer:fine)').matches)$('#taskName').focus();
}

const managedCondition=/^(range|if-range|if-modified-since|if-unmodified-since|if-none-match|if-match|accept-encoding)$/i;
function captureOptions(r){
  const choices={response:'检查响应'};
  if(r.method!=='HEAD')Object.assign(choices,{file:'保存文件',archive:'版本归档'});
  let selected='response';
  if(r.method==='GET'&&!r.body){
    Object.assign(choices,{inbox:'订阅 · RSS、Atom 或 JSON Feed',list:'订阅 · JSON 列表'});
    const accept=(r.headers||[]).find(h=>h.name.toLowerCase()==='accept')?.value||'';
    const path=r.url.split('?')[0];
    if(/(?:\/(?:rss|feed|atom)\/?|[.](?:rss|atom|rdf)|(?:feed|atom|rss)\.xml|feed\.json)$/i.test(path)||/application\/(?:rss\+xml|atom\+xml|feed\+json)/i.test(accept))selected='inbox';
  }
  return `<div><label>响应处理<select data-transient id="captureOutput">${options(choices,selected)}</select></label>
    <p class="hint">${selected==='inbox'?'地址或请求头符合订阅特征，已预选标准订阅。':''}归档和订阅会忽略抓包中的范围与缓存条件头。仅生成停用草稿。</p></div>`;
}

export function capture(ctx,apply,inside=false){
  const d=$('#overlay');
  let batch=[];
  modal(d,'导入请求',`<div class="modal-body stack">
    <div id="captureInput" data-draft class="stack">
      <div class="note">${icon('shield',17)}<span>仅在本机解析文本，不访问请求目标，不运行粘贴的命令。请仅使用你有权处理的数据。</span></div>
      <div><div class="field-head"><label for="captureSource">粘贴抓包内容</label>
        <label class="text-btn file-btn">${icon('folder',16)}选择文件<input type="file" id="captureFile" data-transient accept=".har,.json,.txt,.http,.curl"></label></div>
        <textarea id="captureSource" class="mono" rows="10" placeholder="粘贴 cURL、HAR、浏览器 Copy as fetch 或原始 HTTP 请求" spellcheck="false" autocomplete="off"></textarea>
        <p class="hint">支持 UTF-8 文本，最大 8 MiB。HAR 最多展示前 100 个可用请求。</p>
      </div>
    </div>
    <section id="captureReview" class="stack" hidden>
      <div id="captureCount"></div><label>选择要使用的请求<select data-transient id="captureChoice" class="mono"></select></label>
      <div id="draftPreview" class="stack"></div>
    </section>
    <div class="error" role="alert" id="captureError"></div>
  </div>`,cancelBtn+'<button class="btn" id="backToSource" hidden>重新选择</button><button class="btn primary" id="parse">解析请求</button><button class="btn primary" id="useDraft" hidden>使用此请求</button>','medium');
  const area=$('#captureSource'), file=$('#captureFile'), select=$('#captureChoice'), error=$('#captureError');
  function showPreview(){
    const draft=batch[Number(select.value)],r=draft.request;
    const headers=(r.headers||[]).map(h=>h.name+': '+h.value).join('\n');
    $('#draftPreview').innerHTML=`<div class="result-block"><small>${esc(draft.format)} · ${esc(r.method)}</small><code>${esc(r.url)}</code></div>
      ${!inside?captureOptions(r):''}
      ${draft.removed?.length?`<div class="warning">已移除 ${esc(draft.removed.join('、'))}。需要时请在草稿里手动添加密钥引用。</div>`:''}
      ${headers?`<div><h3>请求头</h3><pre class="console">${esc(headers)}</pre></div>`:'<p class="hint">无自定义请求头</p>'}
      ${r.body?`<div><h3>正文预览</h3><pre class="console">${esc(r.body.slice(0,4096))}${r.body.length>4096?'…':''}</pre></div>`:''}
      ${draft.warnings?.length?`<ul class="hint">${draft.warnings.map(msg=>`<li>${esc(msg)}</li>`).join('')}</ul>`:''}
      <p class="hint">${inside?'使用此请求会清空当前认证并替换地址、方法、请求头和正文。':'确认后进入任务编辑器，检查内容后再保存。'}</p>`;
  }
  function review(on){
    $('#captureInput').hidden=on;$('#captureReview').hidden=!on;
    $('#parse').hidden=on;$('#useDraft').hidden=!on;$('#backToSource').hidden=!on;
    error.textContent='';$('.modal-body',d).scrollTop=0;
  }
  file.onchange=async()=>{
    try{
      const f=file.files[0];if(!f)return;
      if(f.size>8*1024*1024)throw new Error('文件超过 8 MiB');
      const before=fieldText(area),bytes=await f.arrayBuffer();
      if(!area.isConnected||file.files[0]!==f||!d.open)return;
      if(fieldText(area)!==before)throw new Error('文本已经修改，未覆盖内容。需要时请重新选择文件。');
      setFieldText(area,new TextDecoder('utf-8',{fatal:true}).decode(bytes));
      error.textContent='';
    }catch(err){error.textContent=err.message}
  };
  $('#parse').onclick=()=>guarded($('#parse'),async()=>{
    try{
      const source=fieldText(area);
      if(!source.trim())throw new Error('请粘贴请求或选择文件');
      if(new Blob([source]).size>8*1024*1024)throw new Error('内容超过 8 MiB');
      const parsed=await ctx.api('/capture','POST',source,true);
      if(!area.isConnected||!d.open)return;
      if(fieldText(area)!==source)throw new Error('文本已经修改，请重新解析。');
      batch=parsed.drafts;
      $('#captureCount').textContent=`识别到 ${batch.length} 条请求${parsed.ignored?'，已忽略 '+parsed.ignored+' 条':''}`;
      select.replaceChildren(...batch.map((item,i)=>new Option((i+1)+'. '+item.request.method+' '+item.request.url,i)));
      review(true);showPreview();
    }catch(err){error.textContent=err.message}
  });
  $('#backToSource').onclick=()=>review(false);
  $('#useDraft').onclick=()=>{
    const draft=batch[Number(select.value)];
    const output=$('#captureOutput',d)?.value||'response';
    d.close();area.value='';apply(draft,output);
  };
  select.onchange=showPreview;
  d.addEventListener('close',()=>{area.value='';batch=[];if(!d.open)d.replaceChildren()},{once:true});
  area.focus();
}

export function loadDefinition(ctx) {
  const d=$('#overlay');
  modal(d,'导入任务定义',`<div class="modal-body stack">
    <p>仅导入 AutoTask 导出的 JSON 任务定义。将以未启用的副本打开，不会写入密钥库。</p>
    <label>选择本地文件<input type="file" id="definitionFile" accept=".json,application/json"></label>
    <div class="warning">文件可能包含可执行代码。只导入可信文件，重点核对本机指令、脚本、网络目标和密钥引用。</div>
    <p class="error" role="alert" id="definitionError"></p>
  </div>`,cancelBtn+'<button class="btn primary" id="openDefinition">检查并打开</button>','small');
  const file=$('#definitionFile',d),problem=$('#definitionError',d);
  $('#openDefinition').onclick=()=>guarded($('#openDefinition'),async()=>{
    try{
      const f=file.files[0];
      if(!f || f.size>2*1024*1024)throw new Error('请选择 2 MiB 以内的 JSON 任务文件');
      const data=new Uint8Array(await f.arrayBuffer());
      const spec=await ctx.api('/definition','POST',data);
      if(!d.open||!file.isConnected||file.files[0]!==f)return;
      d.close();editor(ctx,{...spec,enabled:false,imported:true});
    }catch(err){problem.textContent=err.message}
  });
}

export function template(id) {
  const entry=catalog.find(sample=>sample.id===id);
  if(!entry)throw new Error('没有找到该模板');
  const spec=structuredClone(entry.task);
  spec.enabled=false;
  spec.trigger.zone=zone;
  return spec;
}
