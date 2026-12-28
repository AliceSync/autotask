# 本机管理 API

使用与控制台相同的回环地址和端口。除登录外，所有管理接口都需要 `Authorization: Bearer <token>`。启动访问密钥和登录会话均有完整管理权限。请求的 Host 须与监听地址一致，提供 Origin 时必须同源。

- 非 GET 请求发送 `Content-Type: application/json`，无参数时传 `{}`。抓包导入单独使用 `text/plain`。
- JSON 请求体限 2 MiB，须为单个对象。配置字段区分大小写，拒绝未知字段、重复键和 `null`。可选字段不用时省略。业务正文按字符串传入，其中的 JSON 可包含 `null`。
- 默认成功响应为 HTTP 200，未列出返回字段的操作返回 `{"ok":true}`。时间戳用 RFC 3339，ID 按字符串处理。密钥接口不回传密钥值，普通字段不自动脱敏。

## 接口索引

### 登录与实例

| 方法和路径 | 输入 | 返回或行为 |
| --- | --- | --- |
| `POST /api/login` | `{"token":"启动访问密钥"}` | `session`，最长 12 小时。最多 32 个会话 |
| `POST /api/logout` | `{}` | 撤销当前会话，启动访问密钥仍有效 |
| `GET /api/state` | 可带 `If-None-Match` | 任务与运行摘要、实例设置、权限和当前占用。ETag 一致时返回 304 |
| `POST /api/pause` | `{"paused":true}` 或 `{"paused":false}` | 暂停或恢复接收新运行 |
| `PUT /api/permissions/{name}` | `{"revision":0,"enabled":true}` | 更新一个开关，返回完整 `capabilities` |
| `PUT /api/limits` | `{"revision":0,"workers":4,"downloads":4,"connections":8}` | 保存并返回并发上限 |
| `PUT /api/settings` | 当前 `revision` 和完整设置对象 | 整体替换网络、渠道、默认推送规则，返回新设置 |
| `POST /api/notifications/test` | `channel` 对象，可选 `taskId`、`network` | **真实发送**固定消息。返回单项投递记录，HTTP 200 仍须检查 `state` |
| `PUT /api/secrets/{key}` | `{"value":"密钥文本"}` | 新增或替换，1–16384 字节，不能含 NUL |
| `DELETE /api/secrets/{key}` | `{}` | 删除密钥。已启用任务、全局代理或推送渠道仍引用时拒绝 |

### 导入与预检

| 方法和路径 | 输入 | 返回或行为 |
| --- | --- | --- |
| `POST /api/capture` | UTF-8 报文，最多 8 MiB | `drafts`、`ignored`。草稿含 `format`、`request`、`warnings`、`removed` |
| `POST /api/definition` | 含 `format` 和 `task` 的[任务文件](../examples/publish.json) | 校验后返回停用的 Spec，不保存 |
| `POST /api/preview` | Trigger | 从当前时刻推算最多 5 个时间。手动或事件返回空数组 |
| `POST /api/check` | Spec | 草稿预检，按默认参数、示例 ID 和示例事件展开，提供最多 3 个计划时间 |
| `POST /api/preview-signing` | 单独的 `action.auth.signing` 对象 | 用公开样本返回 `method`、`url`、`key`、`message`、`headers` 等[试算结果](SIGNING.md) |
| `POST /api/preview-items` | `source` 文本、`processor`、`output`，可选 `base` | 统计及最多 5 条匹配项，不读写收件箱 |

### 任务与运行

| 方法和路径 | 输入 | 返回或行为 |
| --- | --- | --- |
| `POST /api/tasks` | Spec | 201，完整 Task |
| `GET /api/tasks/{id}` | 无 | 完整 Task |
| `GET /api/tasks/{id}/export` | 无 | `autotask/v3` 任务文件，关闭自动执行 |
| `PUT /api/tasks/{id}` | `revision` 和完整 `spec` | 替换定义，返回新版本 Task |
| `POST /api/tasks/{id}/enabled` | `{"revision":1,"enabled":true}` | 返回新版本 Task。仅手动任务不能开启 |
| `DELETE /api/tasks/{id}` | `{"revision":1}` | 删除定义和订阅进度，保留运行历史、收件箱和已发布文件 |
| `DELETE /api/tasks/{id}/checkpoint` | `{"revision":1}` | 任务空闲时清除续传缓存 |
| `POST /api/tasks/{id}/preview` | `revision`，可选 `params` | 本次手动运行预检、`runId` 和 `review`，不入队 |
| `POST /api/tasks/{id}/run` | `revision`，可选 `params`、`review` | 202，`{"id":"运行 ID"}`。提交成功不代表执行完成 |
| `GET /api/runs/{id}` | 无 | 运行详情，含选择保留的输出 |
| `POST /api/runs/{id}/cancel` | `{}` | 取消排队、执行或等待重试的运行 |
| `POST /api/runs/{id}/verify` | `{}` | 复验成功保存的文件，不接收文件路径 |
| `POST /api/events` | `{"name":"demo.ready","data":"文本"}` | 202，`matched`、`queued`、`skipped`、`ids`。可能没有订阅者入队 |

### 收件箱

| 方法和路径 | 输入 | 返回或行为 |
| --- | --- | --- |
| `GET /api/inbox` | 可选 `task`、`q`、`unread=true`、`page=1` | 来源、计数和当前页条目 |
| `POST /api/inbox/read` | `{"ids":["条目 ID"],"read":true}` | 标记已读，`false` 表示未读 |
| `DELETE /api/inbox` | `{"ids":["条目 ID"]}` | 删除选定记录，保留去重进度 |

### 错误

错误体通常是 `{"error":"原因"}`。400 表示字段无效或 JSON 过大，401 表示缺少凭据或会话失效，403 表示来源被拒绝，404 表示未找到记录，409 表示版本或确认冲突、任务忙或调度暂停，413 表示抓包超限或无法读取，415 表示媒体类型不符，429 表示登录限流，503 表示队列已满、服务停止或存储异常。遇到冲突请重新读取状态并核对变更。

## 创建并确认一次运行

以下示例只发送本机事件。在空实例中不触发外部请求。先把这份 Spec 发给 `POST /api/check`，再用同样的正文调用 `POST /api/tasks`。使用响应中的 `id` 和 `revision` 进行后续操作。

```json
{
  "name": "演练 · 发送日报事件",
  "enabled": false,
  "trigger": {"type": "manual", "zone": "Asia/Shanghai"},
  "params": {"team": "示例小组"},
  "action": {
    "type": "event",
    "event": {"name": "demo.ready", "data": "{{team}} {{date}}"}
  },
  "policy": {"timeout": 10}
}
```

**预检**　向 `POST /api/tasks/{id}/preview` 提交任务版本和本次参数。省略的参数沿用默认值，只允许已声明的参数，空值和多行文本会保留。

```json
{"revision":1,"params":{"team":"研发组"}}
```

**确认**　核对预检结果，将返回的 `review` 代入下方请求。保持版本和参数不变，提交给 `POST /api/tasks/{id}/run`。返回的 `id` 与预检的 `runId` 相同。

```json
{"revision":1,"params":{"team":"研发组"},"review":"替换为预检返回的值"}
```

| 预检字段 | 说明 |
| --- | --- |
| `action`、`keys`、`warnings` | 展开后的执行内容、业务密钥引用名和提醒。预检不联网、不解密密钥，普通参数可见 |
| `dates` | 草稿预检的计划时间。已保存任务的手动预检不推算计划 |
| `runId`、`review` | 仅手动预检返回。手动运行的事件名和数据均为空，时间变量以实际提交为准 |
| `route`、`clockURL` | 生效网络和可选的签名对时地址 |
| `notifications`、`noticeEvents` | 渠道的 `name`、`type`、`network` 及规则的触发条件 |
| `subscribers` | 当前启用的直接订阅者，每项含 `taskId`、`revision`、`name`、`event`、`type`。分派时仍会重新检查 |

若提交响应丢失，先查 `GET /api/runs/{runId}`。确需重发时复用原 `review`、版本和参数。配置一致且确认仍有效时，已成功提交的请求返回原编号，未成功提交的请求尝试入队。

- 当前进程按生成顺序保留最近 512 次运行预检。标识被淘汰、服务重启、任务版本、参数、直接订阅者、密钥、实例设置、权限或并发配置变化，都可能使确认失效。
- 省略 `review` 或重新预检代表独立提交。防重复提交不消除任务重试的外部副作用。目标支持时可用 `{{run_id}}` 作为同一次运行的幂等键。

## 实例状态与设置

`GET /api/state` 返回 `version`、`started`、`now`、`directory`、`paused`、`fault`、`tasks`、`runs`、`secrets`、`inbox`、`historyLimit` 及下列设置与计数。`secrets` 仅含名称。计算 ETag 时忽略 `now`。

| 对象 | 字段与规则 |
| --- | --- |
| `capabilities` | `exec` 允许本机程序，`localProxy` 允许回环代理，`private` 允许私网和回环，`utls` 允许浏览器 TLS。只读 `utlsBuilt` 表示构建能力 |
| `limits` | `workers` 1–16、`downloads` 1–16、`connections` 1–32，初始为 4、4、8。一次提交三项 |
| `settings` | `network` 为[默认代理和 DNS](NETWORK.md)，`channels` 为渠道数组，`notify` 为[全局通知规则](NOTIFICATIONS.md)。省略渠道或规则会清空对应设置，不能删除任务仍引用的渠道 |
| 顶层计数 | `running`、`downloading`、`connections` 为当前占用。降低上限后占用可能暂时超过新值 |
| `tasks[]` | 摘要中 `blocked` 为受限原因，`blockedPermission` 为可定位的开关，`checkpoint` 表示有续传索引，`unread` 表示未读数。用详情接口获取完整定义 |

三个设置对象各自维护 `revision`，初始值为 0。更新前先读取对应修订号。四个权限开关共享 `capabilities.revision`。权限接口一次只改一项，成功后立即对实例生效。标准版不能切换 `utls`。权限不会随任务文件导入。

## 任务字段

- **Spec** 是任务定义本身。**Task** 在同一层增加 `id`、`revision`、`created`、`updated` 和可选 `next`。创建时仅传 Spec。更新传 `revision` 和 `spec` 两个字段，后者完整替换定义。
- 导入导出的文件包含 `format` 和 `task`，值分别为 `autotask/v3` 和 Spec。文件不带密钥库、渠道配置或运行数据。普通字段与引用名称可见。跨实例使用前核对渠道 ID 和密钥名。
- `name` 为 1–100 字符，`notes` 最多 4 KiB。`params` 最多 64 个字符串值，各限 16 KiB。参数和密钥名匹配 `[A-Za-z_][A-Za-z0-9_]{0,47}`，参数不能覆盖[内置变量](GUIDE.md)。
- `policy.timeout` 每次尝试 1–86400 秒，默认 60。`retries` 0–5 次，默认 0。`backoff` 1–3600 秒，默认 3。计划和启停字段为 `trigger`、`enabled`。任务级 `notify` 可省略、继承、关闭或自定义。

### 触发器 trigger

| `type` | 额外字段 |
| --- | --- |
| `manual` | 默认类型，`enabled` 必须为 false |
| `once` | `at` 为含时区的 RFC 3339 时间，年份 1970–9998，可带 1–9 位小数秒。例 `2030-01-01T09:00:00+08:00` |
| `interval` | `every` 为 1–31536000 的整数秒 |
| `daily` | `clock` 为 `HH:MM`，例如 `09:30` |
| `weekly` | `clock` 和 `days`，例如 `[1,3,5]`，0 为周日，最大 6 |
| `cron` | `cron` 为五段表达式，例如 `0 9 * * 1-5` |
| `event` | `event` 为事件名，例如 `demo.ready` |

`zone` 默认使用服务进程的 Local 时区，可指定 IANA 时区。计划预览从当前时刻计算，不读取已保存的调度进度。查询已启用任务的下次执行时间请读 `Task.next`。

### 操作 action

每项操作只提供一个与 `type` 对应的对象。

| `type` | 对象 | 字段 |
| --- | --- | --- |
| `event` | `event` | `name` 和可选 `data`，数据最多 16 KiB，不能引用密钥 |
| `command` | `program` | 固定绝对路径 `path`、独立参数数组 `args`、绝对工作目录 `dir`、标准输入 `stdin` 和 `logOutput`。默认目录 `/`，默认不记录输出 |
| `script` | `program` | 同指令，`path` 指向支持的解释器，另填 `script`，最多 128 KiB，禁止代码变量替换 |
| `http` | `request` | 可在 `action` 下另配 `auth`、`identity`、`network`、`processor`、`output` |

事件名可含汉字、英文字母、数字、下划线，首字符之后还允许点和短横线，最多 64 个字符。程序最多 128 个参数，单个原始值限 16 KiB，标准输入模板限 128 KiB。程序省略 `action.network` 时不注入网络变量，显式传 `{}` 时使用实例网络。

### HTTP 请求

下面的对象放在 Spec 的 `action` 字段。需在 `params` 声明 `city`，实际运行前在密钥管理中添加 `TOKEN` 并替换地址。

```json
{
  "type": "http",
  "request": {
    "method": "POST",
    "url": "https://example.invalid/check?city={{url:city}}",
    "headers": [{"name":"Content-Type","value":"application/json"}],
    "body": "{\"city\":{{json:city}}}",
    "tls": "standard",
    "expect": "200-299",
    "contains": "ok",
    "preview": false,
    "follow": false
  },
  "auth": {"type":"bearer","secretRef":"{{secret.TOKEN}}"},
  "output": {"type":"response"}
}
```

`/api/check` 不联系目标。请求头和正文中的密钥使用 `MASKED_名称` 占位，认证字段保留引用。

- `method` 默认为 GET，也支持 HEAD、POST、PUT、PATCH、DELETE、OPTIONS。`url` 模板限 16 KiB，协议和主机固定，不允许用户信息、密钥、空格或片段。最多 128 行、合计 64 KiB 的自定义头，允许重复，不支持自定义 Host、Content-Length 及逐跳控制字段。`body` 最多 512 KiB，`contains` 最多 4 KiB。
- `tls` 默认为 `standard`，可选构建还支持 `chrome`、`firefox`、`safari`，只用于 HTTPS。`follow` 默认关闭，打开后最多 5 次同源跳转。
- `expect` 默认为 `200-299`，可使用 `200,202,300-303` 形式。订阅使用完整 200 响应，另行管理条件请求的 304。
- `auth` 可省略。独立认证需 HTTPS 及 `secretRef`。`type` 取 `bearer`、`header`、`basic`、`digest`、`cookie`、`query`、`hmac`、`oauth2`、`exchange`、`jwt`、`aws4`。`identity` 为可叠加的双向 TLS 证书和私钥引用。不重复填写自动管理的认证头。完整字段和例子见[认证选择](AUTH.md)。
- `output.type` 有四种取值，见下文。未指定 `output` 时等价于 `response`。只有 `inbox` 接受 `processor`。

HMAC 规则见[签名指南](SIGNING.md)。`POST /api/preview-signing` 的 `key` 是按规则编码的公开演示值，`headers` 中每个头的值是字符串数组。

#### response · 检查响应

可选 `request.contains` 在响应前 2 MiB 内区分大小写查找文本。`request.preview` 可保存前 8 KiB 用于运行详情。使用主认证、客户端证书或业务密钥时不显示响应预览。请求默认使用未压缩响应，手动指定压缩编码可能影响文本断言。

#### file · 保存文件

`output.saveAs` 只接受单个非隐藏文件名。`maxMB` 默认 64，范围 1–4096 MiB。`sha256` 可选，填写时需为 64 个十六进制字符。`replace` 默认 false。文件和归档均不接受 HEAD、响应预览或文本断言。

`output.connections` 省略、0 或 1 表示单连接，不填写其余分片选项。2–16 路分片只支持无正文 GET。`chunkMB` 为 1–128 MiB，默认 4。`partRetries` 为 0–5，API 默认 0。`resume` 默认 false，开启时 `sha256` 必填。分片成功要求 `expect` 接受 200 或 206，回退到单连接时按实际状态码判断。见[分片定义](../examples/split-download.json)。

两类文件输出都支持 `minBytes` 最小长度和 `mediaType` 确切类型，例如 `application/json`，不含参数或通配符。`rangePolicy` 只在分片时指定，默认为 `auto`。`strict` 不接受整份回退，`range` 允许没有强 ETag 或预期摘要的分片，仍要求区间、长度和已有版本标记一致。动态内容可能拼入不同版本。详见[策略表](TRANSFERS.md)。

分片、归档和收件箱自动管理范围、条件和接收编码。禁止手动设置 `Range`、`If-Range`、`If-Modified-Since`、`If-Unmodified-Since`、`If-Match`、`If-None-Match` 和 `Accept-Encoding`。

#### archive · 版本归档

每次成功后以独立目录发布一份完整原始响应，附带回执和校验清单。`maxMB` 默认 128，范围 1–4096 MiB。`keep` 为 0 或省略时保留全部，2–1000 表示同范围保留份数。`saveAs` 省略时用 `payload.bin`。不可设置 `replace`。并发、续传、媒体类型、最小长度和摘要字段与 `file` 相同。

```json
{
  "type": "http",
  "request": {"method":"GET","url":"https://example.invalid/releases/archive"},
  "output": {
    "type":"archive","saveAs":"release.bin","keep":0,"maxMB":1024,
    "connections":4,"chunkMB":8,"partRetries":2,"rangePolicy":"auto",
    "mediaType":"application/octet-stream","minBytes":1
  }
}
```

参见[普通归档](../examples/archive.json)、[签名归档模板](../examples/bitwarden-go-backup.json)与[文件约定](TRANSFERS.md)。

#### inbox · 订阅收件箱

```json
{
  "type":"http",
  "request":{"url":"https://example.invalid/feed","method":"GET"},
  "processor":{"type":"feed"},
  "output":{"type":"inbox","include":"版本\n发布","exclude":"广告","baseline":false,"firstLimit":20}
}
```

- 只接受无正文 GET。`processor.type=feed` 自动识别 RSS、Atom 或 JSON Feed，不附加映射。`json-list` 使用 `items` 指定列表路径，省略时要求根数组。每条记录的 `title` 必填，`id`、`url`、`published`、`summary`、`attachment` 可选。路径相对条目，语法遵循下文的 JSON Pointer 规则。声明了 `id` 时每项都要有非空标识。见[自定义列表](../examples/json-list.json)。
- `include` 与 `exclude` 分别最多 32 行、2 KiB。按行拆分，忽略空行和大小写，在标题和摘要中匹配任一字面关键词，排除优先。`baseline=true` 首次仅记住现有标识。否则按来源顺序收录前 `firstLimit` 条，默认 20、可选 1–200。每个任务去重窗口为 768 个标识。
- 每次读取限 2 MiB、500 条。要求完整 HTTP 200 响应，支持条件请求的 304。去重窗口、条件请求和示例见[订阅指南](SUBSCRIPTIONS.md)。
- `POST /api/preview-items` 请求体是 `{"source":"<feed><entry><title>演练</title></entry></feed>","processor":{"type":"feed"},"output":{"type":"inbox"}}` 一类的对象。可用 `base` 指定相对链接的基准 URL，默认 `https://example.invalid/feed`。整个请求体仍受 2 MiB 限制。响应含 `format`、`total`、`matched`、`duplicates` 和最多 5 条 `items`。只应用解析与关键词过滤，不与已收录条目比较。
- `GET /api/state` 中 `inbox` 含 `total`、`unread`、`revision`、`limit`。任务摘要含可选 `unread` 和 `destination`。摘要和历史中的 `type` 供界面分类，可能为 `http`、`download`、`subscription` 等。读取、复制任务定义请使用 `GET /api/tasks/{id}`。
- `GET /api/inbox` 可按任务 ID、关键词（最多 512 字节）、未读状态和页码 1–25 过滤，每页最多 20 条。结果含上述收件箱统计和 `matched`、`sources`、`items`、`page`、`pageSize`。每项含 `id`、`taskId`、`name`、`runId`、`at`、`read`、`title`，可附带 `url`、`attachment`、`published`、`summary`。来源的 `active` 表示仍是收件箱任务，与自动计划开关独立。最近 500 条按批次倒序，同批按来源顺序。
- 标记和删除只接受 1–20 个不同的条目 ID。任一 ID 找不到则整体拒绝，避免并发更新误改新到条目。删除条目保留去重进度，删除任务保留条目。

### 后续事件 policy

`policy.successEvent` 和 `policy.failureEvent` 为命名事件。失败事件总是传运行 ID。成功事件用 `policy.successData` 选择一项。下游事件触发任务通过 `{{event_data}}` 读取文本值。

| successData | 含义与条件 |
| --- | --- |
| `run_id` 或省略 | 上游运行 ID |
| `http_status` | 检查响应、保存文件或版本归档的状态码。分片成功记为 206 |
| `file` | 保存文件或版本归档的相对路径，分别以 `downloads/` 或 `archives/` 开头 |
| `sha256` | 保存文件或版本归档得到的 SHA-256 |
| `json` | 仅用于业务请求未引用密钥的检查响应任务。`policy.jsonPointer` 必填 |
| `count` | 收件箱本批新增条数的十进制文本 |
| `first_title`、`first_link`、`first_attachment` | 新条目中的首条标题、链接或附件地址。地址缺失时不发该事件 |
| `items` | 最多 16 KiB 的 JSON 文本，含本批 `total`、`items`、`truncated`。仅在条目边界截断 |

收件箱在有新增内容时才派发成功事件，每批最多一次。业务请求引用密钥的订阅只允许 `run_id` 或 `count`。字段可能来自不可信来源，不能把它们直接作为指令执行。

JSON Pointer 从 `/` 开始，最多 32 层及 512 字节。`~0` 和 `~1` 分别表示 `~` 和 `/`。例如 `/data/files/0/id` 取数组首项的 id。只接受 2 MiB 内的有效 UTF-8 JSON 文档，目标必须是 16 KiB 内的字符串、数字或布尔值，不允许含 NUL。缺失、null、对象、数组和错误路径均导致请求失败。不要选择敏感字段。开启预览后，历史记录会保留正文片段。

`policy.onlyOnChange` 默认为 false。只支持 `json`、`http_status` 和文件或版本归档的 `sha256`。开启时，若选定文本与最近一次成功分发的值相同，本次不再发成功事件。至少一个订阅者入队才算成功分发。比较摘要跨重启保留。修改动作、普通参数、成功事件名称或传递字段，以及关闭此选项后保存时重置。调整调度和启停会保留比较记录。比较范围为整项任务，手动覆盖参数与定时触发共用一份记录。它不等待下游执行成功。参见 [查询版本示例](../examples/query-version.json) 与 [下载示例](../examples/download-version.json)。

## 运行详情

`source` 为 `manual`、`schedule` 或 `event`。`status` 可能是 `queued`、`running`、`retrying`、`success`、`failed`、`timeout`、`cancelled`、`interrupted` 或 `skipped`。`attempts` 记录尝试次数。`queued`、`started`、`ended` 记录相应时间，未发生的时间可能缺省。

等待任务级重试时，`/api/state` 和详情提供 `retryAt`，表示允许再次尝试的最早时间。实际执行还受并发名额和存储状态影响。等待期间不占用任务、文件或连接名额。使用 `POST /api/runs/{id}/cancel` 可以终止剩余尝试。

详情中可选的 `retryLog` 按时间排列，记录进入任务级重试前的失败尝试。每项包含开始时间 `started`、耗时 `durationMs`、计划等待秒数 `wait`，以及可选的 `timeout`、`httpStatus` 和非零 `exitCode`。最多 5 项，最终结果仍在 `result`。该数组不附带失败尝试的正文、输出、参数或密钥，在 `/api/state` 中省略。

订阅成功时 `result.subscription` 记录 `format`、`total`、`matched`、`duplicates`、`added` 和可选的 `baseline`、`unchanged`。HTTP 304 时 `unchanged=true`，本批计数为 0。已接收文档的 `result.size` 为解码后字节数。运行详情不返回条目原文或请求标记。

`parentId`、`rootId` 用于追踪事件链。`result` 可包含摘要、HTTP 状态和协议、退出码、文件名、文件字节数、SHA-256 与受限的输出。`/api/state` 省略输出内容。需要时按运行 ID 单独查询。

匹配通知条件后，运行记录的 `notifications.deliveries` 分渠道列出 `id`、`name`、`state` 和可选的 `http`、`error`。状态为 `queued`、`sent`、`failed`、`skipped` 或 `interrupted`。此状态独立于业务 `status`。试推送返回同结构的单项记录。

对文件传输，`result.transfer` 包含以下字段。进行中的进度直接从内存读取，完成后随运行结果持久化。

| 字段 | 说明 |
| --- | --- |
| `mode` | `request` 发起请求、`probe` 分片探测、`single` 整体下载、`parts` 分片、`clock` 签名对时、`archive` 整份归档 |
| `received`、`total` | 已计入文件进度的字节数和总字节数。进度含已复用的分片，重试时可能回退，未知总长记作 0 |
| `active`、`peak` | 本次尝试的活跃请求数和峰值 |
| `requests`、`requestsPerSecond` | 本次尝试经下载配额发起的请求总数及平均每秒次数，含对时、换令牌、探测、跳转与单片重试。从首次取得配额到最后释放计时，有活跃请求时统计至当前，不足 1 秒时省略频率 |
| `completed`、`parts` | 已完成片数和总片数 |
| `retries`、`reused` | 单片重试次数、复用的已校验分片数。后者为 0 时可省略 |
| `fallback` | 从分片回退到整份下载时的原因，可省略 |

直接保存文件时 `result.file` 是 `downloads/` 内的文件名。版本归档时 `result.file` 是以 `archives/` 开头的相对路径。`POST /api/runs/{id}/verify` 按成功记录重算文件大小与摘要，同一实例一次处理一份，最长 2 分钟。它不接受路径参数，找不到文件、文件被替换或摘要不符会报错。
