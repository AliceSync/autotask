import { $, $$, icon, esc, modal, toast, ask } from './ui.js';

const rights={
  exec:{
    name:'本机指令与脚本',icon:'command',tone:'violet',
    details:'以当前系统账户运行程序和脚本，没有沙箱隔离。',
    warning:'程序可以读写当前账户有权访问的文件，也可以自行联网。仅运行已审查的脚本和指令。'
  },
  localProxy:{
    name:'本机代理',icon:'server',tone:'blue',
    details:'允许连接指定的回环代理，其他本机地址仍受限。',
    warning:'允许任务和通知使用指定的本机回环代理。请确认代理来源可信。'
  },
  private:{
    name:'私网访问',icon:'http',tone:'cyan',
    details:'允许内置请求、推送和解析器访问本机及内网。',
    warning:'任务、代理、DoH 与推送可以访问本机服务及内网。只需访问本机代理时，请单独开启「本机代理」。'
  },
  utls:{
    name:'浏览器 TLS',icon:'shield',tone:'green',
    details:'允许任务选用浏览器 ClientHello，仍验证证书。'
  }
};
let pending='';
export function permissionPanel(c,popup=false){
  const suffix=popup?'popup':'page';
  return `<section class="permission-panel${popup?'':' card padded'}" data-rights aria-label="运行权限">
    <div class="rights-heading">
      ${popup?'':`<h2>运行权限</h2>`}
      <span class="save-state" role="status">${icon('check',15)}<span>自动保存</span></span>
    </div>
    <p class="rights-intro">更改对整个实例立即生效，下次启动仍会保留。</p>
    <div class="rights-list">
      ${Object.entries(rights).map(([name,m])=>{
        const id='permission-'+suffix+'-'+name;
        const missing=name==='utls'&&!c.utlsBuilt;
        return `<div class="permission" data-right="${name}">
          <span class="type-icon ${m.tone}">${icon(m.icon,19)}</span>
          <div class="permission-label">
            <strong id="${id}">${m.name}</strong>
            <p id="${id}-info" data-details>${missing?'标准版仅支持标准 TLS，uTLS 版可在此调整。':m.details}</p>
          </div>
          ${missing?'<span class="build-label">未内置</span>':`<button class="permission-switch" type="button" role="switch" data-act="permission" data-id="${name}" aria-labelledby="${id}" aria-describedby="${id}-info" aria-checked="${Boolean(c[name])}"><span></span></button>`}
        </div>`;
      }).join('')}
    </div>
    <p class="permission-foot">${icon('info',16)}<span>关闭后会停止依赖该权限的操作。已完成的外部操作无法撤回。</span></p>
  </section>`;
}

export function syncPermissionHints(c,root=document){
  for(const el of $$('[data-exec-hint]',root)){
    $('span',el).textContent=c.exec?'本机执行已开启。请只运行可信的指令和脚本。':'本机执行未开启。你可以先保存停用的任务。';
    el.classList.toggle('warning',!c.exec);
    el.classList.toggle('note',c.exec);
  }
  for(const el of $$('[data-tls-hint]',root)){
    el.textContent=c.utls?'浏览器配置仅用于 HTTPS ClientHello，仍验证服务器证书。':
      c.utlsBuilt?'浏览器 TLS 已关闭。可在上方「运行权限」中开启。':'标准版使用标准 TLS。浏览器配置可保存为草稿，由 uTLS 版执行。';
  }
  for(const box of $$('dialog[open] [data-route]',root))box.dispatchEvent(new Event('permissionschange'));
}
function syncPanel(panel,c){
  for(const button of $$('[data-act="permission"]',panel)){
    const name=button.dataset.id, on=!!c[name];
    button.setAttribute('aria-checked',String(on));
    button.title=(on?'关闭':'开启')+rights[name].name;
    button.setAttribute('aria-disabled',String(!!pending));
    button.classList.toggle('waiting',name===pending);
  }
  $('[data-right="localProxy"] [data-details]',panel).textContent=c.private?
    '私网访问已包含回环代理。打开此项可在关闭私网后继续使用。':rights.localProxy.details;
  $('.save-state span',panel).textContent=pending?'保存中…':'自动保存';
}
export function syncPermissions(c){
  $$('[data-rights]').forEach(panel=>syncPanel(panel,c));
  syncPermissionHints(c);
}

export function showPermissions(ctx,task){
  const d=$('#permissionsDialog');
  if(d.open)return;
  const key=task?.blockedPermission,selected=Object.hasOwn(rights,key);
  const intro=selected?`<p class="permission-for">「${esc(task.name)}」需要<strong>${rights[key].name}</strong></p>`:'';
  modal(d,'运行权限',`<div class="modal-body">${intro}${permissionPanel(ctx.state.capabilities,true)}</div>`,
    '<button type="button" class="btn primary" data-dismiss>完成</button>','medium rights-modal');
  syncPanel($('[data-rights]',d),ctx.state.capabilities);
  if(selected){
    const row=$('[data-right="'+key+'"]',d);
    row.classList.add('recommended');
    $('button',row)?.focus();
  }
}

export async function changePermission(ctx,button){
  const key=button.dataset.id,c=ctx.state.capabilities;
  if(pending||!Object.hasOwn(rights,key)||key==='utls'&&!c.utlsBuilt)return;
  const m=rights[key],enable=!c[key],revision=c.revision;
  if(enable){
    const auto=ctx.state.tasks.filter(t=>t.enabled&&(t.blockedPermission===key||
      key==='private'&&t.blockedPermission==='localProxy'));
    const note=auto.length?`有 ${auto.length} 项受限的自动任务将恢复调度，已到期的计划可能立即执行。`:'';
    const prompt=(m.warning||'')+'该授权适用于整个实例。'+note;
    if((m.warning||note)&&!await ask('开启'+m.name+'？',prompt,'确认开启',false,'shield'))return;
  }
  if(!ctx.state||pending)return;
  if(ctx.state.capabilities.revision!==revision){
    toast('权限已在其他页面修改，请核对后重试',true);
    return;
  }
  pending=key;
  const dialog=button.closest('dialog');
  dialog?.setAttribute('aria-busy','true');
  syncPermissions(c);
  try{
    const updated=await ctx.api('/permissions/'+key,'PUT',{enabled:enable,revision});
    if(!ctx.state)return;
    if(updated.revision>=ctx.state.capabilities.revision)ctx.state.capabilities=updated;
    await ctx.refresh();
    const current=ctx.state?.capabilities;
    if(current)toast(m.name+(current[key]?'已开启':'已关闭'));
  }catch(err){
    await ctx.refresh();
    if(ctx.state)toast(err.status===409?'其他页面已修改权限，已刷新。请核对后重试。':err.message,true);
  }finally{
    pending='';
    if(button.isConnected)dialog?.removeAttribute('aria-busy');
    if(ctx.state)syncPermissions(ctx.state.capabilities);
  }
}
