import { $, $$, esc, icon, options, inputAttr, modal, cancelBtn, guarded, toast } from './ui.js';

export const nameOf=ref=>ref?.match(/^\{\{secret\.([A-Za-z_][A-Za-z_0-9]*)\}\}$/)?.[1]||'';
export const refOf=k=>k?'{{secret.'+k+'}}':'';
export function vaultField(ctx,id,label,selected='',empty='请选择密钥'){
  const k=nameOf(selected), keys=ctx.state.secrets;
  const choices=Object.fromEntries([['',empty],...keys.map(v=>[v,v])]);
  if(k&&!keys.includes(k))choices[k]=k+'（待添加）';
  return `<div class="vault-line">
    <div class="field-head"><label for="${id}">${esc(label)}</label><button type="button" data-add-key="${id}" class="text-btn">${icon('plus',14)} 添加密钥</button></div>
    <select class="mono" data-vault id="${id}">${options(choices,k)}</select>
  </div>`;
}
export function refreshKeys(ctx,root){
  $$('[data-vault]',root).forEach(select=>{
    const selected=select.value,empty=select.options[0]?.textContent||'请选择密钥';
    const keys=ctx.state.secrets;
    select.replaceChildren(new Option(empty,''),...keys.map(k=>new Option(k,k)));
    if(selected&&!keys.includes(selected))select.add(new Option(selected+'（待添加）',selected));
    select.value=selected;
  });
}
export function mountVault(ctx,root,onchange){
  $$('[data-add-key]',root).forEach(b=>b.onclick=()=>ctx.newSecret(key=>{
    if(!root.isConnected)return;
    refreshKeys(ctx,root);
    const field=$('#'+b.dataset.addKey,root);
    field.value=key;
    field.dispatchEvent(new Event('input',{bubbles:true}));
    onchange?.();
  }));
}
export function effective(n={},global={},task){
  const pick=(k,def)=>{
    const v=n[k];
    if(v?.mode&&!['inherit','global'].includes(v.mode))return v;
    return (v?.mode!=='global'&&task?.[k])||global?.[k]||def;
  };
  return {proxy:pick('proxy',{mode:'direct'}),dns:pick('dns',{mode:'system'})};
}
export function netBrief(n={},full=false){
  const p=n.proxy,d=n.dns;
  const proxy=p?.mode==='custom'?(full?p.url:(p.url?.split(':')[0].toUpperCase()||'自定义')+' 代理'):'直连';
  const dns=d?.mode==='doh'?('DoH'+(full?' '+d.url:'')+(d.family==='ipv4'?' · IPv4':d.family==='ipv6'?' · IPv6':'')):'系统 DNS';
  return proxy+'  /  '+dns;
}
export function networkFields(ctx,n={},scope='task',trusted=true){
  const p=n.proxy||{},d=n.dns||{},global=scope==='instance',channel=scope==='channel';
  const inherit=global?{}:channel?{inherit:'跟随任务',global:'使用全局'}:{inherit:'使用全局'};
  const proxy={...inherit,direct:'直连',custom:'自定义代理'};
  const dns={...inherit,system:'系统 DNS',doh:'DNS over HTTPS'};
  const pid=scope+'ProxyKey';
  return `<div class="stack route-fields" data-route="${scope}">
    <div class="cols">
      <label>代理方式<select data-net="proxy" id="${scope}Proxy">${options(proxy,p.mode||(global?'direct':'inherit'))}</select></label>
      <label>DNS 解析<select data-net="dns" id="${scope}DNS">${options(dns,d.mode||(global?'system':'inherit'))}</select></label>
    </div>
    <div data-proxy-fields class="route-group stack" hidden>
      <label>代理地址<input class="mono" data-net="address" ${inputAttr(p.url)} maxlength="2048" placeholder="socks5://127.0.0.1:1080" spellcheck="false"></label>
      <div class="cols">
        <label>代理引导 IP <small>可选</small><input class="mono" data-net="proxyIP" ${inputAttr(p.bootstrap)} placeholder="代理使用域名时可填"></label>
        ${vaultField(ctx,pid,'代理凭据',trusted?p.secretRef:'','无需代理认证')}
      </div>
      <p class="hint">支持 HTTP CONNECT、HTTPS CONNECT、SOCKS5。若需认证，用密钥保存 <code>用户名:密码</code>。HTTP 和 SOCKS5 协议本身不加密代理凭据。</p>
      <p class="warning" data-local-proxy hidden>本机代理尚未开启。<button type="button" class="text-btn" data-act="permissions">调整权限 ${icon('chevron',14)}</button></p>
    </div>
    <div data-dns-fields class="route-group stack" hidden>
      <label>DoH 地址<input data-net="endpoint" class="mono" maxlength="2048" placeholder="https://resolver.example.invalid/dns-query" ${inputAttr(d.url)} spellcheck="false"></label>
      <div class="cols">
        <label>解析器引导 IP <small>可选</small><input data-net="dnsIP" class="mono" ${inputAttr(d.bootstrap)} placeholder="解析器的 IPv4 或 IPv6"></label>
        <label>目标地址类型<select data-net="family">${options({auto:'IPv4 和 IPv6',ipv4:'仅 IPv4',ipv6:'仅 IPv6'},d.family||'auto')}</select></label>
      </div>
      <p class="hint">通过所选代理或直连发送标准 DNS 报文。查询失败不改用系统 DNS。若解析器或代理使用域名，建议填写对应引导 IP，留空将依赖系统 DNS 来定位该服务。</p>
    </div>
    <p class="hint" data-route-summary></p>
  </div>`;
}
export function readNetwork(root){
  const box=$('[data-route]',root);
  const val=k=>$('[data-net="'+k+'"]',box).value.trim();
  const proxy={mode:val('proxy')},dns={mode:val('dns')};
  if(proxy.mode==='custom'){
    Object.assign(proxy,{url:val('address'),bootstrap:val('proxyIP'),secretRef:refOf($('[data-vault]',box).value)});
    if(!proxy.url)throw new Error('请填写代理地址或选择直连');
  }
  if(dns.mode==='doh'){
    Object.assign(dns,{url:val('endpoint'),bootstrap:val('dnsIP'),family:val('family')});
    if(!dns.url)throw new Error('请填写 DoH 解析器的 HTTPS 地址');
  }
  return {proxy,dns};
}
export function mountNetwork(ctx,root){
  const box=$('[data-route]',root);
  const field=k=>$('[data-net="'+k+'"]',box);
  function update(){
    const cap=ctx.state.capabilities;
    const p=field('proxy').value,d=field('dns').value;
    $('[data-proxy-fields]',box).hidden=p!=='custom';
    $('[data-dns-fields]',box).hidden=d!=='doh';
    const url=field('address').value;
    $('[data-local-proxy]',box).hidden=cap.private||cap.localProxy||!(/:\/\/(?:localhost|127\.|\[::1\])/i.test(url)||/^(127\.|::1$)/.test(field('proxyIP').value));
    let label;
    try{
      const resolved=effective(readNetwork(root),ctx.state.settings.network);
      label=netBrief(resolved);
      $('[data-route-summary]',box).textContent=box.dataset.route==='channel'&&[p,d].includes('inherit')?
        '跟随任务会沿用该次执行的实际设置。没有网络请求的任务使用全局网络。':
        '生效网络  '+netBrief(resolved,true);
    }catch(e){label='待配置';$('[data-route-summary]',box).textContent=e.message}
    const hint=$('[data-route-label]',root);
    if(hint)hint.textContent=label;
  }
  box.addEventListener('permissionschange',update);
  box.addEventListener('input',e=>{
    if(e.target===field('address')||e.target===field('proxyIP')){
      const key=$('[data-vault]',box);
      if(key.value)toast('代理地址已变更，请核对接收方并重新选择代理凭据');
      key.value='';
    }
    update();
  });
  update();
}
export async function saveSettings(ctx,settings){
  await ctx.api('/settings','PUT',settings);
  await ctx.refresh();
}
export function globalNetwork(ctx){
  const settings=ctx.state.settings,d=$('#modal');
  modal(d,'全局网络',`<form id="netForm" data-draft class="modal-body stack" autocomplete="off">
     <div class="note">${icon('http',18)}<span>新网络任务默认继承这里的设置。每项任务都可以单独切换代理或解析器，已入队的任务沿用提交时的配置。</span></div>
     ${networkFields(ctx,settings.network,'instance')}
     <p class="hint">不会自动读取系统的代理环境变量。所有连接继续验证服务器证书和地址范围。保存设置不会发起网络请求。</p>
     <p class="error" role="alert"></p>
  </form>`,cancelBtn+'<button class="btn primary" id="netSave" form="netForm">保存网络</button>','medium');
  const form=$('#netForm',d);
  mountNetwork(ctx,form);
  mountVault(ctx,form);
  form.onsubmit=e=>{
    e.preventDefault();
    guarded($('#netSave',d),async()=>{
      try{
        await saveSettings(ctx,{...settings,network:readNetwork(form)});
        d.close();toast('全局网络已保存');
      }catch(e){$('.error',form).textContent=e.message}
    });
  };
}
