import { fieldText, setFieldText, $, $$, esc, icon, options, modal, guarded, copyText, cancelBtn, ask } from './ui.js';
import { profiles } from './signing-presets.js';

const presetNames={api:'通用 API',webhook:'Webhook 正文',combined:'单头签名',custom:'自定义规则'};
const algorithms={sha256:'HMAC-SHA256',sha384:'HMAC-SHA384',sha512:'HMAC-SHA512'};
const keys={text:'UTF-8 文本',hex:'Hex',base64:'Base64'};
const encodings={hex:'小写 Hex','hex-upper':'大写 Hex',base64:'Base64',base64url:'Base64URL · 无填充'};
const times={unix:'Unix 秒',unix_ms:'Unix 毫秒',rfc3339:'RFC 3339 · UTC'};
const nonces={hex:'32 位小写 Hex',base64url:'Base64URL · 无填充',uuid:'UUID v4'};
const tokens={
  timestamp:'时间戳',nonce:'一次性随机数',method:'大写 HTTP 方法',target:'转义路径及原始查询串',
  host:'主机及显式端口',path:'转义后的路径',query:'原始查询串，省略问号',body:'请求正文',
  body_sha256:'正文 SHA-256 小写 Hex',content_type:'首个 Content-Type 值',range:'当前 Range 值'
};
const fields=['algorithm','keyEncoding','encoding','signatureHeader','signatureValue','message','clockPath','clockPointer',
  'clockUnit','timestampFormat','timestampHeader','nonceFormat','nonceHeader'];
const id=key=>'sig'+key[0].toUpperCase()+key.slice(1);
const select=(key,label,list)=>`<label>${label}<select id="${id(key)}">${options(list,'')}</select></label>`;
const text=(key,label,sample='',limit=128)=>`<label>${label}<input id="${id(key)}" class="mono" spellcheck="false" maxlength="${limit}" placeholder="${sample}"></label>`;
const action=(key,label,pic)=>`<button type="button" id="${id(key)}" class="text-btn">${icon(pic,15)}${label}</button>`;
export const sameRule=(a={},b={})=>fields.every(key=>(a[key]||'')===(b[key]||''));
const keyOf=r=>Object.keys(profiles).find(k=>sameRule(profiles[k],r))||'custom';
const title=r=>`${algorithms[r.algorithm]} · ${encodings[r.encoding]}`;

export function describeRule(r,clockURL=''){
  const lines=[title(r)+' · 密钥按 '+keys[r.keyEncoding]+' 读取'];
  if(r.clockPath)lines.push('同源对时  GET '+(clockURL||(r.clockPath.startsWith('/')?r.clockPath:'./'+r.clockPath))+'  '+r.clockPointer+' · '+(r.clockUnit==='ms'?'毫秒':'秒'));
  if(r.timestampFormat)lines.push((r.timestampHeader||'头内时间戳')+' ← '+(r.clockPath?'对时后':'本机')+' · '+times[r.timestampFormat]);
  if(r.nonceFormat)lines.push((r.nonceHeader||'头内随机数')+' ← '+nonces[r.nonceFormat]);
  lines.push(r.signatureHeader+' ← '+(r.signatureValue||'{{signature}}').replace('{{signature}}','[签名]'),'',r.message);
  return lines.join('\n');
}

export function signingPanel(){
  return `<section class="sign-panel" id="sigPanel" hidden>
    <div class="sign-tools">
      <label>签名预设<select id="sigPreset" data-transient>${options(presetNames,'api')}</select></label>
      <div class="sign-ops">${action('exchange','规则 JSON','script')}${action('try','试算样例','pulse')}</div>
    </div>
    <p class="sign-caption" id="sigCaption"></p>
    <details id="sigDetails" class="fold">
      <summary>${icon('sliders',16)}<span id="sigDetailsTitle">编辑签名规则</span><small id="sigCurrent"></small>${icon('down',15)}</summary>
      <div><fieldset id="sigConfig" class="stack">
        <div class="cols sig-three">
          ${select('algorithm','算法',algorithms)}${select('keyEncoding','密钥编码',keys)}${select('encoding','结果编码',encodings)}
        </div>
        <div>
          <div class="field-head"><label for="sigMessage">签名原文</label><small>保留空格和 LF 换行</small></div>
          <textarea rows="5" id="sigMessage" class="mono" spellcheck="false" maxlength="4096"></textarea>
          <div class="chips" id="sigTokens">${Object.entries(tokens).map(([k,v])=>`<button type="button" class="chip mono" title="${v}" data-sig-token="${k}">${k}</button>`).join('')}</div>
          <p class="hint">点变量插入到光标处。target 保留路径、问号和原始查询串。body_sha256 为小写 Hex。正文已展开任务参数。不要粘贴密钥。</p>
        </div>
        <div class="cols">
          ${text('signatureHeader','签名头名称','X-Signature')}
          ${text('signatureValue','签名头值模板','{{signature}}',512)}
        </div>
        <p class="hint">默认只写入 {{signature}}。可填 <code>HMAC {{signature}}</code> 或 <code>t={{timestamp}},v1={{signature}}</code>。已合并到签名头的时间或随机数，可留空对应的独立头名。</p>
        <div id="sigTimeBox" class="stack">
          <div class="cols">
            ${text('timestampHeader','时间戳头名称','X-Timestamp')}
            ${select('timestampFormat','时间戳格式',times)}
          </div>
          ${select('clockSource','时间来源',{local:'本机时钟',server:'同一服务的时间接口'})}
          <div id="sigRemote" class="stack">
            ${text('clockPath','对时路径','/api/time 或同目录的 time',512)}
            <div class="cols">
              ${text('clockPointer','时间字段 · JSON Pointer','/data/timestamp',512)}
              ${select('clockUnit','服务端时间单位',{s:'秒',ms:'毫秒'})}
            </div>
            <p class="hint">每轮先用无凭据 GET 获取时间。只允许同一 HTTPS 服务的固定路径。失败时不发送主请求。</p>
          </div>
        </div>
        <div class="cols" id="sigNonceBox">
          ${text('nonceHeader','随机数头名称','X-Nonce')}
          ${select('nonceFormat','随机数格式',nonces)}
        </div>
        <p class="hint" id="sigTimeNote"></p>
      </fieldset></div>
    </details>
  </section>`;
}

export function mountSigning(ctx,form,initial,changed){
  const el=k=>$('#'+id(k),form);
  const val=k=>fieldText(el(k));
  const localDefaults={...profiles.api,clockPath:'/api/time',clockPointer:'/timestamp',clockUnit:'s'};
  function get(){
    const r={};
    for(const key of fields){
      if(key.startsWith('nonce')&&!val('message').includes('{{nonce}}'))continue;
      if((key.startsWith('timestamp')||key.startsWith('clock'))&&!val('message').includes('{{timestamp}}'))continue;
      if(key.startsWith('clock')&&val('clockSource')!=='server')continue;
      const v=key==='message'||key==='signatureValue'?val(key):val(key).trim();
      if(v||!['signatureValue','timestampHeader','nonceHeader'].includes(key))r[key]=v;
    }
    return r;
  }
  function update(){
    const rule=get();
    const time=rule.message.includes('{{timestamp}}'),nonce=rule.message.includes('{{nonce}}');
    el('timeBox').hidden=!time;
    el('remote').hidden=val('clockSource')!=='server';
    el('nonceBox').hidden=!nonce;
    el('timeNote').hidden=time&&nonce;
    el('timeNote').textContent=(!time?'加入 {{timestamp}} 可配置时间来源。':'')+(!nonce?'加入 {{nonce}} 可配置一次性随机数。':'');
    el('detailsTitle').textContent='编辑签名规则';
    el('caption').textContent='请按接口文档设置签名原文和请求头。每个 HTTPS 请求独立签名，不跟随重定向。';
    el('current').textContent=title(rule);
  }
  function fill(rule,preset){
    for(const key of fields){
      const merged=(key==='timestampHeader'&&rule.message.includes('{{timestamp}}'))||(key==='nonceHeader'&&rule.message.includes('{{nonce}}'));
      setFieldText(el(key),rule[key]??(merged?'':localDefaults[key]??''));
    }
    el('clockSource').value=rule.clockPath?'server':'local';
    el('preset').value=preset;
    el('details').open=preset==='custom';
    update();
  }
  const preset=initial?keyOf(initial):'api';
  fill(initial||profiles.api,preset);
  let previous=val('preset');
  const commit=(rule,next)=>{
    fill(rule,next);
    previous=next;
    changed();
  };
  el('preset').onchange=async()=>{
    const next=val('preset');
    el('preset').value=previous;
    if(previous==='custom'&&next!=='custom'){
      if(!await ask('替换签名规则','当前自定义内容会被所选预设覆盖，密钥需重新选择。','应用预设'))return;
    }
    if(!form.isConnected)return;
    commit(next==='custom'?get():profiles[next],next);
  };
  el('config').oninput=()=>{
    el('preset').value=previous='custom';
    update();
  };
  $$('#sigTokens button',form).forEach(b=>b.onclick=()=>{
    const area=el('message');
    area.setRangeText('{{'+b.dataset.sigToken+'}}',area.selectionStart,area.selectionEnd,'end');
    area.dispatchEvent(new Event('input',{bubbles:true}));area.focus();
  });
  el('try').onclick=()=>guarded(el('try'),async()=>{
    const rule=get(),result=await ctx.api('/preview-signing','POST',rule);
    if(form.isConnected)showSample(rule,result);
  });
  el('exchange').onclick=()=>exchange(ctx,get(),commit);
  return {get, update,reset:()=>{previous='api';fill(profiles.api,previous)}};
}

function showSample(rule,data){
  const d=$('#overlay');
  const headers=Object.entries(data.headers).map(([key,values])=>key+': '+values.join(', ')).join('\n');
  const block=(label,v)=>`<div><h3>${label}</h3><pre class="console sign-output">${esc(v)}</pre></div>`;
  modal(d,'离线签名试算',`<div class="modal-body stack">
    <div class="note">使用固定的公开样例。没有读取密钥库、连接服务或执行任务。试算只能核对拼接与计算结果。</div>
    ${block('样例输入',[
      data.method+' '+data.url,data.body||'',data.clockURL?'模拟对时  GET '+data.clockURL:'',
      '样例密钥  '+data.key,rule.timestampFormat?'样例时间  1700000000123 毫秒':'',
      rule.nonceFormat?'样例随机数  00 01 02 … 0f':''
    ].filter(Boolean).join('\n'))}
    ${block('实际参与计算的原文',data.message)}
    ${block('样例请求头',headers)}
    <p class="hint">${esc(title(rule))} · 切勿把样例密钥或签名用于实际服务。</p>
  </div>`,'<button type="button" class="btn primary" data-dismiss>返回编辑</button>','medium');
}

// Copy only the declarative rule. Applying it never transfers a task, an
// address or a secret reference. Use the Go validator before filling the form.
function exchange(ctx,current,commit){
  const d=$('#overlay');
  modal(d,'复用签名规则',`<div class="modal-body stack">
    <p>这里仅包含公开规则。请核对原文、头名、头值模板和对时路径，确认没有粘贴私密内容。</p>
    <div><div class="field-head"><label for="sigJSON">签名规则 JSON</label>
      <button type="button" id="copyRule" class="text-btn">${icon('copy',15)}复制规则</button></div>
      <textarea class="mono" rows="15" id="sigJSON" data-draft spellcheck="false"></textarea>
    </div>
    <p class="hint">也可粘贴其他任务的规则。应用后清空密钥选择并关闭自动执行。任务其他设置请另行核对。</p>
    <p class="error" id="ruleError" role="alert"></p>
  </div>`,cancelBtn+'<button type="button" class="btn primary" id="applyRule">检查并应用</button>','medium');
  const text=$('#sigJSON',d),err=$('#ruleError',d);
  text.value=JSON.stringify(current,null,2);
  $('#copyRule',d).onclick=()=>copyText(text.value);
  $('#applyRule',d).onclick=()=>guarded($('#applyRule',d),async()=>{
    err.textContent='';
    try{
      const raw=text.value;
      if(new Blob([raw]).size>32768)throw new Error('规则 JSON 最多 32 KiB');
      let rule;
      try{rule=JSON.parse(raw)}catch{throw new Error('请粘贴有效的签名规则 JSON')}
      if(!rule||typeof rule!=='object'||Array.isArray(rule)||Object.keys(rule).some(k=>!fields.includes(k)||typeof rule[k]!=='string')){
        throw new Error('只接受签名规则对象，请移除地址、密钥和未知字段。');
      }
      await ctx.api('/preview-signing','POST',rule);
      if(!text.isConnected||!d.open||raw!==text.value)return;
      const next=keyOf(rule);
      d.close();commit(rule,next);

    }catch(e){err.textContent=e.message}
  });
}
