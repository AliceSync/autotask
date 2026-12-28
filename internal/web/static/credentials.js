import { fieldText, $, $$, esc, icon, options, inputAttr } from './ui.js';
import {vaultField,refOf} from './network.js';

export const authTypes={none:'无额外认证',bearer:'Bearer 令牌',basic:'Basic 用户名与密码',digest:'Digest 质询认证',header:'自定义密钥头',query:'查询参数密钥',cookie:'Cookie',hmac:'HMAC 动态签名',oauth2:'OAuth 2.0',exchange:'自定义令牌交换',jwt:'JWT 动态签发',aws4:'AWS Signature V4'};
const algorithms=['HS256','HS384','HS512','RS256','RS384','RS512','PS256','PS384','PS512','ES256','ES384','ES512','EdDSA'];
const algoChoices=Object.fromEntries(algorithms.map(s=>[s,s]));
const text=(id,label,value,sample='',max=256)=>`<label>${esc(label)}<input class="mono" id="${id}" ${inputAttr(value)} placeholder="${esc(sample)}" spellcheck="false" maxlength="${max}"></label>`;
export const allowsFollow=k=>['none','bearer','header','basic','cookie'].includes(k);
const token=k=>['oauth2','exchange','jwt'].includes(k);
const keyLabel={basic:'密码或账号密钥',digest:'密码或账号密钥',oauth2:'客户端密钥',exchange:'交换凭据',jwt:'签名密钥',aws4:'Secret Access Key',cookie:'Cookie 值',query:'参数值'};
const tips={
  none:'可在下方添加请求头和密钥引用。',bearer:'自动设置 Authorization 请求头，无需在密钥中添加 Bearer 前缀。',
  basic:'用户名留空时，密钥格式为「用户名:密码」。指定用户名时，密钥只需要密码。',
  digest:'用户名留空时用「用户名:密码」密钥。首次请求收到 401 质询后会再发送一次，重复提交前请核对接口行为。',
  header:'自动写入指定请求头，请不要在下方重复添加。',cookie:'填写单个 Cookie 的名称，密钥仅保存对应的值。多个 Cookie 可以在普通请求头里引用完整密钥。',
  query:'在真正发送请求时添加参数，接收方的访问日志可能留存密钥。优先考虑请求头认证。',
  jwt:'HS 系列使用足够长的随机文本，RS、PS、ES 与 EdDSA 使用对应的 PEM 私钥。每次重新生成 iat 和 exp。',
  aws4:'适用于请求头方式的 SigV4 签名。密钥 ID 和访问密钥分开保存，临时凭据还需指定会话令牌。请保持本机时间准确。',
  oauth2:'每次任务尝试先请求访问令牌，分片共用。不会写回新刷新令牌，需轮换刷新令牌的服务请另行管理。',
  exchange:'用选中的密钥发送一次 POST，从 JSON 响应中提取字符串作为业务请求的认证值。'
};

export function authFields(ctx,b={},trusted=false){
  const x=b.exchange||{},jwt=b.jwt||{},aws=b.aws||{};
  return `<div id="credentialFields" class="stack" hidden>
    <div class="cols" data-cred="basic digest">
      ${text('authUsername','用户名 · 可选',b.username,'从密钥中读取')}
      <label data-cred="digest">Digest 算法<select id="digestAlgorithm">${options({'':'自动 · SHA-2',sha256:'SHA-256','sha512-256':'SHA-512-256',md5:'MD5 · 仅旧接口'},b.digestAlgorithm||'')}</select></label>
    </div>
    <div data-cred="query cookie">${text('authParameter','参数名',b.parameter,'api_key 或 session',128)}</div>
    <div class="stack" data-cred="oauth2 exchange">
      ${text('tokenEndpoint','令牌端点',x.url,'https://id.example.invalid/token',2048)}
      <div class="stack" data-cred="oauth2">
        <div class="cols">
          <label>授权方式<select id="grant">${options({client_credentials:'客户端凭据',refresh_token:'刷新令牌'},x.grant||'client_credentials')}</select></label>
          <label>客户端认证<select id="clientAuth">${options({basic:'HTTP Basic',body:'表单字段',none:'公共客户端 · 无客户端密钥'},x.clientAuth||'basic')}</select></label>
          ${text('clientID','Client ID',x.clientId,'client-id',512)}
          <div id="refreshField">${vaultField(ctx,'refreshKey','刷新令牌',trusted?x.refreshRef:'')}</div>
          ${text('oauthScope','权限范围 · 可选',x.scope,'read write',2048)}
          ${text('oauthAudience','受众 · 可选',x.audience,'audience',2048)}
        </div>
      </div>
      <div data-cred="exchange" class="stack">
        <label>凭据类型<select id="tokenContent">${options({'application/json':'JSON','application/x-www-form-urlencoded':'表单'},x.contentType||'application/json')}</select></label>
        <label>交换正文<textarea rows="3" class="mono" id="exchangeBody" maxlength="16384" spellcheck="false"></textarea></label>
        <p class="hint">使用 <code>{{secret}}</code> 发送密钥库中的完整正文。也可设置公开模板，例如 <code>{"key":{{json:secret}}}</code> 或 <code>api_key={{url:secret}}</code>。不要在此输入明文密码。</p>
      </div>
      ${text('tokenPointer','令牌字段 · JSON Pointer',x.pointer,'/access_token',512)}
    </div>
    <div class="stack" data-cred="jwt">
      <div class="cols">
        <label>JWT 算法<select id="jwtAlgorithm">${options(algoChoices,jwt.algorithm||'HS256')}</select></label>
        <label>有效期（秒）<input type="number" id="jwtTTL" min="1" max="86400" ${inputAttr(jwt.ttl||300)}></label>
        ${text('jwtKeyID','密钥 ID · 可选',jwt.keyId,'kid')}
        <label class="check"><input type="checkbox" id="jwtUnique" ${jwt.unique?'checked':''}>生成一次性 jti</label>
      </div>
      <label>公开声明 · JSON 对象<textarea id="jwtClaims" rows="3" class="mono" spellcheck="false" maxlength="8192" placeholder='{"iss":"example","sub":"service","aud":"api"}'></textarea></label>
    </div>
    <div class="cols" data-cred="aws4">
      ${text('awsService','服务名称',aws.service||'s3','s3',63)}
      ${text('awsRegion','区域',aws.region,'us-east-1',63)}
      ${vaultField(ctx,'awsAccess','Access Key ID',trusted?aws.accessRef:'')}
      ${vaultField(ctx,'awsSession','会话令牌',trusted?aws.sessionRef:'','可选')}
    </div>
    <details class="fold" data-cred="oauth2 exchange jwt" ${(b.header||b.prefix||b.placement)&&token(b.type)?'open':''}>
      <summary>${icon('key',16)} 令牌写入方式 <small id="tokenSummary"></small>${icon('down',16)}</summary>
      <div class="stack">
        <label>写入位置<select id="tokenPlacement">${options({header:'请求头',cookie:'Cookie',query:'查询参数'},b.placement||'header')}</select></label>
        <div id="tokenParameterFields" class="stack">
          ${text('tokenParameter','令牌参数名',token(b.type)?b.parameter:'','access_token',128)}
          <p class="warning" id="tokenURLNote" hidden>令牌会在发送时加入 URL，目标站与其反向代理可能记录查询串。</p>
        </div>
        <div class="stack" id="tokenHeaderFields"><div class="cols">
        ${text('tokenHeader','接收令牌的请求头',b.header,'Authorization',128)}
        ${text('tokenPrefix','头值前缀 · 保留末尾空格',b.prefix,'Bearer ',128)}
      </div><p class="hint">两项均留空时使用 Authorization 和 Bearer。只填头名时直接写入令牌。</p></div></div>
    </details>
  </div>`;
}

export function identityFields(ctx,id,trusted){
  return `<div class="stack client-cert">
    <label class="check"><input type="checkbox" id="mtls" ${id?'checked':''}>客户端证书 · mTLS</label>
    <div id="mtlsFields" class="stack" hidden>
      <div class="cols">
        ${vaultField(ctx,'certKey','证书链 PEM',trusted?id?.certRef:'')}
        ${vaultField(ctx,'privateKey','私钥 PEM',trusted?id?.keyRef:'')}
      </div>
      <p class="hint">仅给业务站点出示客户端证书。支持与上方认证方式组合，不会将证书发给代理、DoH、对时或令牌端点。</p>
    </div>
  </div>`;
}

export function refreshCredentials(form){
  const val=k=>$('#'+k,form).value;
  const type=val('authType'),refresh=val('grant')==='refresh_token';
  if(!refresh&&val('clientAuth')==='none')$('#clientAuth',form).value='basic';
  $('#clientAuth option[value=none]',form).disabled=!refresh;
  const publicClient=type==='oauth2'&&val('clientAuth')==='none';
  $('#credentialFields',form).hidden=['none','header','bearer','hmac'].includes(type);
  $$('[data-cred]',form).forEach(el=>el.hidden=!el.dataset.cred.split(' ').includes(type));
  $('#refreshField',form).hidden=!refresh||publicClient;
  const where=val('tokenPlacement');
  $('#tokenParameterFields',form).hidden=where==='header';
  $('#tokenHeaderFields',form).hidden=where!=='header';
  $('#tokenURLNote',form).hidden=where!=='query';
  $('#tokenSummary',form).textContent=where==='header'?(val('tokenHeader').trim()||(val('tokenPrefix')?'Authorization':'Bearer')):where==='cookie'?'Cookie':'查询参数';
  $('#authKeyName',form).textContent=publicClient?'刷新令牌':keyLabel[type]||'认证密钥';
  $('#authAdvice',form).hidden=!tips[type]||type==='none';
  $('#authAdvice',form).textContent=tips[type]||'';
  $('#mtlsFields',form).hidden=!$('#mtls',form).checked;
  $('#follow',form).closest('label').hidden=!allowsFollow(type);
  $('#preview',form).closest('label').hidden=type!=='none'||$('#mtls',form).checked;
}
export function extraAuth(action,form){
  const value=id=>$('#'+id,form).value.trim();
  const required=(id,label)=>{
    if(!value(id)){
      const field=$('#'+id,form);
      const details=field.closest('details');
      if(details)details.open=true;
      field.focus();
      throw new Error('请填写或选择'+label);
    }
    return value(id);
  };
  if($('#mtls',form).checked)action.identity={certRef:refOf(required('certKey','证书密钥')),keyRef:refOf(required('privateKey','私钥'))};
  const b=action.auth;
  if(!b)return;
  const k=b.type;
  if(token(k)){
    if(value('tokenPlacement')==='header'){
      b.header=value('tokenHeader');
      b.prefix=$('#tokenPrefix',form).value;
    }else{
      b.placement=value('tokenPlacement');
      b.parameter=required('tokenParameter','令牌参数名');
    }
  }
  if(k==='basic'||k==='digest')b.username=value('authUsername');
  if(k==='digest')b.digestAlgorithm=value('digestAlgorithm');
  if(k==='cookie'||k==='query')b.parameter=required('authParameter','参数名');
  if(k==='jwt'){
    b.jwt={algorithm:value('jwtAlgorithm'),ttl:Number(value('jwtTTL')),keyId:value('jwtKeyID'),claims:fieldText($('#jwtClaims',form)),unique:$('#jwtUnique',form).checked};
  }
  if(k==='oauth2'||k==='exchange'){
    const x=b.exchange={url:required('tokenEndpoint','令牌端点'),pointer:value('tokenPointer')};
    if(k==='exchange'){
      Object.assign(x,{contentType:value('tokenContent'),body:fieldText($('#exchangeBody',form))});
    }else{
      Object.assign(x,{clientId:required('clientID','客户端 ID'),grant:value('grant'),clientAuth:value('clientAuth'),scope:value('oauthScope'),audience:value('oauthAudience')});
      if(x.grant==='refresh_token'&&x.clientAuth!=='none')x.refreshRef=refOf(required('refreshKey','刷新令牌'));
    }
  }
  if(k==='aws4')b.aws={accessRef:refOf(required('awsAccess','Access Key ID')),sessionRef:refOf(value('awsSession')),service:required('awsService','服务名称'),region:required('awsRegion','区域')};
}

export function credentialSummary(a){
  const b=a.auth,lines=[];
  if(b){
    lines.push((authTypes[b.type]||'认证')+' · '+b.secretRef);
    if(b.header)lines.push('请求头  '+b.header);
    if(b.parameter){
      const query=(b.placement||b.type)==='query';
      lines.push((query?'查询参数  ':'Cookie  ')+b.parameter+(query?' · 对端可能记录此值':''));
    }
    if(b.exchange)lines.push('先换取令牌  POST '+b.exchange.url+'  '+(b.exchange.pointer||'/access_token'));
    if(b.jwt)lines.push('JWT  '+b.jwt.algorithm+' · '+b.jwt.ttl+' 秒');
    if(b.aws)lines.push('SigV4  '+b.aws.service+' / '+b.aws.region);
  }
  if(a.identity)lines.push('客户端证书  '+a.identity.certRef+'  '+a.identity.keyRef);
  return lines.join('\n');
}
