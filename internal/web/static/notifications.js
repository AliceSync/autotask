import { setFieldText, fieldText, $, $$, esc, icon, options, inputAttr, modal, ask, cancelBtn, guarded, toast } from './ui.js';
import { networkFields, readNetwork, mountNetwork, mountVault, netBrief, vaultField, refOf, saveSettings, globalNetwork } from './network.js';

const providers={ntfy:'ntfy',bark:'Bark',gotify:'Gotify',webhook:'JSON Webhook'};
export const conditions={success:'执行成功',failure:'失败或超时',cancelled:'手动取消',items:'订阅有新增'};
const variables={task:'任务名称',status:'结果',time:'完成时间',duration:'耗时',attempts:'尝试次数',added:'新增条数',http_status:'HTTP 状态码',bytes:'字节数',source:'触发来源',task_id:'任务 ID',run_id:'运行 ID'};
const btn=(id,label,pic,primary=false)=>`<button type="button" data-setting="${id}" class="btn ${primary?'primary':''}">${icon(pic,16)}${label}</button>`;
const short=(channel)=>providers[channel.type]||channel.type;
const byId=(id,root)=>$('#'+id,root);
function chooseChannels(items,ids){
  const present=new Set(items.map(c=>c.id));
  const options=[...items,...ids.filter(id=>!present.has(id)).map(id=>({id,type:'请重新选择',name:'未绑定的渠道'}))];
  return options.length?options.map(c=>`<label class="channel-choice"><input type="checkbox" data-channel-id="${esc(c.id)}" ${ids.includes(c.id)?'checked':''}>
    <span>${esc(c.name)}<small>${esc(short(c))}</small></span></label>`).join(''):
    '<p class="hint">先添加一个接收通知的渠道。</p>';
}
export function policySummary(options,rule){
  const global=!rule?.mode||rule.mode==='inherit';
  if(global)rule=options.notify;
  if(rule?.mode!=='custom')return global?'全局未开启推送':'此任务不推送';
  const names=(rule.channels||[]).map(k=>options.channels?.find(c=>c.id===k)?.name||'待绑定').join('、');
  return (global?'继承全局 · ':'')+rule.on.map(k=>conditions[k]).join('、')+' → '+names;
}
export function noticePanel(ctx,rule={},global=false){
  const modes={...(global?{}:{inherit:'跟随全局'}),off:global?'默认关闭':'此任务不推送',custom:global?'默认推送':'自定义推送'};
  const mode=rule.mode||(global?'off':'inherit');
  return `<div class="stack" data-notice>
    <div class="note">${icon('send',17)}<span>${global?'适用于所有选择「跟随全局」的任务，已有独立设置的任务不受影响。':'默认设置  '+esc(ctx.state.settings.notify?.mode==='custom'?policySummary(ctx.state.settings,ctx.state.settings.notify):'未开启推送')+'。可为此任务单独选择接收渠道和通知条件。'}</span></div>
    <label>${global?'全局通知':'推送方式'}<select data-n="mode">${options(modes,mode)}</select></label>
    <div data-notice-custom class="stack" ${mode!=='custom'?'hidden':''}>
      <div><div class="field-head"><strong>接收渠道</strong><button type="button" class="text-btn" data-new-channel>${icon('plus',15)} 添加渠道</button></div>
        <div class="channel-choices" data-choices>${chooseChannels(ctx.state.settings.channels||[],rule.channels||[])}</div></div>
      <div><h3>什么时候推送</h3>
        <div class="notice-events">${Object.entries(conditions).map(([key,label])=>`<label class="check"><input data-n-event="${key}" type="checkbox" ${(rule.on||['failure']).includes(key)?'checked':''}>${label}</label>`).join('')}</div>
        <p class="hint">每个渠道每次执行最多推送一次。只希望收到订阅更新时，请勾选「订阅有新增」并取消「执行成功」。</p>
      </div>
      <div class="stack notice-copy">
        <label>标题 <small>可选</small><input data-n="title" placeholder="AutoTask · {{status}}" ${inputAttr(rule.title)} maxlength="240"></label>
        <label>正文 <small>可选</small><textarea data-n="message" placeholder="留空使用任务名、状态、耗时和尝试次数" maxlength="2048" rows="3"></textarea></label>
        <div class="chips">${Object.entries(variables).map(([k,v])=>`<button type="button" class="chip" data-insert="${k}" title="{{${k}}}">${v}</button>`).join('')}</div>
        <p class="hint">点选变量插入最后编辑的位置。仅发送运行元数据，不含请求参数、响应正文和原始错误。通知模板会随配置保存，请勿输入密钥。</p>
      </div>
    </div>
    <div class="route-explain">${icon('info',16)}<span>默认沿用本次任务的代理和 DNS。渠道可以单独设置网络。端点返回的发送结果可在运行详情查看。</span></div>
  </div>`;
}
const selected=(key,root)=>$$('['+key+']:checked',root).map(n=>n.getAttribute(key));
export function readNotice(root){
  const box=$('[data-notice]',root),get=k=>$('[data-n="'+k+'"]',box).value;
  const mode=get('mode');
  if(mode==='inherit')return undefined;
  if(mode==='off')return {mode};
  const channels=selected('data-channel-id',box),on=selected('data-n-event',box);
  if(!channels.length||!on.length)throw new Error('请至少选择一个接收渠道和一种通知条件');
  return {mode,channels,on,title:get('title').trim(),message:fieldText($('[data-n="message"]',box))};
}
export function mountNotice(ctx,root,newSettings,rule){
  const box=$('[data-notice]',root);
  const mode=$('[data-n="mode"]',box);
  mode.onchange=()=>$('[data-notice-custom]',box).hidden=mode.value!=='custom';
  let area=$('[data-n="message"]',box);
  setFieldText(area,rule?.message);
  $$('[data-n="message"],[data-n="title"]',box).forEach(el=>el.onfocus=()=>{area=el});
  $$('[data-insert]',box).forEach(b=>b.onclick=()=>{
    area.setRangeText('{{'+b.dataset.insert+'}}',area.selectionStart,area.selectionEnd,'end');
    area.dispatchEvent(new Event('input',{bubbles:true}));area.focus();
  });
  $('[data-new-channel]',box).onclick=()=>channelForm(ctx,null,id=>{
    if(!box.isConnected)return;
    const ids=selected('data-channel-id',box);
    $('[data-choices]',box).innerHTML=chooseChannels(ctx.state.settings.channels||[],[...ids,id]);
    box.dispatchEvent(new Event('input',{bubbles:true}));
    newSettings?.();
  });
}

function defaultForm(ctx){
  let settings=ctx.state.settings;
  const dialog=$('#modal');
  modal(dialog,'全局推送规则',`<form id="noticeForm" data-draft class="modal-body stack" autocomplete="off">${noticePanel(ctx,settings.notify||{},true)}<p class="error" role="alert"></p></form>`,
    cancelBtn+'<button class="btn primary" id="saveDefault" form="noticeForm">保存规则</button>','medium');
  const form=$('#noticeForm');
  mountNotice(ctx,form,()=>{settings=ctx.state.settings},settings.notify);
  form.onsubmit=e=>{
    e.preventDefault();
    guarded($('#saveDefault'),async()=>{
      try{
        await saveSettings(ctx,{...settings,notify:readNotice(form)});
        dialog.close();toast('全局通知设置已保存');
      }catch(e){$('.error',form).textContent=e.message}
    });
  };
}

const urls={ntfy:'https://ntfy.sh/',bark:'https://api.day.app/push',gotify:'https://notify.example.invalid/message',webhook:'https://api.example.invalid/hooks/events'};
const providerNotes={
  ntfy:'使用 JSON 发布到 ntfy 服务根地址。公共主题可能被其他人订阅，建议用访问控制或独立随机主题。',
  bark:'填写 Bark 服务根地址或 /push。设备密钥只放在 HTTPS 请求正文中。',
  gotify:'填写 Gotify 服务根地址或 /message。应用令牌会通过 X-Gotify-Key 发送。',
  webhook:'POST 发送包含 title、message、task_id、run_id 和 status 的 JSON。带有令牌的完整地址请保存在密钥库。'
};
function channelForm(ctx,existing,created){
  const settings=ctx.state.settings,d=$('#channelDialog');
  const c=existing||{id:crypto.randomUUID(),name:'',type:'ntfy'};
  const channelTypes=Object.entries(providers);
  const body=`<form id="channelForm" data-draft class="modal-body stack" autocomplete="off" novalidate>
    <div><h3>推送服务</h3>
      <div class="kind-grid providers">${channelTypes.map(([k,label])=>`<button type="button" data-provider="${k}">${label}</button>`).join('')}</div>
    </div>
    <div class="note">${icon('info',17)}<span id="providerHint"></span></div>
    <label>渠道名称<input maxlength="60" id="channelName" ${inputAttr(c.name)} placeholder="例如 我的手机"></label>
    <label id="secretEndpointChoice" class="check"><input type="checkbox" id="secretEndpoint" ${c.urlRef?'checked':''}>从密钥库读取完整 Webhook 地址</label>
    <label id="channelURLField">HTTPS 服务地址<input id="channelURL" type="text" class="mono" spellcheck="false" ${inputAttr(c.url)}></label>
    <div id="endpointField">${vaultField(ctx,'channelURLKey','地址密钥',c.urlRef)}</div>
    <div class="stack" id="topicFields">
      <label class="check"><input type="checkbox" id="privateTopic" ${c.topicRef?'checked':''}>使用密钥库中的私有主题名</label>
      <label id="topicField">ntfy 主题<input class="mono" maxlength="64" id="topicName" ${inputAttr(c.topic)} placeholder="my-events"></label>
      <div id="topicKeyField">${vaultField(ctx,'channelTopicKey','主题密钥',c.topicRef)}</div>
    </div>
    <div class="cols">
      ${vaultField(ctx,'pushKey','渠道密钥',c.secretRef,'未选择密钥')}
      <label id="groupField">分组 <small>可选</small><input id="barkGroup" ${inputAttr(c.group)} placeholder="AutoTask"></label>
      <label id="priorityField">优先级<input id="pushPriority" type="number" min="0" max="10" ${inputAttr(c.priority??0)}></label>
      <label id="pushHeaderField">密钥头名 <small>可选</small><input class="mono" id="pushHeader" ${inputAttr(c.header)} placeholder="默认 Authorization · Bearer"></label>
    </div>
    <p id="pushPriorityNote" class="hint"></p>
    <div id="hookPayload" class="stack">
      <label>JSON 正文模板 <small>可选</small>
        <textarea rows="4" class="mono" id="hookBody" maxlength="8192" spellcheck="false" placeholder='{"text":{{json:content}}}'></textarea>
      </label>
      <div class="chips"><button type="button" class="chip" data-payload="text">单个 text 字段</button>
        <button type="button" class="chip" data-payload="content">单个 content 字段</button>
        <button type="button" class="chip" data-payload="nested">嵌套文本消息</button>
        <button type="button" class="chip" data-payload="default">恢复默认</button></div>
      <p class="hint">留空使用默认字段。可放入 {{json:content}}（标题和正文）、{{json:title}}、{{json:message}}、{{json:status}}、{{json:task_id}} 和 {{json:run_id}}。变量自动转义，请勿再加引号。模板明文保存，勿填写令牌。</p>
    </div>
    <details class="fold" ${c.network&&[c.network.proxy?.mode,c.network.dns?.mode].some(k=>k&&k!=='inherit')?'open':''}>
      <summary>${icon('http',17)} 渠道网络 <small id="pushNetBadge"></small>${icon('down',16)}</summary>
      ${networkFields(ctx,c.network,'channel')}
    </details>
    <details class="fold"><summary>${icon('send',16)} 试推送 <small>可选，不运行任务</small>${icon('down',16)}</summary>
      <div class="stack">
        <label>模拟来源网络<select id="pushTask" data-transient>${options(Object.fromEntries([['','使用实例设置'],...ctx.state.tasks.map(t=>[t.id,t.name])]),'')}</select></label>
        <p class="hint">仅模拟选定任务的网络设置。确认后会向当前草稿的接收方发送一条真实的固定测试消息。</p>
        <div class="field-head"><button type="button" id="testPush" class="btn">${icon('send',16)}发送测试消息</button><span id="pushResult" role="status"></span></div>
      </div>
    </details>
    <p class="error" id="pushError" role="alert"></p>
  </form>`;
  modal(d,existing?'编辑推送渠道':'添加推送渠道',body,cancelBtn+'<button id="channelSave" class="btn primary" form="channelForm">保存渠道</button>','medium');
  d.addEventListener('close',()=>{if(!d.open)d.replaceChildren()},{once:true});
  const form=$('#channelForm',d),el=k=>byId(k,form),v=k=>el(k).value.trim();
  const show=(id,visible)=>{el(id).hidden=!visible};
  setFieldText(el('hookBody'),c.payload);
  let type=c.type;
  function update(){
    const ntfy=type==='ntfy',bark=type==='bark',gotify=type==='gotify',hook=type==='webhook';
    const privateURL=hook&&el('secretEndpoint').checked;
    $$('[data-provider]',form).forEach(b=>b.setAttribute('aria-pressed',String(b.dataset.provider===type)));
    el('providerHint').textContent=providerNotes[type];
    el('channelURL').placeholder=urls[type];
    show('secretEndpointChoice',hook);show('endpointField',privateURL);show('channelURLField',!privateURL);
    show('groupField',bark);show('topicFields',ntfy);
    show('topicField',!el('privateTopic').checked);show('topicKeyField',el('privateTopic').checked);
    show('priorityField',ntfy||gotify);show('pushHeaderField',hook);show('hookPayload',hook);
    el('pushPriority').max=ntfy?5:10;
    show('pushPriorityNote',ntfy||gotify);
    el('pushPriorityNote').textContent=ntfy?'ntfy 优先级 1–5，填 0 由服务决定。':'Gotify 优先级 0–10。';
    $('label[for=pushKey]',form).textContent={bark:'Bark 设备密钥',gotify:'Gotify 应用令牌',ntfy:'访问令牌 · 可选',webhook:'请求密钥 · 可选'}[type];
    el('pushNetBadge').textContent=channelRoute({network:{proxy:{mode:el('channelProxy').value},dns:{mode:el('channelDNS').value}}});
  }
  const samples={text:'{"text":{{json:content}}}',content:'{"content":{{json:content}}}',nested:'{"msgtype":"text","text":{"content":{{json:content}}}}',default:''};
  $$('[data-payload]',form).forEach(btn=>btn.onclick=async()=>{
    const field=el('hookBody'),raw=samples[btn.dataset.payload];
    if(field.value===raw)return;
    if(field.value.trim()&&!await ask('替换正文模板','将替换当前填写的 JSON 正文。','替换'))return;
    if(!form.isConnected)return;
    field.value=raw;field.dispatchEvent(new Event('input',{bubbles:true}));field.focus();
  });
  $$('[data-provider]',form).forEach(b=>b.onclick=()=>{
    if(type===b.dataset.provider)return;
    type=b.dataset.provider;
    for(const k of ['channelURL','channelURLKey','pushKey','channelTopicKey','pushHeader','topicName','hookBody'])el(k).value='';
    el('secretEndpoint').checked=false;el('pushPriority').value='0';
    el('pushResult').textContent='';el('pushError').textContent='';update();
  });
  form.addEventListener('input',e=>{
    el('pushResult').textContent='';el('pushError').textContent='';
    if(['channelURL','secretEndpoint','channelURLKey'].includes(e.target.id)){
      if(v('pushKey')||v('channelTopicKey'))toast('接收地址已变更，请重新选择推送密钥');
      el('pushKey').value='';el('channelTopicKey').value='';
    }
    update();
  });
  mountNetwork(ctx,form);mountVault(ctx,form);update();
  function read(){
    const config={id:c.id,type,name:v('channelName')||providers[type],network:readNetwork(form),secretRef:refOf(v('pushKey'))};
    if(type==='webhook'&&el('secretEndpoint').checked){
      if(!v('channelURLKey'))throw new Error('请选择地址密钥');
      config.urlRef=refOf(v('channelURLKey'));
    }else{
      config.url=v('channelURL');
      if(!config.url)throw new Error('请填写 HTTPS 地址并核对接收方');
    }
    if(type==='ntfy'){
      if(el('privateTopic').checked)config.topicRef=refOf(v('channelTopicKey'));
      else config.topic=v('topicName');
    }
    if(['ntfy','gotify'].includes(type))config.priority=Number(v('pushPriority'));
    if(type==='bark')config.group=v('barkGroup');
    if(type==='webhook'){config.header=v('pushHeader');config.payload=fieldText(el('hookBody'))}
    return config;
  }
  el('testPush').onclick=()=>guarded(el('testPush'),async()=>{
    try{
      const channel=read(),taskId=v('pushTask');
      if(!await ask('确认试推送','将发送一条真实测试通知至「'+channel.name+'」。'+(channel.url||'地址取自所选密钥。'),'发送测试'))return;
      if(!form.isConnected)return;
      el('pushResult').textContent='正在发送…';
      const r=await ctx.api('/notifications/test','POST',{channel,taskId});
      if(!form.isConnected)return;
      el('pushResult').textContent=r.state==='sent'?'服务已接受 · HTTP '+r.http:'';
      if(r.error)el('pushError').textContent=r.error;
    }catch(err){el('pushResult').textContent='';el('pushError').textContent=err.message}
  });
  form.onsubmit=e=>{
    e.preventDefault();
    guarded($('#channelSave',d),async()=>{
      try{
        const entry=read(),channels=[...(settings.channels||[])];
        if(existing)channels[channels.findIndex(it=>it.id===entry.id)]=entry;
        else channels.push(entry);
        if(existing&&JSON.stringify(existing)!==JSON.stringify(entry)&&!await ask('保存渠道更改','所有使用此渠道的任务会在下次入队时应用新设置。请核对接收方和凭据。','保存更改'))return;
        if(!form.isConnected)return;
        await saveSettings(ctx,{...settings,channels});
        d.close();created?.(entry.id);toast('通知渠道已保存');
      }catch(e){el('pushError').textContent=e.message}
    });
  };
}


function channelRoute(c){
  const p=c.network?.proxy?.mode||'inherit',d=c.network?.dns?.mode||'inherit';
  if(p===d&&p==='inherit')return '跟随任务';
  if(p===d&&p==='global')return '使用全局';
  const proxy={inherit:'任务代理',global:'全局代理',direct:'直连',custom:'自定义代理'};
  const dns={inherit:'任务 DNS',global:'全局 DNS',system:'系统 DNS',doh:'DoH'};
  return proxy[p]+' / '+dns[d];
}
const deliveryState={sent:'服务已接受',queued:'等待推送',failed:'发送失败',skipped:'已跳过',interrupted:'已中断'};
function noticeStatus(d){
  if(!d)return '<small>暂无记录</small>';
  const color=d.state==='sent'?'success':d.state==='queued'?'queued':'failed';
  return `<span class="badge ${color}">${esc(deliveryState[d.state]||d.state)}</span>`;
}
export function deliverySummary(r){
  const list=r?.notifications?.deliveries;
  if(!list?.length)return '';
  const pending=list.filter(d=>d.state==='queued').length,ok=list.filter(d=>d.state==='sent').length;
  const bad=list.length-ok-pending;
  const text=bad?bad+' 条未送达':pending?'待推送 '+pending:'推送已接受 '+ok;
  return `<small class="mini-progress ${bad?'delivery-issue':''}">${icon('send',12)} ${text}</small>`;
}
export function deliveryDetails(r){
  const list=r?.notifications?.deliveries;
  if(!list?.length)return '';
  return `<section class="transfer-box"><h3>${icon('send',16)} 通知结果</h3>
    ${list.map(d=>`<div class="delivery-row"><strong>${esc(d.name)}</strong>${d.http?'<small>HTTP '+esc(d.http)+'</small>':''}
      ${noticeStatus(d)}${d.error?'<p class="error">'+esc(d.error)+'</p>':''}</div>`).join('')}
    <p class="hint">服务接受消息后由接收方完成投递。通知状态独立记录，不改变任务结果。</p></section>`;
}
function channelRow(c,history){
  let host='从密钥库读取地址';
  if(c.url)try{host=new URL(c.url).host}catch{host='请核对地址'}
  return `<div class="channel-row">
    <div class="provider-logo ${esc(c.type)}">${icon(c.type==='webhook'?'http':'send',19)}</div>
    <div class="channel-data"><strong>${esc(c.name)}</strong><small>${esc(short(c))} · ${esc(host)}</small></div>
    <span class="route-label">${esc(channelRoute(c))}</span>
    <div class="last-push">${noticeStatus(history.find(v=>v.id===c.id))}</div>
    <div class="actions">
      <button type="button" class="icon-btn" aria-label="编辑 ${esc(c.name)}" title="编辑与试推送" data-change-channel="${esc(c.id)}">${icon('edit',17)}</button>
      <button type="button" class="icon-btn" aria-label="删除 ${esc(c.name)}" title="删除渠道" data-drop-channel="${esc(c.id)}">${icon('trash',17)}</button>
    </div>
  </div>`;
}
export function renderNetwork(ctx,stage,heading){
  const {settings,runs,tasks}=ctx.state;
  const {channels=[],network,notify}=settings;
  const history=runs.flatMap(r=>r.notifications?.deliveries||[]);
  const global=notify?.mode==='custom'?policySummary(settings,notify):'默认关闭';
  const inherited=tasks.filter(t=>!t.notify?.mode||t.notify.mode==='inherit').length;
  stage.innerHTML=heading+`<div class="routing-page stack">
    <div class="cols routing-cards">
      <section class="card padded">
        <div class="field-head"><h2>${icon('http',20)} 全局网络</h2>${btn('network','配置','sliders')}</div>
        <strong class="setting-value">${esc(netBrief(network))}</strong>
        <p class="hint">网络任务可分别覆盖代理和 DNS。认证、分片及重试沿用同一组设置。本机程序可按需开启。</p>
      </section>
      <section class="card padded">
        <div class="field-head"><h2>${icon('send',19)} 全局推送</h2>${btn('default','配置','sliders')}</div>
        <strong class="setting-value">${esc(global)}</strong>
        <p class="hint">${inherited} 个任务跟随全局规则。可在任务编辑器里单独关闭或选择其他渠道和条件。</p>
      </section>
    </div>
    <section class="card channels-card">
      <div class="field-head"><h2>推送渠道 <small>${channels.length}</small></h2>${btn('add','添加渠道','plus',true)}</div>
      ${channels.length?`<div class="channel-list">
        <div class="channel-heading"><span>名称与服务</span><span>网络配置</span><span>最近记录</span></div>
        ${channels.map(c=>channelRow(c,history)).join('')}</div>`:
        `<div class="channel-welcome"><div class="provider-logo">${icon('send',24)}</div>
          <h3>添加第一个通知渠道</h3><p>可接入 ntfy、Bark、Gotify 或自定义 JSON Webhook。</p>
          <p>保存后，在全局规则或单个任务中勾选渠道和推送条件。</p></div>`}
    </section>
    <div class="note">${icon('shield',18)}<span>每个渠道默认跟随来源任务的代理与 DNS，也能固定走全局网络、直连或自定义。保存不发送消息，试推送需要单独确认。</span></div>
  </div>`;
  $('[data-setting="network"]',stage).onclick=()=>globalNetwork(ctx);
  $('[data-setting="default"]',stage).onclick=()=>defaultForm(ctx);
  $('[data-setting="add"]',stage).onclick=()=>channelForm(ctx);
  $$('[data-change-channel]',stage).forEach(b=>b.onclick=()=>channelForm(ctx,channels.find(c=>c.id===b.dataset.changeChannel)));
  $$('[data-drop-channel]',stage).forEach(b=>b.onclick=()=>guarded(b,async()=>{
    const id=b.dataset.dropChannel,c=channels.find(c=>c.id===id);
    if(notify?.channels?.includes(id)||tasks.some(t=>t.notify?.channels?.includes(id)))throw new Error('请先在全局推送和相关任务中取消使用此渠道');
    if(!await ask('删除渠道','确定删除「'+c.name+'」？密钥库中的凭据将保留。','删除渠道',true))return;
    await saveSettings(ctx,{...settings,channels:channels.filter(c=>c.id!==id)});
    toast('推送渠道已删除');
  }));
}
