# 请求认证

在「网络请求 → 认证方式」选择一个主方法。认证请求要求 HTTPS。先核对接收地址，再选择密钥。客户端证书可与主方法组合。不要手填认证方式已管理的头。

## 认证字段

| 服务要求 | `action.auth.type` | 主要字段 | 示例 |
| --- | --- | --- | --- |
| 一串 Bearer 令牌 | `bearer` | `secretRef` 仅保存令牌 | [和客户端证书组合](../examples/client-cert.json) |
| 固定名称的 API Key | `header` | `header` 为头名，`secretRef` 为完整值 | [自定义头](../examples/header-key.json) |
| HTTP 用户名和密码 | `basic` | `username` 可选 | [Basic](../examples/basic.json) |
| 服务器返回 Digest 质询 | `digest` | `username`、`digestAlgorithm` | [Digest](../examples/digest.json) |
| 一个具名 Cookie | `cookie` | `parameter` 为名称，密钥只含值 | [Cookie](../examples/cookie.json) |
| URL 参数中的 API Key | `query` | `parameter` 为参数名，密钥只含值 | [查询参数](../examples/query-key.json) |
| 共享签名密钥和原文约定 | `hmac` | `signing` 描述原文、摘要、头、时间与随机数 | [签名指南](SIGNING.md) |
| 客户端 ID 和密钥，或已有刷新令牌 | `oauth2` | `exchange` 配置令牌端点、授权和客户端验证 | [客户端凭据](../examples/oauth-client.json) · [刷新](../examples/oauth-refresh.json) |
| POST 登录接口返回 JSON 令牌 | `exchange` | `exchange` 配置正文和 JSON Pointer | [自定义交换](../examples/token-exchange.json) |
| 需要自己签发短期 JWT | `jwt` | `jwt` 配置算法、有效期和声明 | [JWT](../examples/jwt.json) |
| Access Key、Secret Key 和区域 | `aws4` | `aws` 配置服务、区域和密钥引用 | [S3 请求](../examples/aws-s3.json) |
| 客户端证书和私钥 | 单独的 `action.identity` | `certRef` 与 `keyRef` | [双向 TLS](../examples/client-cert.json) |

`secretRef` 等字段只保存引用，例如 `{{secret.CLIENT_KEY}}`。密钥值限 1–16384 字节，可用多行 PEM。普通字段会随任务保存和导出。

**Basic 与 Digest** 指定 `username` 时密钥只存密码，未指定时使用 `用户名:密码`，按第一个英文冒号拆分。Digest 收到 401 质询后最多重发一次，需确认正文可安全重发。自动模式接受 SHA-256、SHA-512-256 及相应 sess 形式，支持 auth 和 auth-int。可指定 `sha256`、`sha512-256`，仅显式选择 `md5` 时启用该算法。不支持 userhash。

## 交换令牌

下例是 `action.auth` 字段。业务站点和令牌端点可不同，均须可信。

```json
{
  "type": "oauth2",
  "secretRef": "{{secret.CLIENT_KEY}}",
  "exchange": {
    "url": "https://id.example.invalid/token",
    "grant": "client_credentials",
    "clientAuth": "basic",
    "clientId": "reports",
    "scope": "reports.read",
    "pointer": "/access_token"
  }
}
```

| 授权方式 | 主密钥与附加字段 |
| --- | --- |
| `grant=client_credentials` | 主密钥为客户端密钥。`clientAuth` 默认 `basic`，也可用 `body` |
| `grant=refresh_token`，机密客户端 | 主密钥为客户端密钥，`exchange.refreshRef` 引用刷新令牌 |
| `grant=refresh_token`，公共客户端 | `clientAuth=none`，主密钥为刷新令牌，省略 `refreshRef` |

OAuth 必填 `clientId`，`scope`、`audience` 可选。不支持交互式登录，也不自动保存轮换后的刷新令牌。

令牌端点须为固定 HTTPS 地址，不带查询串、片段或嵌入凭据。仅接受未压缩的 2xx JSON，最多 256 KiB，限时 20 秒。`pointer` 默认 `/access_token`，指向无首尾空白的非空字符串。若 OAuth 响应提供 `token_type`，其值须为 Bearer。交换失败不发业务请求。

同次尝试内的分片、探测和单片重试共用一次交换得到的令牌。任务级重试重新交换。令牌端点不会收到业务请求头、Cookie 或客户端证书。

### 自定义 JSON 或表单

选择 `auth.type=exchange`，在 `auth.exchange` 内填写 `url`、`contentType`、`body` 和可选的 `pointer`。例如从 `{"data":{"session":"…"}}` 取值用 `/data/session`。以下形式任选一项。

| 正文类型 | 填写内容 | 行为 |
| --- | --- | --- |
| `application/json` | `{"client":"reports","key":{{json:secret}}}` | 主密钥编码成带引号的 JSON 字符串 |
| `application/x-www-form-urlencoded` | `client=reports&key={{url:secret}}` | 主密钥按表单规则编码 |
| 任一上述类型 | `{{secret}}` | 从主密钥读整份已构造好的请求正文，适合多个私密字段 |

正文模板最多 16 KiB，只允许一处指定变量。

### 令牌写入方式

JWT、OAuth 2.0 和自定义交换可独立设置写入位置。字段与 `auth.type` 同级。

| 业务接口要求 | 配置片段 |
| --- | --- |
| `Authorization: Bearer …` | 省略写入设置 |
| `Authorization: Token …` | `"prefix":"Token "`，保留末尾空格 |
| `X-Session: …` | `"header":"X-Session"` |
| `Cookie: sid=…` | `"placement":"cookie","parameter":"sid"` |
| 附加 `access_token` 查询参数 | `"placement":"query","parameter":"access_token"` |

Cookie 模式写入单个值。若需多项静态 Cookie，可在普通 HTTPS 请求头里使用一个完整的密钥引用。查询参数会在发送前写入私有副本，目标站和中间日志仍可能记录它。URL 中已有同名参数时会拒绝请求。能选请求头时优先用头。

## 签名和客户端证书

- **JWT** 支持 HS、RS、PS、ES 各自的 256、384、512，以及 EdDSA（Ed25519）。HS 使用文本密钥，最少分别 32、48、64 字节。其他算法使用未加口令的单个 PEM 私钥，支持 PKCS#8、RSA PKCS#1 和 EC SEC1。RSA 2048–8192 位，ES 对应 P-256、P-384、P-521。
- `jwt.ttl` 为 1–86400 秒，`keyId` 可选。`claims` 是最多 8 KiB 的 JSON 对象字符串。不要填写自动生成的 `iat`、`exp` 及开启 `unique` 时的 `jti`。JWT 声明可读，不能放密钥。
- **AWS SigV4** 使用 Authorization 头。主密钥为 Secret Access Key，`aws.accessRef` 引用 Access Key ID，临时凭据另填 `aws.sessionRef`。`service`、`region` 须与目标匹配。不支持预签名 URL 或流式分块签名。
- **HMAC** 支持对时、自定义签名原文与头格式，见[规则及试算](SIGNING.md)。
- **双向 TLS** 分别保存证书链和私钥 PEM，仅业务站点使用。代理、解析器、对时、令牌交换和推送不使用业务客户端证书。

HMAC、JWT 和 SigV4 在每次实际请求前生成。Digest、查询密钥、HMAC、OAuth、令牌交换、JWT、SigV4 须关闭重定向。允许跳转的方式也只接受同源跳转。
