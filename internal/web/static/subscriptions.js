import { $, $$, esc, icon, options, inputAttr, format, modal, guarded, ask, copyText, toast } from './ui.js';

const samples={
  rss:`<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel>
  <title>实验室周报</title>
  <item><guid>12</guid><title>版本发布 · 1.2</title>
    <link>/releases/12</link><description>改进文件归档和任务联动。</description></item>
  <item><guid>11</guid><title>维护公告</title><link>/notes/11</link></item>
</channel></rss>`,
  atom:`<feed xmlns="http://www.w3.org/2005/Atom">
  <title>项目更新</title>
  <entry><id>post-1</id><title>版本发布</title><link href="/post/1"/>
    <summary>此处可以放置摘要。</summary></entry>
</feed>`,
  json:JSON.stringify({version:'https://jsonfeed.org/version/1.1',title:'本周动态',
    items:[{id:'12',title:'版本发布',content_text:'阅读更新说明。',url:'/releases/12'}]},null,2),
  list:JSON.stringify({data:{items:[{id:12,title:'版本发布',url:'/releases/12',summary:'预览更新说明。',published:'2026-07-06'},
    {id:11,title:'维护公告',url:'/notes/11',summary:'定期维护通知。',published:'2026-06-01'}]}},null,2)
};
const mapping={items:['列表路径','/data/items'],title:['标题路径 *','/title'],id:['唯一标识','/id'],url:['条目链接','/url'],published:['发布时间','/published'],summary:['内容摘要','/summary'],attachment:['附件地址','/attachment']};

export function collectionPanel(p={},o={}){
  const field=(name,label,hint)=>`<label>${label}<textarea id="${name}" rows="2" maxlength="2048" placeholder="${hint}">${esc(o[name])}</textarea></label>`;
  return `<div id="collectionFields" class="stack">
    <div class="reader-config">
      <div class="field-head"><label for="processor">${icon('subscription',16)} 解析方式</label>
        <button type="button" id="previewItems" class="text-btn">${icon('playCircle',16)} 预览样本</button>
      </div>
      <select id="processor">${options({feed:'自动识别 RSS、Atom 或 JSON Feed','json-list':'JSON 列表 · 自定义字段映射'},p.type||'feed')}</select>
      <div id="mappingFields" class="stack">
        <div class="cols">${Object.entries(mapping).map(([key,[label,hint]])=>`<label>${label}<input class="mono" id="ptr-${key}" maxlength="512" placeholder="${hint}" ${inputAttr(p.type==='json-list'?p[key]:hint)}></label>`).join('')}</div>
        <p class="hint">使用 JSON Pointer。根数组的列表路径留空，其他路径相对于每一项。指定标识后，每项都必须有该字段。</p>
      </div>
      <p class="hint">每次请求最多读取 2 MiB、500 条。按标识或链接去重，不会访问条目链接和附件。</p>
    </div>
    <div>
      <div class="cols">${field('include','包含任一关键词','留空接收全部')}${field('exclude','排除任一关键词','例如 广告')}</div>
      <p class="hint">在标题和摘要中匹配，不区分大小写。每行一个关键词，最多 32 行，排除优先。</p>
    </div>
    <div>
      <div class="cols">
        <label>首次同步<select id="initialSync">${options({latest:'收录来源中的前几条',baseline:'仅建立基准，等待新内容'},o.baseline?'baseline':'latest')}</select></label>
        <label id="firstField">首次收录条数<input type="number" min="1" max="200" id="firstLimit" ${inputAttr(o.firstLimit||20)} required></label>
      </div>
      <p class="hint">收件箱保留最近 500 条。调整请求、认证引用、映射、过滤或任务参数后重新开始去重，已收录的内容保留。</p>
    </div>
    <div class="note">${icon('event',17)}<span>在「参数与策略」配置成功事件。有新条目时每批通知一次，首次仅建立基准和无更新时保持安静。</span></div>
  </div>`;
}

export function getCollection(value){
  const processor={type:value('processor')};
  if(processor.type==='json-list'){
    for(const key of Object.keys(mapping)){
      const ptr=value('ptr-'+key).trim();
      if(ptr)processor[key]=ptr;
    }
  }
  const output={type:'inbox',include:value('include').trim(),exclude:value('exclude').trim(),
    baseline:value('initialSync')==='baseline',firstLimit:Number(value('firstLimit'))||20};
  return {processor,output};
}

// The sample is posted only to the authenticated local parser. Keep it out
// of task definitions, browser storage and the regular run path.
export function previewItems(ctx,value){
  const d=$('#overlay'),data=getCollection(value),custom=data.processor.type==='json-list';
  const choices=custom?{list:'JSON 列表'}:{rss:'RSS',atom:'Atom',json:'JSON Feed'};
  modal(d,'预览订阅样本',`<div class="modal-body stack">
    <div class="note">${icon('shield',18)}<span>只解析贴入的文本，采用当前映射和过滤条件。不会请求目标、写入收件箱或触发事件。</span></div>
    <div>
      <div class="field-head"><label for="itemSample">样本内容</label><div class="inline">
        ${Object.entries(choices).map(([key,label])=>`<button class="text-btn" data-sample="${key}" type="button">${label} 示例</button>`).join('')}
      </div></div>
      <textarea id="itemSample" class="mono" rows="9" spellcheck="false" placeholder="粘贴 UTF-8 文本"></textarea>
    </div>
    <div id="sampleReport" aria-live="polite"></div>
  </div>`,'<button class="btn" type="button" data-dismiss>返回编辑</button><button class="btn primary" id="decodeItems" type="button">解析样本</button>','medium');
  const source=$('#itemSample',d),report=$('#sampleReport',d),btn=$('#decodeItems',d);
  const select=k=>{source.value=samples[k];report.replaceChildren()};
  select(custom?'list':'rss');
  $$('[data-sample]',d).forEach(b=>b.onclick=()=>select(b.dataset.sample));
  source.oninput=()=>report.replaceChildren();
  btn.onclick=()=>guarded(btn,async()=>{
    const raw=source.value;
    try{
      if(!raw.trim())throw new Error('请先粘贴样本内容');
      const url=value('url').trim();
      const base=url&&!url.includes('{{')?url:'';
      const result=await ctx.api('/preview-items','POST',{...data,source:raw,base});
      if(!source.isConnected||source.value!==raw)return;
      report.innerHTML=`<div class="sample-counts"><strong>${esc(result.format)}</strong> 共 ${result.total} 条 · 匹配 ${result.matched} 条 · 重复 ${result.duplicates} 条</div>
        ${result.items.map(it=>`<div class="sample-row"><strong>${esc(it.title)}</strong>${it.summary?`<p>${esc(it.summary)}</p>`:''}<small>${esc(it.url)}</small>${it.attachment?`<small>附件 · ${esc(it.attachment)}</small>`:''}</div>`).join('')}
        <p class="hint">最多展示 5 条，不与已收录记录比较。${!base?'地址为空或包含变量时，以 example.invalid 解析相对链接。':''}</p>`;
    }catch(err){report.innerHTML=`<p class="error">${esc(err.message)}</p>`}
  });
  d.addEventListener('close',()=>{source.value='';report.replaceChildren()},{once:true});
}

const signature=s=>JSON.stringify([s.inbox.revision,s.tasks.filter(t=>t.destination==='inbox').map(t=>[t.id,t.revision])]);

function article(it){
  const links=[['url','条目链接'],['attachment','附件地址']].filter(([k])=>it[k]);
  return `<article class="article ${it.read?'is-read':''}" data-item="${esc(it.id)}">
    <div class="article-dot" title="${it.read?'已读':'未读'}"></div>
    <div class="article-main">
      <div class="article-meta"><span>${esc(it.name)}</span><time title="收录时间">${esc(format(it.at,true))} 收录</time></div>
      <h3>${esc(it.title)}</h3>
      ${it.summary?`<p>${esc(it.summary)}</p>`:''}
      ${it.published?`<small>发布于 ${esc(it.published)}</small>`:''}
      ${links.map(([k,caption])=>`<div class="article-link">
        <button class="text-btn" data-entry="${k}" title="复制${caption}">${icon('copy',14)}复制${caption}</button>
        <code title="${esc(it[k])}">${esc(it[k])}</code>
      </div>`).join('')}
    </div>
    <div class="article-ops">
      <button class="btn" data-entry="read">${icon(it.read?'inbox':'check',15)}${it.read?'标为未读':'标为已读'}</button>
      <button class="icon-btn" data-entry="remove" aria-label="删除条目" title="删除条目">${icon('trash',16)}</button>
    </div>
  </article>`;
}

function emptyInbox(filtered){
  return `<div class="no-entries">
    <span class="empty-icon cyan">${icon(filtered?'search':'subscription',23)}</span>
    <h2>${filtered?'没有符合条件的条目':'等待第一批内容'}</h2>
    <p>${filtered?'调整来源、关键词或已读筛选条件。':'添加 RSS、Atom、JSON Feed 或 JSON 列表，运行任务后在这里阅读更新。'}</p>
    ${filtered?'<button class="text-btn" data-entry="clear">重置筛选</button>':
      `<div class="inline"><button class="text-btn" data-act="template" data-id="feed">标准订阅 ${icon('arrowRight',15)}</button>
      <button class="text-btn" data-act="template" data-id="list">JSON 列表 ${icon('arrowRight',15)}</button></div>`}
  </div>`;
}

// Reuse the filter controls while polling. The sequence number invalidates
// outstanding searches, including responses arriving after logout/navigation.
export function renderInbox(ctx,stage,heading,update,focusSource){
  const existing=$('#inboxView',stage);
  if(update&&existing){existing.refreshInbox();return}
  stage.innerHTML=heading+`<section class="card inbox-view" id="inboxView">
    <div class="inbox-tools">
      <div class="tabs">
        <button data-entry="all" class="selected">全部 <b id="inboxTotal">0</b></button>
        <button data-entry="unread">未读 <b id="inboxUnread">0</b></button>
      </div>
      <div class="controls">
        <label class="search">${icon('search',16)}<input maxlength="160" id="inboxSearch" type="search" aria-label="搜索订阅内容" placeholder="搜索标题、摘要或链接"></label>
        <label class="filter">${icon('filter',16)}<select aria-label="筛选订阅来源" id="inboxSource"><option value="">全部来源</option></select>${icon('down',14)}</label>
      </div>
    </div>
    <div id="feedStatus" aria-live="polite">正在读取收件箱…</div>
    <div id="feedEntries"></div>
    <div id="feedPager" class="feed-pager"></div>
  </section>
  <p class="inbox-foot">${icon('shield',15)} 条目仅以文本显示，不会访问链接和附件。收件箱保留最近 500 条，删除条目不重置去重进度。</p>`;
  const root=$('#inboxView',stage),search=$('#inboxSearch',root),source=$('#inboxSource',root);
  const status=$('#feedStatus',root),rows=$('#feedEntries',root),pager=$('#feedPager',root);
  let page=1,task=focusSource||'',unread=false,seq=0,timer=0,latest=null,shown='';
  async function load(){
    clearTimeout(timer);
    if(!root.isConnected||!ctx.state)return;
    const request=++seq,query=search.value.trim(),current=signature(ctx.state);
    const params=new URLSearchParams({page,task,unread,q:query});
    root.setAttribute('aria-busy','true');
    try{
      const view=await ctx.api('/inbox?'+params);
      if(!root.isConnected||seq!==request)return;
      if(task&&!view.sources.some(s=>s.id===task)){
        task='';page=1;return load();
      }
      latest=view;shown=current;page=view.page;
      $('#inboxUnread',root).textContent=view.unread;
      $('#inboxTotal',root).textContent=view.total;
      for(const tab of $$('.tabs button',root)){
        const selected=tab.dataset.entry===(unread?'unread':'all');
        tab.classList.toggle('selected',selected);
        tab.setAttribute('aria-pressed',String(selected));
      }
      source.replaceChildren(new Option('全部来源',''),...view.sources.map(s=>new Option(s.name+(!s.active?'（已移除）':'')+(s.unread?' · '+s.unread:''),s.id)));
      source.value=task;
      const count=view.items.filter(it=>!it.read).length;
      const canEdit=view.sources.some(s=>s.id===task&&s.active);
      status.innerHTML=`<span>${view.matched} 条内容 · ${view.sources.length} 个来源</span><div class="grow"></div>
        ${canEdit?`<button class="text-btn" data-act="edit" data-id="${esc(task)}">${icon('edit',14)} 编辑来源</button>`:''}
        ${count?`<button class="text-btn" data-entry="mark">${icon('check',15)} 本页已读 (${count})</button>`:''}`;
      rows.innerHTML=view.items.length?view.items.map(article).join(''):emptyInbox(!!(unread||query||task));
      const pages=Math.ceil(view.matched/view.pageSize);
      pager.hidden=pages<=1;
      pager.innerHTML=`<button class="btn" data-entry="prev" ${page<=1?'disabled':''}>上一页</button>
        <span>第 ${page} / ${pages} 页</span>
        <button class="btn" data-entry="next" ${page>=pages?'disabled':''}>下一页</button>`;
    }catch(err){
      if(request!==seq||!root.isConnected)return;
      shown='';latest=null;rows.replaceChildren();pager.hidden=true;
      status.innerHTML=`<span class="error">${esc(err.message)}</span><button class="text-btn" data-entry="retry">重试</button>`;
    }finally{
      if(request===seq)root.setAttribute('aria-busy','false');
    }
  }
  root.refreshInbox=()=>{if(shown!==signature(ctx.state))load()};
  source.onchange=()=>{task=source.value;page=1;load()};
  search.oninput=()=>{page=1;++seq;clearTimeout(timer);timer=setTimeout(load,220)};
  root.addEventListener('click',ev=>{
    const el=ev.target.closest('[data-entry]');
    if(!el||el.disabled)return;
    guarded(el,async()=>{
      const action=el.dataset.entry;
      const id=el.closest('article')?.dataset.item;
      const it=latest?.items.find(v=>v.id===id);
      switch(action){
        case 'next':case 'prev':
          page+=action==='next'?1:-1;await load();window.scrollTo(0,0);return;
        case 'all':case 'unread':
          unread=action==='unread';page=1;return load();
        case 'retry':return load();
        case 'clear':search.value='';task='';page=1;unread=false;return load();
        case 'url':case 'attachment':if(it?.[action])await copyText(it[action]);return;
        case 'read':
          if(!it)return;
          await ctx.api('/inbox/read','POST',{ids:[id],read:!it.read});
          break;
        case 'mark': {
          const ids=latest.items.filter(v=>!v.read).map(v=>v.id);
          if(!ids.length)return;
          await ctx.api('/inbox/read','POST',{ids,read:true});
          toast('本页已标为已读');break;
        }
        case 'remove':
          if(!it||!await ask('删除订阅条目',`将从收件箱中删除「${it.title}」。去重记录仍会保留。`,'删除',true))return;
          await ctx.api('/inbox','DELETE',{ids:[id]});toast('已从收件箱删除');break;
        default:return;
      }
      await ctx.refresh();
      if(root.isConnected&&root.getAttribute('aria-busy')!=='true')await load();
    });
  });
  load();
}
