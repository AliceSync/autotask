# HMAC 动态签名

在「网络请求 → 认证方式」选择「HMAC 动态签名」。签名原文、密钥编码、算法与头格式必须和服务端约定一致。换行、空格和查询参数顺序都会影响计算。

| 编辑器预设 | 用途 | 示例 |
| --- | --- | --- |
| 通用 API | 时间、随机数、方法、请求目标和正文摘要 | [签名接口调用](../examples/hmac-api.json) |
| Webhook 正文 | 拼接时间戳和原始正文，独立发送时间戳头 | 直接选择预设 |
| 单头签名 | 时间戳和签名放在同一个头里 | [时间和签名合并到一个头](../examples/hmac-webhook.json) |
| 自定义规则 | 按服务协议配置对时和原文 | [服务端毫秒时间与正文签名](../examples/hmac-clock.json) · [密文备份](../examples/bitwarden-go-backup.json) |

## 离线试算

在「任务模板」中搜索「签名接口调用」，点击「使用模板」。将「签名预设」改为「单头签名」，点击「试算样例」。试算使用固定请求、时间、随机数和公开演示密钥 `autotask-demo-key`，不读取密钥库或向目标发送请求。

单头样例取时间 `1700000000123` 毫秒的整数秒值。签名原文如下，最后一个右花括号后没有换行。

```text
1700000000.{"event":"demo","id":7}
```

使用 HMAC-SHA256 后，试算返回的请求头如下。

```http
Content-Type: application/json
X-Webhook-Signature: t=1700000000,v1=17ad0d4528926bb58caaef7a4fd2c22d2ed17bdb91c9a710be18743a47d5a108
```

## 复用规则

在「规则 JSON」中粘贴以下 `action.auth.signing` 对象，点击「检查并应用」。也可直接提交给 `POST /api/preview-signing`。

```json
{
  "algorithm": "sha256",
  "keyEncoding": "text",
  "encoding": "hex",
  "message": "{{timestamp}}.{{body}}",
  "signatureHeader": "X-Webhook-Signature",
  "signatureValue": "t={{timestamp}},v1={{signature}}",
  "timestampFormat": "unix"
}
```

规则只含公开字段，不含密钥值、业务地址和任务计划。应用新规则后请重新选择密钥，核对原文和对时路径。不要把私密值写入规则字面量。

## 字段与计算约定

| 字段 | 用途与可用值 |
| --- | --- |
| `algorithm` | `sha256`、`sha384`、`sha512` 均表示相应的 HMAC |
| `keyEncoding` | `text` 使用原始 UTF-8 字节，`hex` 解码十六进制，`base64` 解码标准带填充 Base64。按服务端约定选择，不会猜测 |
| `encoding` | `hex` 小写，`hex-upper` 大写，`base64` 标准带填充，`base64url` URL 安全且无填充 |
| `message` | 1–4096 字节，最多 32 个变量，必须至少包含一个变量。保留空格、LF 换行及制表符。原始正文最多出现一次 |
| `signatureHeader` | 接收结果的头名，例如 `X-Signature` 或 `Authorization` |
| `signatureValue` | 默认 `{{signature}}`。允许固定前缀和组合格式，例如 `HMAC {{signature}}`。必须含一次签名，另可各含一次已参与签名的时间戳和随机数。限 512 个可打印 ASCII 字符，首尾不得有空格 |
| `timestampFormat` | 签名包含 `{{timestamp}}` 时填写 `unix` 秒、`unix_ms` 毫秒或 `rfc3339` UTC 秒精度 |
| `timestampHeader` | 独立发送时间戳的头名。若已合入签名头值，可留空 |
| `nonceFormat` | 签名包含 `{{nonce}}` 时填写 `hex`、`base64url` 或 `uuid`。每次实际请求从系统安全随机源读取 16 字节。UUID 使用 v4 格式 |
| `nonceHeader` | 独立发送随机数的头名。若已合入签名头值，可留空 |
| `clockPath` | 省略时使用本机时间。可填同一站点的绝对路径 `/api/time` 或请求所在目录的相对路径 `time` |
| `clockPointer`、`clockUnit` | 对时时一起填写。前者为 JSON Pointer，例如 `/data/time`。后者为 `s` 秒或 `ms` 毫秒，对方可返回整数或十进制数字字符串 |

时间与随机数的独立头和签名头不能重名，名称大小写视为相同。自动生成的头不能同时出现在普通请求头中，也不能覆盖 Host、连接控制、Content-Length、Range 等传输设置。

## 签名原文变量

| 可插入的变量 | 取值 |
| --- | --- |
| `{{timestamp}}` 和 `{{nonce}}` | 当前请求的时间戳和一次性随机数 |
| `{{method}}` | 大写 HTTP 方法 |
| `{{host}}` | URL 中的主机，含显式端口。国际化域名建议填写接口文档规定的 ASCII 域名 |
| `{{path}}` | 保留转义的请求路径。空路径使用 `/` |
| `{{query}}` | 不含开头问号的原始查询串，保留顺序、重复键与百分号编码 |
| `{{target}}` | 请求路径以及原始查询串。保留实际请求中的问号 |
| `{{body}}` | 参数展开后实际发出的正文。不要在签名后重新格式化 JSON |
| `{{body_sha256}}` | 正文 SHA-256 的小写十六进制结果，包括空正文 |
| `{{content_type}}` | 第一个 Content-Type 请求头的值，未设置时为空 |
| `{{range}}` | 实际请求的 Range 值。分片探测使用 `bytes=0-0`，整份请求一般为空 |

## 执行规则

- 业务请求仅允许 HTTPS，禁止重定向。使用对时时，每轮尝试先向同源固定路径发送一次 GET，不携带业务请求头、参数、正文或客户端证书。路径不能包含主机、查询串、片段、转义或上级目录。须在 10 秒内收到不超过 64 KiB 的完整、未压缩的 HTTP 200 JSON 响应。
- 每次请求、探测、分片或单片重试都会重新签名。对时后按本机单调时钟的经过时长推算当前时间。只有把时间或随机数纳入签名、且接收方实际检查时，才有对应的时效或防重放保护。
- 请求地址和正文先展开任务参数，再计算签名。签名原文不直接支持任务参数、密钥占位符或脚本。原文中的换行在网页直接输入，在 JSON 内写作 `\n`。
- 签名失败时依次比较原文字节、编码、时间单位、查询串顺序、头名和前缀。不要沿用抓包中的旧签名。此功能只生成 HMAC 请求头，其他协议见[请求认证](AUTH.md)。
