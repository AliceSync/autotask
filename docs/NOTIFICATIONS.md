# 推送通知

推送默认关闭。先建渠道，再选触发条件。任务可跟随全局、单独关闭或自定义规则。推送与本机事件分别处理。

## 先配置一个失败提醒

1. 在「网络与通知 → 添加渠道」选择服务，填渠道名称和 HTTPS 地址。访问令牌、设备密钥、带凭据的完整 Webhook 地址放进密钥库。
2. 保持「渠道网络 → 跟随任务」即可沿用来源任务的代理与 DNS。若个别接收方需要其他网络，在这个渠道里覆盖。保存渠道不发送消息。
3. 需要测试时展开「试推送」。可以指定已保存的任务来模拟它的网络路径。点击「发送测试消息」并确认后，**会向该渠道发送真实的测试消息**，不执行任务。
4. 在「全局推送 → 配置」选择「默认推送」，勾选渠道和「失败或超时」，保存规则。未单独覆盖的任务以后都会按此规则发送。
5. 在单个任务的「推送通知」中选「此任务不推送」可关闭，选「自定义推送」可替换整条规则。自定义规则与全局不会重复发送。
6. 在「预检」核对生效路径。运行后到「运行历史 → 通知结果」查看各渠道是否被服务端接受。

## 渠道

每个实例最多 16 个渠道。名称限 1–60 个字符。手填服务地址必须是固定 HTTPS 地址，不包含用户信息、查询串或片段。自托管服务可带固定路径前缀。修改渠道会影响所有后续使用它的任务。删除前请在任务和默认规则里取消选择。

| 服务 | 地址和配置 | 请求内容 |
| --- | --- | --- |
| ntfy | 服务根地址，单独填主题或从 `topicRef` 取主题。优先级 1–5，0 表示省略。可选 `secretRef` | POST 至根路径，JSON 包含 `topic`、`title`、`message`。可加 Bearer 访问令牌 |
| Bark | 服务根地址或已有 `/push` 的地址，`secretRef` 为设备密钥。可选 `group` | POST 至 `/push`，设备密钥放 `device_key`，消息使用 `title` 和 `body` |
| Gotify | 服务根地址或已有 `/message` 的地址，`secretRef` 为应用令牌，优先级 0–10 | POST 至 `/message`，使用 `X-Gotify-Key` 及 `title`、`message`、`priority` |
| JSON Webhook | 完整接收地址，或用 `urlRef` 引用含签名、令牌的完整 HTTPS URL。可选 `secretRef` 和头名 `header` | POST JSON，默认含 `title`、`message`、`status`，实际任务还含 `task_id`、`run_id`。默认令牌头为 Authorization Bearer，自定义头直接发送密钥值 |

ntfy 主题名由 1–64 个英文字母、数字、下划线或短横线组成。公共主题可能被第三方订阅。需要私密通知时请配置接收方访问控制。地址、主题和模板中的普通文字明文保存。不应将敏感值写入这些字段。推送使用单独的 HTTPS 客户端，不跟随重定向，也不会复制业务头、Cookie、签名、客户端证书或响应原文。

## 触发条件与模板

| `on` | 触发时机 |
| --- | --- |
| `failure` | 最终失败或超时。任务中间重试不会反复提醒 |
| `success` | 执行成功，包括没有新条目的成功轮询 |
| `items` | 成功且收件箱新增数大于零。每批发一次 |
| `cancelled` | 本次运行被取消。与服务异常停止时的中断区分 |

多个条件按任一匹配。成功且有新增时，同时选择 `items` 和 `success` 也只会向每个渠道提交一次。标题和正文留空使用默认摘要，标题模板至多 240 字节，正文模板至多 2048 字节，展开后标题超过 256 字节或正文超过 3000 字节时，保留前段并追加截断提示。示例标题为 `{{task}} · {{status}}`，正文为 `耗时 {{duration}}，尝试 {{attempts}} 次，新增 {{added}} 条`。

| 允许插入的变量 | 含义 |
| --- | --- |
| `{{task}}`、`{{status}}`、`{{source}}` | 任务名称、中文结果、触发来源 |
| `{{time}}`、`{{duration}}`、`{{attempts}}` | 完成时间、耗时、尝试次数 |
| `{{http_status}}`、`{{bytes}}`、`{{added}}` | 业务 HTTP 状态码、字节数、订阅新增数量 |
| `{{task_id}}`、`{{run_id}}` | 本机任务与运行标识 |

只展开一次，不允许引用密钥、参数、标准输出、响应正文或原始错误。任务名和模板文本会传给所选接收方，请避免含有隐私信息。

### 自定义 Webhook 的 JSON 结构

选择「JSON Webhook」后可以点快捷按钮，或手写如下模板。这里的占位符会自动编码成 JSON 字符串，**不要额外加引号**。留空时发送默认结构。

```text
{"msgtype":"text","text":{"content":{{json:content}}}}
```

`{{json:content}}` 组合标题、换行和正文。还可用 `{{json:title}}`、`{{json:message}}`、`{{json:status}}`、`{{json:task_id}}`、`{{json:run_id}}`。这里的 status 为 `success`、`failed`、`timeout`、`cancelled` 或试推送的 `test`。字段名固定，允许嵌套。模板最多 8 KiB，含 1–16 处变量，展开后必须是无重复字段的 JSON 对象，最多 64 KiB。

## API 示例

`PUT /api/settings` 整体替换设置。先从 `GET /api/state` 读取 `settings`，保留最新 `revision` 及其他配置。使用下例前，替换占位地址，创建 `TOPIC` 主题密钥和 `HOOK_URL` 完整 HTTPS 地址密钥。

```json
{
  "revision": 0,
  "network": {"proxy":{"mode":"direct"},"dns":{"mode":"system"}},
  "channels": [
    {"id":"phone","name":"手机","type":"ntfy","url":"https://push.example.invalid/","topicRef":"{{secret.TOPIC}}","network":{}},
    {"id":"ops","name":"值班","type":"webhook","urlRef":"{{secret.HOOK_URL}}","payload":"{\"text\":{{json:content}}}","network":{"proxy":{"mode":"global"}}}
  ],
  "notify": {"mode":"custom","channels":["phone"],"on":["failure"]}
}
```

在任务顶层配置 `"notify":{"mode":"custom","channels":["phone","ops"],"on":["items","failure"]}` 可以只接收新增或失败通知。任务省略该字段或用 `inherit` 跟随全局，`off` 单独关闭。全局省略或用 `off` 关闭。渠道 `id` 必须唯一且由 1–64 个英文字母、数字、下划线、短横线组成。导出任务只包含选中的渠道 ID 和该任务规则，在另一实例导入后请核对并重新绑定。

## 投递结果

最终运行记录提交后，通知进入独立的 64 项等待队列，由两路工作协程发送，每次限时 12 秒。队列饱和、配置问题、拒收和服务停止都会在运行详情单独标记。不会因为通知失败而重做业务，不会在重启后自动重发可能已被接收的消息。

| `notifications.deliveries[].state` | 含义 |
| --- | --- |
| `queued` | 等待发送或正在处理 |
| `sent` | HTTP 2xx。Bark 还要求不超过 64 KiB 的 JSON 响应，数字字段 `code` 为 200。ntfy 和 Gotify 拒绝 HTML 登录页。设备是否收到需另行确认 |
| `failed` | 配置、网络、响应或超时失败 |
| `skipped` | 队列已满 |
| `interrupted` | 服务停止、投递中断或所需权限被撤销，无法确认是否已送达 |

若网络本身故障，沿用该网络的失败通知也可能失败。可另设一个走独立网络的渠道。更多组合见[网络说明](NETWORK.md)。
