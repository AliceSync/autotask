# 任务模板

在「任务模板」中按名称搜索，或用「导入任务」打开下列 JSON 文件。全部模板使用 `autotask/v3`，打开时自动执行均关闭。替换 `.invalid` 占位地址，在密钥管理中添加自己的密钥，再预检和保存。含联动的示例先配置并启用接收端。

## 事件与本机程序

| 模板 | 行为 |
| --- | --- |
| [演练 · 发送日报事件](publish.json) → [演练 · 接收日报事件](subscribe.json) | 手动发送 `demo.ready`，接收端用原数据发出 `demo.finished`。不执行程序 |
| [定时发送事件](hourly-event.json) → [处理事件数据](event-input.json) | 每小时发送 `report.ready`，接收端通过 `/bin/sh` 打印第一个位置参数 |
| [查看磁盘空间](disk.json) | 用 `/usr/bin/df` 查看根文件系统并保留输出 |

后两行涉及本机程序，需管理员开启本机执行权限。脚本和指令均使用服务账户的权限。

## 请求、订阅与文件

| 模板 | 行为 |
| --- | --- |
| [工作日接口检查](daily.json) | 周一至周五 09:00 检查接口 |
| [发送 JSON 通知](json-post.json) | 将 `message` 参数编码到 POST 正文 |
| [SOCKS5 代理和 DoH](proxy-doh.json) | 分别配置回环代理和解析器 |
| [订阅 RSS、Atom 和 JSON Feed](feed.json) | 每 30 分钟检查，首次最多收录 20 条 |
| [版本更新订阅](json-list.json) → [接收新增版本数量](release-event.json) | 首次建立基准，之后用 `releases.new` 传递新增数量 |
| [每日文件下载](report.json) | 每天 18:00 下载，按日期命名 |
| [大文件分片下载](split-download.json) | 4 路并发，每片 4 MiB，单片最多重试 2 次 |
| [查询最新文件版本](query-version.json) → [按版本下载文件](download-version.json) | 从 `/data/version` 提取版本，首次或变化时发送 `version.ready` |
| [接口响应归档](archive.json) | 每天 21:00 保存独立版本和校验清单 |
| [Bitwarden-go 密文备份](bitwarden-go-backup.json) | 同源对时、HMAC 签名、保存原始密文，不解密 |

以上日历计划使用 `Asia/Shanghai`。[原始 HTTP 报文](request.http) 用于「抓包导入」，不属于任务定义。

## 请求认证

| 类型 | 模板 |
| --- | --- |
| 静态凭据 | [Basic](basic.json) · [Cookie](cookie.json) · [请求头密钥](header-key.json) · [查询参数密钥](query-key.json) |
| 质询与证书 | [Digest](digest.json) · [客户端证书与 Bearer](client-cert.json) |
| 交换访问令牌 | [OAuth 客户端凭据](oauth-client.json) · [OAuth 刷新令牌](oauth-refresh.json) · [自定义交换](token-exchange.json) |
| 动态签名 | [JWT](jwt.json) · [S3 对象下载](aws-s3.json) |
| HMAC | [签名接口调用](hmac-api.json) · [时间和签名合并到一个头](hmac-webhook.json) · [服务端毫秒时间与正文签名](hmac-clock.json) |

[任务指南](../docs/GUIDE.md) · [认证字段](../docs/AUTH.md) · [签名规则](../docs/SIGNING.md)
