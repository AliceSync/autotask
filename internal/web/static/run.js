import { $, $$, esc, icon, types, typeIcon, modal, cancelBtn, guarded, toast, fieldText, setFieldText } from './ui.js';
import { credentialSummary } from './credentials.js';
import { describeRule } from './signing.js';
import { netBrief } from './network.js';
import { conditions } from './notifications.js';

const block=(label,value)=>`<div class="result-block"><small>${esc(label)}</small><code dir="auto">${esc(value)}</code></div>`;
const note=text=>`<p class="review-note">${esc(text)}</p>`;
const code=(label,value)=>`<div><h3>${esc(label)}</h3><pre class="console">${esc(value)}</pre></div>`;
const dataLabels={run_id:'运行 ID',http_status:'HTTP 状态码',file:'相对路径',sha256:'文件 SHA-256',json:'响应字段',count:'新增条数',
  items:'新条目 JSON',first_title:'首条标题',first_link:'首条链接',first_attachment:'首条附件地址'};

function outputPreview(ctx,task,op,checkpoint){
  const o=op.output||{},root=ctx.state.directory;
  let html='';
  if(o.type==='inbox'){
    const processor=op.processor.type==='feed'?'RSS / Atom / JSON Feed':JSON.stringify(op.processor,null,2);
    return block('订阅收件箱',processor+'\n'+(o.baseline?'首次仅建立基准':'首次最多收录 '+o.firstLimit+' 条')+' · 有新增时触发成功联动\n包含  '+(o.include||'全部')+'\n排除  '+(o.exclude||'无'))+
      note('仅收录条目，不访问文章和附件。');
  }
  if(o.type!=='file'&&o.type!=='archive')return '';
  if(o.type==='file')html+=block('下载目标',root+'/downloads/'+o.saveAs);
  else html+=block('版本归档',root+'/archives/'+(task.id||'任务ID')+'/时间-运行ID/'+(o.saveAs||'payload.bin')+'\n'+(o.keep?'保留最近 '+o.keep+' 份':'保留全部版本'));
  const checks=['每份上限 '+o.maxMB+' MiB'];
  if(o.minBytes)checks.push('至少 '+o.minBytes+' 字节');
  if(o.mediaType)checks.push(o.mediaType);
  if(o.sha256)checks.push('SHA-256  '+o.sha256);
  html+=note(checks.join(' · '));
  const policy={strict:'条件不足则失败',range:'允许缺少版本标记'};
  if(o.connections>1)html+=block('分片下载',`单文件最多 ${o.connections} 条连接 · 每片 ${o.chunkMB} MiB · 单片重试 ${o.partRetries||0} 次\n实例连接上限 ${ctx.state.limits.connections} · ${policy[o.rangePolicy]||'条件不足时回退到单连接'}`);
  if(o.resume&&checkpoint)html+=note('已有分片缓存，将在复核文件版本和分片后尝试复用。');
  return html;
}

function events(checked,policy){
  const rows=[];
  if(policy.successEvent){
    const source=dataLabels[policy.successData||'run_id']||policy.successData;
    rows.push('成功 → '+policy.successEvent+' · '+source+(policy.jsonPointer?' '+policy.jsonPointer:'')+(policy.onlyOnChange?' · 仅变化时发送':''));
  }
  if(policy.failureEvent)rows.push('失败 → '+policy.failureEvent+' · 运行 ID');
  for(const target of checked.subscribers||[]){
    rows.push(target.event+' → '+target.name+' · '+(types[target.type]?.[0]||target.type)+' · v'+target.revision);
  }
  if(!rows.length)return '';
  return block('事件联动',rows.join('\n'))+(checked.subscribers?.length?note('列出了当前启用的直接订阅者。实际分发以事件发生时的任务状态为准。'):'');
}

// Render draft checks and real manual-run previews through the same path.
// The backend supplies masked values and resolves both network layers.
export function inspection(ctx,task,checked,item){
  const op=checked.action,r=op.request,prog=op.program,a=op.auth;
  let html='';
  if(r){
    html+=block('执行目标',r.method+' '+r.url);
    if(a||op.identity)html+=block('请求认证',credentialSummary(op)+(a?.type==='hmac'?'\n'+describeRule(a.signing,checked.clockURL):''));
    if(checked.route)html+=block('实际网络',netBrief(checked.route,true));
    html+=outputPreview(ctx,task,op,item?.checkpoint);
    const headers=(r.headers||[]).map(h=>h.name+': '+h.value);
    const details=note('TLS · '+r.tls+'　成功状态码 · '+r.expect+'　'+(r.follow?'仅同源重定向':'不跟随重定向'))+
      (headers.length?code('请求头',headers.join('\n')):'')+(r.body?code('请求正文',r.body):'')+
      (r.contains?block('响应需包含',r.contains):'');
    html+=`<details class="fold" data-req-details ${task.id?'':'open'}><summary>${icon('http',16)}请求详情${icon('down',15)}</summary><div class="stack">${details}</div></details>`;
  }else if(prog){
    html+='<div class="warning">将以当前账户权限执行本机程序。请确认代码和参数来自可信来源。</div>';
    html+=block('程序及工作目录',prog.path+'\n'+(prog.dir||'/'))+(prog.script?code('脚本内容',prog.script):'')+
      block('独立参数',JSON.stringify(prog.args||[],null,2))+(prog.stdin?code('标准输入',prog.stdin):'');
    if(checked.route)html+=block('程序代理环境变量',netBrief(checked.route,true));
  }else{
    html+=block('发送事件',op.event.name)+(op.event.data?block('事件数据',op.event.data):note('本次事件数据为空。'));
  }
  if(checked.keys?.length)html+=note('引用密钥  '+checked.keys.join('、')+'。仅显示引用或 MASKED_名称。');
  html+=events(checked,task.policy);
  if(checked.notifications?.length){
    const when=(checked.noticeEvents||[]).map(k=>conditions[k]||k).join('、');
    html+=block('推送 · '+when,checked.notifications.map(d=>d.name+' · '+netBrief(d.network,true)).join('\n'));
  }else html+=note('本次不推送通知。');
  if(checked.warnings?.length)html+=`<ul class="warning review-warnings">${checked.warnings.map(w=>`<li>${esc(w)}</li>`).join('')}</ul>`;
  return html;
}

export function showRun(ctx,task,item,loadRecord){
  const d=$('#modal'),a=task.action,output=a.output||{},p=task.policy;
  const kind=output.type==='inbox'?'subscription':['archive','file'].includes(output.type)?'download':a.type;
  const title=output.type==='archive'?'版本归档':types[kind][0];
  const defaults=task.params||{},entries=Object.entries(defaults);
  const fields=entries.map(([name,value])=>`<label>${esc(name)}
    <textarea class="mono" data-param="${esc(name)}" rows="${Math.min(4,value.split(/\r\n?|\n/).length)}" spellcheck="false"></textarea></label>`).join('');
  modal(d,'立即运行',`<form id="runForm" data-draft autocomplete="off" class="modal-body stack">
    <div class="summary-line">${typeIcon(kind)}<div><strong>${esc(task.name)}</strong><small>${esc(title)} · v${task.revision} · 超时 ${p.timeout} 秒 · ${p.retries?'最多重试 '+p.retries+' 次':'不重试'}</small></div></div>
    ${fields?`<div class="run-params">
      <div class="field-head"><h3>本次参数</h3><button type="button" class="text-btn" id="resetParams" disabled>恢复默认值</button></div>
      <p class="review-note">仅用于本次运行。支持多行文本，修改不会写回任务。</p>${fields}</div>`:''}
    <div class="run-review">
      <div class="field-head"><h3>执行预览</h3><button id="checkRun" class="text-btn" type="button">${icon('refresh',14)}重新预检</button></div>
      <div id="reviewState" role="status"></div><div id="reviewContent" class="review-content"></div>
      <div id="reviewError" class="error" role="alert"></div>
    </div>
    <p class="hint">只运行一次，原有计划不变。预检不会联网或读取密钥值。时间以实际提交时为准。${task.trigger.type==='event'?'手动运行时不传入事件数据。':''}</p>
  </form>`,cancelBtn+'<button class="btn primary" form="runForm" id="runNow" disabled>'+icon('play',16)+'确认运行</button>','medium');
  const form=$('#runForm'),controls=$$('[data-param]',form),submit=$('#runNow'),check=$('#checkRun'),reset=$('#resetParams');
  const content=$('#reviewContent'),status=$('#reviewState'),error=$('#reviewError');
  const path='/tasks/'+task.id;
  const restore=()=>controls.forEach(el=>setFieldText(el,defaults[el.dataset.param]));
  const changes=()=>Object.fromEntries(controls.map(el=>[el.dataset.param,fieldText(el)]).filter(([name,value])=>defaults[name]!==value));
  let sequence=0,timer,review,expanded=false;
  const live=()=>form.isConnected&&d.open;
  function schedule(delay=0){
    clearTimeout(timer);
    const version=++sequence,params=changes();
    const count=Object.keys(params).length;
    if(reset)reset.disabled=!count;
    review=null;submit.disabled=true;check.disabled=true;
    if(content.firstChild)expanded=Boolean($('[data-req-details]',content)?.open);
    // Retain the preview height while typing so centered dialogs stay put.
    content.inert=true;error.textContent='';
    submit.innerHTML=icon('play',16)+'确认运行';
    status.textContent='正在按本次参数预检…';
    timer=setTimeout(async()=>{
      if(!live())return;
      try{
        const v=await ctx.api(path+'/preview','POST',{revision:task.revision,params});
        if(!live()||version!==sequence)return;
        if(!v.review||!v.runId)throw new Error('未获得预检结果，请重新预检');
        content.innerHTML=inspection(ctx,task,v,item);
        content.inert=false;
        if(expanded&&$('[data-req-details]',content))$('[data-req-details]',content).open=true;
        status.textContent=count?'已代入 '+count+' 项临时参数':'';
        review={key:v.review,id:v.runId,params:JSON.stringify(params)};
        submit.disabled=false;
      }catch(err){
        if(!live()||version!==sequence)return;
        status.textContent='';content.replaceChildren();content.inert=false;
        error.textContent=err.status===409||err.status===404?'任务已修改或删除，请关闭并重新打开。':err.message;
      }finally{
        if(live()&&version===sequence)check.disabled=false;
      }
    },delay);
  }
  restore();schedule();
  if(reset)reset.onclick=()=>{restore();form.dispatchEvent(new Event('draftchange',{bubbles:true}));schedule()};
  check.onclick=()=>schedule();
  form.oninput=()=>schedule(240);
  d.addEventListener('close',()=>{if(!live()){clearTimeout(timer);sequence++}},{once:true});
  form.onsubmit=e=>{
    e.preventDefault();
    if(!review||submit.disabled)return;
    const params=changes();
    if(review.params!==JSON.stringify(params)){schedule();return}
    guarded(submit,async()=>{
      const sent=review;
      let verified=false;
      try{
        const result=await ctx.api(path+'/run','POST',{revision:task.revision,params,review:sent.key});
        if(result.id!==sent.id)throw new Error('提交结果与预检编号不一致');
      }catch(err){
        if(!live())return;
        if(err.status&&err.status<500){
          review=null;submit.disabled=true;status.textContent='';error.textContent=err.message;
          error.scrollIntoView({block:'nearest'});return;
        }
        // A lost POST response doesn't tell us whether it was admitted.
        // Only read the exact proposed ID here, never auto-submit again.
        try{
          const rec=await ctx.api('/runs/'+encodeURIComponent(sent.id));
          verified=rec.id===sent.id&&rec.taskId===task.id&&rec.revision===task.revision;
        }catch{}
        if(!verified){
          if(!live())return;
          error.textContent='暂时无法核实提交结果。可重试同一次提交，或在历史中核对运行编号 '+sent.id+'。重新预检会生成新编号。';
          submit.textContent='重试同一提交';
          error.scrollIntoView({block:'nearest'});return;
        }
      }
      if(!live())return;
      d.close();toast(verified?'已核实任务已提交':'已提交执行');await ctx.refresh();
      if(!d.open)await loadRecord(sent.id);
    });
  };
}
