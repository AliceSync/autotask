import { $, $$, esc, icon, triggers, options, inputAttr, week, zone, zones, pad, toast, modal, cancelBtn, guarded, ask, copyText } from './ui.js';

import {collectionPanel, getCollection, previewItems} from './subscriptions.js';

const actions={http:'网络请求',command:'本机指令',script:'执行脚本',event:'发送事件'};
const outputs={response:['检查响应','pulse'],file:['保存文件','download'],archive:['版本归档','backup'],inbox:['订阅收件箱','subscription']};
const authTypes={none:'无需额外认证',bearer:'Bearer 令牌',header:'自定义密钥头','bitwarden-go':'Bitwarden-go 签名'};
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
  const multi=kind==='params'||kind==='args';
  div.innerHTML=`${kind==='args'?'':`<input class="pair-key mono" aria-label="${key}" placeholder="${key}" ${inputAttr(name)} spellcheck="false">`}
    ${multi?`<textarea rows="1" class="pair-val mono" placeholder="${val}" aria-label="${val}" spellcheck="false">${esc(value)}</textarea>`:`<input class="pair-val mono" aria-label="${val}" placeholder="${val}" ${inputAttr(value)} spellcheck="false">`}
    <button type="button" class="icon-btn remove" title="移除此行" aria-label="移除此行">${icon('close',16)}</button>`;
  $('.remove',div).onclick=()=>{div.remove();box.dispatchEvent(new Event('input',{bubbles:true}))};
  box.append(div);
  if(focus)$('input,textarea',div).focus();
  return div;
}
function pairs(box,strict=true){
  return $$('.pair',box).map(el=>{
    const name=$('.pair-key',el)?.value.trim(),value=$('.pair-val',el).value;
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
    cancelBtn+'<button class="btn primary" id="commitQuery">应用到地址</button>','medium');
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
function requestPanel(ctx,r,a) {
  const tls={standard:'标准 TLS · Go',chrome:'Chrome · uTLS',firefox:'Firefox · uTLS',safari:'Safari · uTLS'};
  return `<section id="requestPanel" class="stack">
    <div><h3>响应处理</h3><div class="kind-grid destinations">${Object.entries(outputs).map(([k,[label,pic]])=>`<button type="button" data-output="${k}">${icon(pic,17)}${label}</button>`).join('')}</div></div>
    <div>
      <div class="field-head"><strong>请求地址 <em>*</em></strong><div class="inline">${tiny('query','查询参数','sliders')}${tiny('paste','导入请求','upload')}</div></div>
      <div class="url-row"><select aria-label="HTTP 方法" class="mono" id="method">${options(choices(verbs),r.method||'GET')}</select><input id="url" aria-label="请求地址" class="mono" ${inputAttr(r.url)} placeholder="https://api.example.com/path" spellcheck="false" maxlength="16384"></div>
    </div>
    <div id="importWarnings" class="warning" hidden></div>
    ${authPanel(a.auth||{})}
    <details class="fold" id="headerFields" ${r.headers?.length?'open':''}><summary>${icon('list',17)} 请求头 <small id="headCount"></small>${icon('down',16)}</summary><div>${rowAdd('headers','请求头','添加请求头')}
      <p class="hint">认证头请用密钥引用，如 <code>Bearer {{secret.TOKEN}}</code>。可重复添加同名请求头。</p>
      <div class="chips" id="restorable"></div>
      <div class="chips" id="keyTokens"></div>
      <div class="chips">${tiny('addInlineSecret','添加密钥','key')}</div>
    </div></details>
    <div id="bodyField"><div class="field-head"><label for="body">请求正文 <small>可选</small></label>${tiny('pretty','格式化 JSON','script')}</div>
      <textarea id="body" rows="4" class="mono" placeholder="文本、表单或 JSON" spellcheck="false">${esc(r.body)}</textarea></div>
    <div id="downloadFields" class="stack">
      <div class="cols skew">
        <label>保存文件名 <em>*</em><input class="mono" id="saveAs" ${inputAttr(r.saveAs)} placeholder="report-{{date}}.csv"></label>
        ${number('maxMB','大小上限 (MiB)',r.maxMB||64,1,4096)}
      </div>
      <div class="transfer-box" id="partOptions">
        <div class="field-head"><strong>${icon('layers',16)} 下载方式</strong>
          <select id="transferMode" aria-label="下载方式">${options({single:'单连接',parts:'自动分片'},r.connections>1?'parts':'single')}</select>
        </div>
        <div id="partFields">
          <div class="cols three">
            ${number('fileConnections','单文件并发',r.connections>1?r.connections:4,2,16)}
            ${number('chunkMB','每片 (MiB)',r.chunkMB||4,1,128)}
            ${number('partRetries','单片重试',r.partRetries??2,0,5)}
          </div>
          <p class="hint" id="partHint"></p>
          <div class="resume-field">${tick('resume','断点续传 · 取消或重启后保留已完成分片',r.resume)}
            <p class="hint">需填写预期 SHA-256。缓存中的分片按原始字节存储，下次运行逐片复核，可在任务菜单清除。</p></div>
          <p class="hint">无正文 GET 需支持 Range，且有强 ETag 或预期 SHA-256。文件不大于一片时使用单连接。</p>
        </div>
        <p id="singleHint" class="hint">一次请求获取文件。一次性链接、动态生成的文件建议保持单连接。</p>
      </div>
      <label>SHA-256 <small id="sumHint">可选</small><input class="mono" id="sha256" ${inputAttr(r.sha256)} maxlength="64" placeholder="预期的 64 位十六进制校验值"></label>
      ${tick('replace','校验通过后允许替换同名文件',r.replace)}
      <p class="hint">保存到 <code>${esc(ctx.state.directory)}/downloads</code>。文件不会自动执行。</p>
    </div>
    ${archivePanel(ctx,r)}${collectionPanel(a.processor,a.output)}
    <details class="fold" id="transportFields" ${r.tls&&r.tls!=='standard'||r.preview||r.follow||r.contains?'open':''}>
      <summary>${icon('shield',17)} TLS 与响应设置 ${icon('down',16)}</summary>
      <div class="stack">
        <div class="cols">
          <label>TLS 兼容配置<select id="tls">${options(tls,r.tls||'standard')}</select></label>
          <label id="expectField">成功状态码<input class="mono" id="expect" ${inputAttr(r.expect||'200-299')} placeholder="200-299,304"></label>
        </div>
        <p class="hint">${ctx.state.capabilities.utls?'浏览器配置仅用于 HTTPS ClientHello 兼容性，仍严格验证证书。':'标准版仅可执行标准 TLS。其他配置可作为草稿保存，需要 uTLS 版执行。'}</p>
        ${tick('follow','跟随同源重定向，最多 5 次',r.follow)}
        <div class="stack" id="httpFields">
          <label>响应包含 <small>可选</small><input id="contains" ${inputAttr(r.contains)} placeholder="在响应前 2 MiB 中查找指定文本"></label>
          ${tick('preview','保存响应前 8 KiB 到运行详情（可能包含敏感信息）',r.preview)}
        </div>
      </div>
    </details>
  </section>`;
}
function authPanel(b){
  return `<div id="authPanel" class="auth-panel">
    <div class="cols">
      <label>认证方式<select id="authType">${options(authTypes,b.type||'none')}</select></label>
      <div id="authKey">
        <div class="field-head"><label for="authSecret">认证密钥 <em>*</em></label>${tiny('addAuthSecret','添加密钥','key')}</div>
        <select class="mono" id="authSecret"></select>
      </div>
      <p id="authHint" class="hint">可在下方添加请求头和密钥引用。</p>
      <label id="headerNameField">密钥头名称<input class="mono" id="authHeader" placeholder="X-Api-Key" maxlength="128" ${inputAttr(b.header)}></label>
    </div>
    <div class="note" id="signedHint">${icon('shield',18)}<span>请填完整 HTTPS 地址，末尾为 <code>/api/backup</code>。将先访问同一服务的 <code>/api/time</code> 对时，再签名单连接 GET。只保存密文，不解密。此密钥也可用于恢复，请妥善保管。切换到其他认证后可选择全部响应处理方式。</span></div>
  </div>`;
}

function archivePanel(ctx,o){
  return `<div id="archiveFields" class="stack">
    <div class="cols">
      ${number('archiveMax','每份上限 (MiB)',o.maxMB||128,1,4096)}
      <label>保留策略<select id="retention">${options({all:'保留所有版本',recent:'仅保留最近若干份'},o.keep?'recent':'all')}</select></label>
    </div>
    <div id="keepFields">
      ${number('archiveKeep','保留份数（2–1000）',o.keep||50,2,1000)}
      <p class="warning">新归档保存后将清理同一任务、来源、格式和认证引用下超出数量的旧归档。请独立保留重要副本。</p>
    </div>
    <label>预期 SHA-256 <small>可选</small><input class="mono" id="archiveHash" maxlength="64" placeholder="仅当每份响应应具有相同摘要时填写" ${inputAttr(o.sha256)}></label>
    <div class="result-block"><small>单连接下载 · 每次新建目录</small><code>${esc(ctx.state.directory)}/backups/任务ID/时间-运行ID/<span id="archiveName"></span></code></div>
    <p class="hint">随附 SHA-256 清单和本机回执，可在运行详情中复验。</p>
  </div>`;
}

function programPanel(ctx,p,kind){
  return `<section id="programPanel" class="stack">
    <div class="warning">${ctx.state.capabilities.exec?'本机程序以当前账户权限运行，没有沙箱。请只执行已审查过的内容。':'此实例已关闭本机执行。可保存未启用的草稿，执行时需用 -allow-exec 启动。'}</div>
    <label id="commandPath">程序绝对路径 <em>*</em><input class="mono" id="path" placeholder="/usr/bin/printf" ${inputAttr(kind==='command'?p.path:'')}></label>
    <div id="scriptFields" class="stack">
      <label>解释器绝对路径 <em>*</em><input id="interpreter" class="mono" list="interpreters" ${inputAttr(kind==='script'&&p.path?p.path:'/bin/sh')}></label>
      <datalist id="interpreters"><option>/bin/sh</option><option>/bin/bash</option><option>/usr/bin/python3</option></datalist>
      <label>脚本内容 <em>*</em><textarea rows="7" class="mono code-area" id="script" placeholder="仅填写你信任的本机脚本" spellcheck="false">${esc(p.script)}</textarea></label>
      <p class="hint">脚本代码不做模板替换。请在下方添加参数，通过 Shell 的 <code>"$1"</code> 或 Python 的 <code>sys.argv[1]</code> 使用。</p>
    </div>
    <div>${rowAdd('args','程序参数','添加参数')}<p class="hint">每行传递一个独立参数，支持 <code>{{name}}</code>。不要给参数额外加引号。</p></div>
    <label>工作目录 <small>可选</small><input class="mono" id="dir" placeholder="默认 /" ${inputAttr(p.dir)}></label>
    <label>标准输入 <small>可选</small><textarea rows="2" class="mono" id="stdin" placeholder="可使用参数和密钥引用">${esc(p.stdin)}</textarea></label>
    ${tick('logOutput','保存标准输出和错误输出，合计最多 8 KiB',p.logOutput)}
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

export function editor(ctx,input=null,kind='http',imported=null) {
  const d=$('#modal');
  const spec=input||{};
  const a=spec.action||{},t=spec.trigger||{},p=spec.policy||{};
  const r={...a.request,...a.output},prog=a.program||{};
  let destination=a.output?.type||({download:'file',subscription:'inbox'}[kind]||'response');
  kind=a.type||(Object.hasOwn(actions,kind)?kind:'http');
  let mode=t.type||'manual', dirty=Boolean(imported||spec.imported), submitting=false, previewTimer=0, seq=0;
  const top=`<nav class="editor-tabs tabs" aria-label="任务配置">
    <button type="button" data-tab="action">${icon('layers',16)}执行内容</button>
    <button type="button" data-tab="trigger">${icon('clock',16)}触发计划</button>
    <button type="button" data-tab="policy">${icon('sliders',16)}参数与策略</button>
  </nav>`;
  const content=`<form id="editor" class="modal-body" autocomplete="off" novalidate>
    <section class="editor-panel stack" data-panel="action">
      ${spec.imported?'<div class="warning">导入的定义可能包含本机代码、目标地址和密钥引用。请逐项核对可信来源后再运行。</div>':''}
      <div class="cols skew">
        <label>任务名称 <em>*</em><input id="taskName" maxlength="100" placeholder="给任务起个名字" ${inputAttr(spec.name)}></label>
        <label>说明 <small>可选</small><input id="notes" maxlength="1024" placeholder="用途或备注" ${inputAttr(spec.notes)}></label>
      </div>
      <div><h3>操作类型</h3>
      <div class="kind-grid">${Object.entries(actions).map(([k,label])=>`<button type="button" data-kind="${k}">${icon(k,19)}${label}</button>`).join('')}</div></div>
      ${requestPanel(ctx,r,a)}${programPanel(ctx,prog,kind)}
      <section id="emitPanel" class="stack">
        <label>发出事件名称 <em>*</em><input class="mono" id="emitName" maxlength="64" placeholder="report.ready" ${inputAttr(a.event?.name)}></label>
        <label>事件数据 <small>可选</small><textarea rows="6" id="emitData" class="mono" placeholder="文本或 JSON，可引用参数">${esc(a.event?.data)}</textarea></label>
        <div class="note">仅发送给已启用、订阅同名事件的本机任务。事件内容作为数据传递，不应包含密钥。</div>
      </section>
      <button type="button" class="next-panel" data-next="trigger">${icon('clock',18)}<strong>触发计划</strong><span id="modeCaption"></span>${icon('chevron',16)}</button>
    </section>
    ${triggerPanel(t)}${policyPanel(p)}
  </form>
  <p class="editor-error error" role="alert" id="editorError"></p>`;
  const foot=`<div class="grow"><label class="check" id="autoControl"><input type="checkbox" id="enabled" ${check(spec.enabled)}>自动执行</label>
    <button type="button" data-next="trigger" id="manualLink" class="text-btn">${icon('clock',16)} 仅手动执行</button></div>
    <button type="button" class="btn" id="inspectTask">预检</button>${cancelBtn}<button class="btn primary" form="editor" id="saveTask">保存任务</button>`;
  modal(d,spec.id?'编辑任务':'新建任务',top+content,foot,'drawer');
  const form=$('#editor'), value=id=>$('#'+id,form).value, yes=id=>$('#'+id,form).checked;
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
  const signed=()=>value('authType')==='bitwarden-go';
  const network=()=>kind==='http';
  const file=()=>network()&&['file','archive'].includes(destination);
  const subscription=()=>network()&&destination==='inbox';
  const comparable=field=>['json','http_status'].includes(field)||(file()&&!signed()&&field==='sha256');
  function handoff(reset=false){
    const data=$('#successData');
    if(reset){
      const selected=data.value||p.successData||'run_id';
      const fields={run_id:'运行 ID'};
      if(file())Object.assign(fields,{file:'相对文件路径',sha256:'文件 SHA-256'});
      if(network()&&!subscription())fields.http_status='HTTP 状态码';
      if(network()&&destination==='response')fields.json='指定 JSON 响应字段';
      if(subscription()){
        fields.count='本批新增数量';
        if(value('authType')==='none')Object.assign(fields,{first_title:'首条新内容的标题',first_link:'首条新内容的链接',first_attachment:'首条新内容的附件地址',items:'本批新条目 · JSON（最多 16 KiB）'});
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
    const auth=value('authType'),locked=signed();
    if(locked&&!['archive','file'].includes(destination))destination='archive';
    $$('[data-output]',form).forEach(el=>{
      el.setAttribute('aria-pressed',String(el.dataset.output===destination));
      el.disabled=locked&&!['file','archive'].includes(el.dataset.output);
    });
    visible('authKey',auth!=='none');
    visible('authHint',auth==='none');
    visible('headerNameField',auth==='header');
    visible('signedHint',locked);
    visible('query',!locked);
    visible('paste',!locked);
    visible('headerFields',!locked);
    visible('transportFields',!locked);
    visible('partOptions',!locked);
    visible('expectField',!subscription());
    visible('bodyField',!locked&&!subscription());
    const method=$('#method',form);
    if(locked||subscription())method.value='GET';
    method.disabled=locked||subscription();
    $('#url',form).placeholder=locked?'https://vault.example.invalid/api/backup':subscription()?'https://example.invalid/feed':'https://api.example.invalid/path';
    $('#archiveName').textContent=locked?'backup.bwenc':'payload.bin';
    visible('httpFields',destination==='response');
    visible('downloadFields',destination==='file');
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
    visible('programPanel',['script','command'].includes(kind));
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
    if(mode==='once'){
      const dt=new Date(value('at'));
      if(Number.isNaN(dt.getTime()))throw new Error('请选择一次性执行时间');
      trigger.at=dt.toISOString();trigger.zone=zone;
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
    $('#authType').value='none';
    authKeys();
    $('#headerFields').open=!!(headers.length||draft.removed?.length);
    $('#url').value=req.url;
    $('#method').value=req.method;
    $('#body').value=req.body||'';updateParts();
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
        dirty=true;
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
      const auth=value('authType'),locked=signed();
      const req=action.request={
        url:value('url').trim(),method:value('method'),headers:locked?[]:pairs($('#headers')),
        body:locked||subscription()?'':value('body'),tls:locked?'standard':value('tls'),
        expect:locked||subscription()?'200':value('expect').trim(),follow:!locked&&yes('follow')
      };
      if(auth!=='none'){
        if(!value('authSecret')){tab('action');$('#authSecret').focus();throw new Error('请核对目标地址并选择认证密钥')}
        action.auth={type:auth,secretRef:'{{secret.'+value('authSecret')+'}}'};
        if(auth==='header')action.auth.header=value('authHeader').trim();
      }
      if(destination==='file'){
        if(!value('saveAs').trim()){tab('action');$('#saveAs').focus();throw new Error('请填写下载文件名')}
        const output=action.output={type:'file',saveAs:value('saveAs').trim(),maxMB:Number(value('maxMB')),sha256:value('sha256').trim(),replace:yes('replace')};
        if(!locked&&value('transferMode')==='parts'){
          if(req.method!=='GET'||req.body){tab('action');$('#transferMode').focus();throw new Error('分片需要无正文的 GET 请求')}
          Object.assign(output,{connections:Number(value('fileConnections')),chunkMB:Number(value('chunkMB')),partRetries:Number(value('partRetries')),resume:yes('resume')});
          if(output.resume&&!/^[a-f0-9]{64}$/i.test(output.sha256)){tab('action');$('#sha256').focus();throw new Error('断点续传需要可信来源提供的 64 位预期 SHA-256')}
        }
      }else if(destination==='archive'){
        action.output={type:'archive',maxMB:Number(value('archiveMax')),sha256:value('archiveHash').trim(),
          keep:value('retention')==='recent'?Number(value('archiveKeep')):0};
      }else if(subscription()){
        Object.assign(action,getCollection(value));
      }else{
        action.output={type:'response'};
        Object.assign(req,{contains:value('contains'),preview:yes('preview')});
      }
    }else if(kind==='event')action.event={name:value('emitName').trim(),data:value('emitData')};
    else action.program={
      path:value(kind==='script'?'interpreter':'path').trim(),script:kind==='script'?value('script'):'',
      args:$$('#args .pair-val').map(el=>el.value),dir:value('dir').trim(),stdin:value('stdin'),logOutput:yes('logOutput')
    };
    const trigger=getTrigger();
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
    if(network()&&destination==='archive'){
      required.push('archiveMax');
      if(value('retention')==='recent')required.push('archiveKeep');
    }
    if(network()&&destination==='file'){
      required.push('maxMB');
      if(!signed()&&value('transferMode')==='parts')required.push('fileConnections','chunkMB','partRetries');
    }
    if(subscription()&&value('initialSync')!=='baseline')required.push('firstLimit');
    if(mode==='interval')required.push('everyAmount');
    for(const id of required){
      const input=$('#'+id);
      if(!input.checkValidity()){
        tab(input.closest('[data-panel]').dataset.panel);input.focus();
        throw new Error(input.closest('label').textContent+'需为 '+input.min+' 至 '+input.max+' 的整数');
      }
    }
    return {name,notes:value('notes'),action,trigger,enabled,params,policy};
  }
  $('#inspectTask').onclick=()=>guarded($('#inspectTask'),async()=>{
    feedback('');
    try{
      const data=serialize(true);
      const checked=await ctx.api('/check','POST',data);
      if(!form.isConnected)return;
      const op=checked.action;
      const http=op.request, prog=op.program;
      const block=(title,val)=>`<div><h3>${title}</h3><pre class="console">${esc(val)}</pre></div>`;
      let details='';
      if(http){
        const heads=(http.headers||[]).map(h=>h.name+': '+h.value);
        details=block('请求内容',[http.method+' '+http.url,...heads,'',http.body||''].join('\n').trimEnd())+
          `<p class="hint">TLS · ${esc(http.tls)}　成功状态码 · ${esc(http.expect)}　${http.follow?'仅同源重定向':'不跟随重定向'}</p>`;
        const output=op.output||{},auth=op.auth;
        if(auth)details+=block('请求认证',authTypes[auth.type]+' · '+(auth.header?auth.header+' · ':'')+auth.secretRef+
          (auth.type==='bitwarden-go'?'\n先对时  GET '+http.url.replace(/\/api\/backup$/,'/api/time'):''));
        if(output.saveAs)details+=block('下载目标',ctx.state.directory+'/downloads/'+output.saveAs);
        if(output.connections>1)details+=block('分片设置',`单文件最多 ${output.connections} 条连接 · 每片 ${output.chunkMB} MiB · 单片重试 ${output.partRetries||0} 次\n全局下载连接上限 ${ctx.state.limits.connections}，实际分片取决于服务端与文件大小`);
        if(output.type==='archive')details+=block('版本归档',`${auth?.type==='bitwarden-go'?'原始密文':'原始响应'} · 每份上限 ${output.maxMB} MiB · ${output.keep?'保留最近 '+output.keep+' 份':'保留全部'}\n${ctx.state.directory}/backups/`);
        if(output.type==='inbox'){
          details+=block('订阅收件箱',(op.processor.type==='feed'?'RSS / Atom / JSON Feed':JSON.stringify(op.processor,null,2))+
            '\n'+(output.baseline?'首次仅建立基准':'首次收录前 '+output.firstLimit+' 条')+' · 仅有新条目时触发成功事件'+
            '\n包含  '+(output.include||'全部')+'\n排除  '+(output.exclude||'无'));
        }
        if(http.contains)details+=block('响应需包含',http.contains);
      }else if(prog){
        details=block('程序及工作目录',prog.path+'\n'+(prog.dir||'/'))+
          (prog.script?block('脚本内容',prog.script):'')+
          block('独立参数',JSON.stringify(prog.args||[],null,2))+(prog.stdin?block('标准输入',prog.stdin):'');
      }else details=block('发送事件',op.event.name+'\n'+(op.event.data||''));
      if(data.policy.successEvent)details+=block('成功联动',data.policy.successEvent+' ← '+$('#successData').selectedOptions[0].textContent+(data.policy.jsonPointer?' '+data.policy.jsonPointer:'')+(data.policy.onlyOnChange?' · 仅变化时发送':''));
      const notes=checked.warnings.map(text=>`<div class="warning">${esc(text)}</div>`).join('');
      const dates=(checked.dates||[]).map(v=>v.replace('T',' ')).join('\n');
      modal($('#overlay'),'任务预检',`<div class="modal-body stack">
        <div class="note">仅按当前时间和默认参数展开。没有执行任务、连接目标或读取密钥值。ID 和事件数据使用示例值。</div>
        ${notes}${details}
        ${checked.keys?.length?`<p class="hint">密钥只显示引用或 MASKED_名称，实际内容未参与预检。</p>`:''}
        ${dates?block('计划预览（含时区偏移）',dates):''}
        <p>${esc(triggers[data.trigger.type])} · ${data.enabled?'自动执行开启':'自动执行关闭'} · 每次超时 ${data.policy.timeout} 秒 · 重试 ${data.policy.retries} 次</p>
      </div>`,'<button type="button" class="btn primary" data-dismiss>返回编辑</button>','medium');
    }catch(err){feedback(err.message)}
  });
  async function submit() {
    if(submitting) return;
    submitting=true;save.disabled=true;feedback('');
    try{
      const data=serialize();
      const out=data.action.output;
      if(out?.keep&&(!spec.id||out.keep!==a.output?.keep||data.action.request.url!==a.request?.url||data.action.auth?.secretRef!==a.auth?.secretRef)&&!await ask('确认历史清理范围',`此任务下次成功后将仅保留最近 ${out.keep} 份归档。仅清理同一任务、来源、格式和认证引用的历史。请另行保留重要副本。`,'确认保留策略',true))return;
      if(data.enabled && !await ask('保存并启用自动执行',`请确认「${data.name}」的执行内容、触发计划及重试规则均符合预期。启用后，到达触发条件时会自动执行。`,'保存并启用'))return;
      if(spec.id)await ctx.api('/tasks/'+spec.id,'PUT',{revision:spec.revision,spec:data});
      else await ctx.api('/tasks','POST',data);
      dirty=false;
      d.close();
      toast(data.enabled?'任务已保存并启用':'任务已保存');
      if(!spec.id)ctx.showNew();
      await ctx.refresh();
    }catch(err){feedback(err.message)}
    finally{submitting=false;save.disabled=false}
  }
  async function discard(){
    if(submitting)return;
    if(!dirty || await ask('放弃本次编辑','尚未保存的修改将丢失。','放弃修改',true))d.close();
  }
  d.oncancel=ev=>{ev.preventDefault();discard()};
  d.onkeydown=ev=>{
    if((ev.ctrlKey||ev.metaKey)&&ev.key.toLowerCase()==='s'){ev.preventDefault();submit()}
  };
  d.addEventListener('close',()=>{
    clearTimeout(previewTimer);
    d.oncancel=null;d.onkeydown=null;
  },{once:true});
  $$('[data-dismiss]',d).forEach(el=>el.onclick=discard);
  $$('[data-tab]',d).forEach(el=>el.onclick=()=>tab(el.dataset.tab));
  $$('[data-next]',d).forEach(el=>el.onclick=()=>tab(el.dataset.next));
  $$('[data-kind]',form).forEach(el=>el.onclick=()=>{dirty=true;changeKind(el.dataset.kind)});
  $$('[data-output]',form).forEach(el=>el.onclick=()=>{
    dirty=true;destination=el.dataset.output;updateNetwork();
  });
  $('#previewItems').onclick=()=>previewItems(ctx,value);
  $$('[data-mode]',form).forEach(el=>el.onclick=()=>{dirty=true;changeMode(el.dataset.mode)});
  $$('[data-cron]',form).forEach(el=>el.onclick=()=>{dirty=true;$('#cron').value=el.dataset.cron;preview()});
  form.addEventListener('input',ev=>{
    dirty=true;feedback('');
    if(ev.target.closest('[data-panel="trigger"]'))preview();
    if(ev.target.closest('#params'))updateParams();
    if(ev.target.matches('#transferMode,#fileConnections,#method,#body,#resume'))updateParts();
    if(ev.target.matches('#successEvent,#successData'))handoff();
    if(ev.target.closest('#headers'))countHeads();
    if(ev.target.id==='authType'||(ev.target.id==='url'&&value('authSecret')))authKeys();
    if(ev.target.matches('#authType,#processor,#initialSync,#retention'))updateNetwork();
  });
  $('#enabled').onchange=()=>{dirty=true};
  form.addEventListener('click',ev=>{
    const el=ev.target.closest('[data-copy]');
    if(el)copyText(el.dataset.copy);
  });
  for(const name of ['args','params','headers']){
    $('#add'+name).onclick=()=>{dirty=true;row($('#'+name),'','',name,true)};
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
  // Only an existing task may preselect a credential. New and imported
  // destinations must be paired with an authorized key by the operator.
  authKeys(spec.id && a.auth ? a.auth.secretRef.slice(9,-2) : '');
  $('#addAuthSecret').onclick=()=>ctx.newSecret(key=>{
    if(!form.isConnected)return;
    dirty=true;keyTokens();authKeys(key);
  });
  $('#addInlineSecret').onclick=()=>ctx.newSecret(()=>{
    if(form.isConnected){keyTokens();authKeys(value('authSecret'))}
  });
  $('#query').onclick=()=>queryEditor($('#url'));
  $('#paste').onclick=()=>capture(ctx,draft=>{fillRequest(draft);dirty=true},true);
  $('#pretty').onclick=()=>{
    const area=$('#body');
    try{
      area.value=JSON.stringify(JSON.parse(area.value),null,2);dirty=true;
      if(!pairs($('#headers'),false).some(h=>h.name.toLowerCase()==='content-type')){
        row($('#headers'),'Content-Type','application/json');
      }
    }catch{toast('请填写有效 JSON。含动态模板的正文建议保留原文。',true)}
  };
  form.onsubmit=ev=>{ev.preventDefault();submit()};
  if(imported)fillRequest(imported);
  changeKind(kind);changeMode(mode);tab('action');
  $('#taskName').focus();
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
  return `<div><label>响应处理<select id="captureOutput">${options(choices,selected)}</select></label>
    <p class="hint">${selected==='inbox'?'地址或请求头符合订阅特征，已预选标准订阅。':''}归档和订阅会忽略抓包中的范围与缓存条件头。仅生成停用草稿。</p></div>`;
}

export function capture(ctx,apply,inside=false){
  const d=$('#overlay');
  let batch=[];
  modal(d,'导入请求',`<div class="modal-body stack">
    <div id="captureInput" class="stack">
      <div class="note">${icon('shield',17)}<span>仅在本机解析文本，不访问请求目标，不运行粘贴的命令。请仅使用你有权处理的数据。</span></div>
      <div><div class="field-head"><label for="captureSource">粘贴抓包内容</label>
        <label class="text-btn file-btn">${icon('folder',16)}选择文件<input type="file" id="captureFile" accept=".har,.json,.txt,.http,.curl"></label></div>
        <textarea id="captureSource" class="mono" rows="10" placeholder="粘贴 cURL、HAR、浏览器 Copy as fetch 或原始 HTTP 请求" spellcheck="false" autocomplete="off"></textarea>
        <p class="hint">支持 UTF-8 文本，最大 8 MiB。HAR 最多展示前 100 个可用请求。</p>
      </div>
    </div>
    <section id="captureReview" class="stack" hidden>
      <div id="captureCount"></div><label>选择要使用的请求<select id="captureChoice" class="mono"></select></label>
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
      ${!inside&&draft.backupServer?`<div class="note column"><strong>Bitwarden-go 密文备份</strong>
        <span>仅采用服务根地址。请核对地址后手动选择密钥，旧签名和所有其他请求内容均不带入。</span>
        <button type="button" id="asBackup" class="text-btn">${icon('backup',15)} 使用签名归档模板 ${icon('arrowRight',15)}</button></div>`:''}
      ${draft.removed?.length?`<div class="warning">已移除 ${esc(draft.removed.join('、'))}。需要时请在草稿里手动添加密钥引用。</div>`:''}
      ${headers?`<div><h3>请求头</h3><pre class="console">${esc(headers)}</pre></div>`:'<p class="hint">无自定义请求头</p>'}
      ${r.body?`<div><h3>正文预览</h3><pre class="console">${esc(r.body.slice(0,4096))}${r.body.length>4096?'…':''}</pre></div>`:''}
      ${draft.warnings?.length?`<ul class="hint">${draft.warnings.map(msg=>`<li>${esc(msg)}</li>`).join('')}</ul>`:''}
      <p class="hint">${inside?'使用此请求会清空当前认证并替换地址、方法、请求头和正文。':'确认后进入任务编辑器，检查内容后再保存。'}</p>`;
    const convert=$('#asBackup',d);
    if(convert)convert.onclick=()=>{
      const spec=template('backup');
      spec.action.request.url=draft.backupServer+'/api/backup';
      spec.imported=true;
      d.close();area.value='';editor(ctx,spec);
    };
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
      area.value=new TextDecoder('utf-8',{fatal:true}).decode(await f.arrayBuffer());
      error.textContent='';
    }catch(err){error.textContent=err.message}
  };
  $('#parse').onclick=()=>guarded($('#parse'),async()=>{
    try{
      if(!area.value.trim())throw new Error('请粘贴请求或选择文件');
      if(new Blob([area.value]).size>8*1024*1024)throw new Error('内容超过 8 MiB');
      const parsed=await ctx.api('/capture','POST',area.value,true);
      if(!area.isConnected)return;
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
  $('#openDefinition').onclick=()=>guarded($('#openDefinition'),async()=>{
    try{
      const f=$('#definitionFile').files[0];
      if(!f || f.size>2*1024*1024)throw new Error('请选择 2 MiB 以内的 JSON 任务文件');
      const data=JSON.parse(await f.text());
      const spec=await ctx.api('/definition','POST',data);
      if(!d.open)return;
      d.close();editor(ctx,{...spec,enabled:false,imported:true});
    }catch(err){$('#definitionError').textContent=err.message}
  });
}

export function template(id) {
  const base={enabled:false,trigger:{type:'manual',zone}};
  const samples={
    daily:{name:'工作日接口检查',trigger:{type:'cron',cron:'0 9 * * 1-5',zone},
      action:{type:'http',request:{method:'GET',url:'https://example.invalid/health',expect:'200'}}},
    report:{name:'每日文件下载',trigger:{type:'daily',clock:'18:00',zone},
      action:{type:'http',request:{url:'https://example.invalid/report.csv'},output:{type:'file',saveAs:'report-{{date}}.csv',maxMB:64}}},
    split:{name:'大文件分片下载',policy:{timeout:3600},action:{type:'http',request:{
      method:'GET',url:'https://example.invalid/releases/archive.zip'},output:{type:'file',saveAs:'archive-{{date}}.zip',maxMB:1024,connections:4,chunkMB:4,partRetries:2}}},
    backup:{name:'Bitwarden-go 密文备份',trigger:{type:'interval',every:1800,zone},policy:{timeout:300,retries:2,backoff:30},
      action:{type:'http',request:{method:'GET',url:'',expect:'200'},auth:{type:'bitwarden-go',secretRef:'{{secret.BW_BACKUP}}'},output:{type:'archive',maxMB:128,keep:0}}},
    archive:{name:'接口响应归档',trigger:{type:'daily',clock:'21:00',zone},
      action:{type:'http',request:{method:'GET',url:'https://example.invalid/data.json',expect:'200'},output:{type:'archive',maxMB:128}}},
    feed:{name:'内容订阅',trigger:{type:'interval',every:1800,zone},
      action:{type:'http',request:{method:'GET',url:'https://example.invalid/feed'},processor:{type:'feed'},output:{type:'inbox',firstLimit:20}}},
    list:{name:'版本更新订阅',trigger:{type:'interval',every:3600,zone},policy:{successEvent:'releases.new',successData:'count'},
      action:{type:'http',request:{method:'GET',url:'https://example.invalid/releases.json'},processor:{type:'json-list',items:'/data/items',id:'/id',title:'/title',url:'/url',published:'/published',summary:'/summary'},output:{type:'inbox',baseline:true,firstLimit:20}}},
    version:{name:'查询最新文件版本',trigger:{type:'daily',clock:'07:00',zone},
      policy:{successEvent:'version.ready',successData:'json',jsonPointer:'/data/version',onlyOnChange:true},
      action:{type:'http',request:{method:'GET',url:'https://example.invalid/metadata'}}},
    versionFile:{name:'按版本下载文件',trigger:{type:'event',event:'version.ready',zone},policy:{timeout:1200},
      action:{type:'http',request:{method:'GET',url:'https://example.invalid/archive?version={{url:event_data}}'},output:{type:'file',saveAs:'release-{{run_id}}.zip',maxMB:512,connections:4,chunkMB:4,partRetries:2}}},
    json:{name:'发送 JSON 通知',params:{message:'任务完成'},
      action:{type:'http',request:{method:'POST',url:'https://example.invalid/notify',headers:[{name:'Content-Type',value:'application/json'}],body:'{\n  "message": {{json:message}}\n}'}}},
    event:{name:'定时发送事件',trigger:{type:'interval',every:3600,zone},
      action:{type:'event',event:{name:'report.ready',data:'{{date}}'}}},
    local:{name:'查看磁盘空间',action:{type:'command',program:{path:'/usr/bin/df',args:['-h','/'],logOutput:true}}},
    script:{name:'处理事件数据',trigger:{type:'event',event:'report.ready',zone},
      action:{type:'script',program:{path:'/bin/sh',script:'printf \'事件数据 %s\\n\' "$1"',args:['{{event_data}}'],logOutput:true}}}
  };
  return {...base,...samples[id]};
}
