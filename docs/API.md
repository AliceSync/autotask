# 本机管理 API

管理地址与 Web 控制台相同，以下路径均从根路径开始。示例为静态数据，不会自动创建任务。

## 身份和数据格式

访问入口强制检查本机回环来源、Host 和浏览器 Origin。除登录和前端资源外，管理请求须携带 `Authorization: Bearer <token>`。可使用启动访问密钥或登录接口签发的会话值。两者都具有完整管理能力。不要放进查询字符串或不可信客户端。

非 GET 接口使用 `Content-Type: application/json`，没有附加字段时传 `{}`。抓包接口单独使用 `text/plain`。JSON 请求上限 2 MiB，采用已知字段校验。响应时间为 RFC 3339 字符串，ID 为不透明字符串。程序不会通过返回值提供密钥明文。

| 方法和路径 | 请求 | 成功响应 |
| --- | --- | --- |
| `POST /api/login` | `{"token":"访问密钥"}` | `{"session":"浏览器会话值"}`。12 小时有效，最多 32 个会话 |
| `POST /api/logout` | `{}` | 撤销当前浏览器会话。不会撤销进程访问密钥 |
| `GET /api/state` | 可带 `If-None-Match` | 任务摘要、运行摘要、密钥名、实例能力、时间等。未变化时返回 304 |
| `PUT /api/limits` | `{"revision":0,"workers":4,"downloads":4,"connections":8}` | 保存并返回并发上限及新版本，必须提交当前 `limits.revision` |
| `POST /api/pause` | `{"paused":true}` 或 `{"paused":false}` | 修改全局暂停状态 |
| `POST /api/preview` | 一个 Trigger | 未来至多 5 个时刻。手动与事件返回空列表 |
| `POST /api/check` | 一个 Spec | 展开后的 action、最多 3 个 dates、密钥名称 keys、提醒 warnings。不会执行 |
| `POST /api/capture` | UTF-8 文本，最大 8 MiB | 返回 drafts 和 ignored。每条草稿包含 format、request、warnings、removed。识别出签名备份时附加 backupServer |
| `POST /api/preview-items` | `source` 文本、可选 `base`、`processor`、`output` | 本机解析订阅样本，返回统计与最多 5 条内容 |
| `GET /api/inbox` | 可选 `task`、`q`、`unread=true`、`page=1` | 订阅来源、统计与每页最多 20 条记录 |
| `POST /api/inbox/read` | `{"ids":["条目ID"],"read":true}` | 将选择项标为已读，false 为未读 |
| `DELETE /api/inbox` | `{"ids":["条目ID"]}` | 只删除所选记录，不重置去重进度 |
| `POST /api/definition` | `{"format":"autotask/v2","task":...}` | 经过校验的停用 Spec，不保存。也接受 `autotask/v1` |
| `POST /api/tasks` | 一个 Spec | 201，已保存的 Task |
| `GET /api/tasks/{id}` | 无 | 当前完整 Task |
| `GET /api/tasks/{id}/export` | 无 | JSON 任务定义，自动执行强制关闭 |
| `PUT /api/tasks/{id}` | `{"revision":1,"spec":...}` | 新版本 Task，完整替换定义 |
| `POST /api/tasks/{id}/enabled` | `{"revision":1,"enabled":true}` | 新版本 Task。仅手动任务没有自动开关 |
| `DELETE /api/tasks/{id}` | `{"revision":1}` | 删除定义和订阅进度，保留运行历史、收件箱条目和已发布文件 |
| `DELETE /api/tasks/{id}/checkpoint` | `{"revision":1}` | 任务空闲时清理未完成分片，已发布的文件保留 |
| `POST /api/tasks/{id}/run` | `{"revision":1,"params":{"team":"示例"}}` | 202，`{"id":"运行 ID"}`。params 可省略 |
| `GET /api/runs/{id}` | 无 | 运行详情，包含已选择保留的输出 |
| `POST /api/runs/{id}/verify` | `{}` | 校验历史中成功保存的文件。只读取记录指定的位置，匹配返回 `{"ok":true}` |
| `POST /api/runs/{id}/cancel` | `{}` | 请求取消排队或执行中的任务 |
| `POST /api/events` | `{"name":"demo.ready","data":"文本"}` | 202，匹配数 matched、提交数 queued、跳过数 skipped、运行数组 ids |
| `PUT /api/secrets/{key}` | `{"value":"非空密钥值"}` | 新增或替换。当前队列仍使用提交时的值 |
| `DELETE /api/secrets/{key}` | `{}` | 删除。被已启用任务引用时拒绝 |

成功且没有额外内容时返回 `{"ok":true}`。错误体通常为 `{"error":"原因"}`。常见响应包括 400 配置无效，401 身份过期，403 访问来源被拒绝，404 记录不存在，409 版本冲突、忙或暂停，413 导入超限，415 内容类型不符，429 登录限流，503 队列已满、服务停止或存储异常。收到 409 后应重新读取任务并核对差异，再决定是否提交。

## 并发设置

`GET /api/state` 的 `limits` 包含 `revision`、`workers`（1–16）、`downloads`（1–16）和 `connections`（1–32）。初始值依次为 0、4、4、8。使用 `PUT /api/limits` 时一次传入四项，过期版本返回 409。`running`、`downloading`、`connections` 是对应的当前占用量，调低配额时占用量可能短时高于上限。顶层 `workers` 保留兼容。`tasks[].checkpoint` 为 true 时表明已检测到该任务的续传索引。

`downloads` 和 `connections` 分别限制文件和版本归档任务数、这些任务正在传输的请求数。HTTP/2 多路复用时，连接配额仍按并行请求占用。任务自己的 `action.output.connections` 只控制单个文件。

## 任务定义

导出格式为 `autotask/v2`。导入、保存与加载可接收旧版 `action.type=download` 和 `action.type=backup`，后端在校验前转换成网络请求。文件设置移至 `action.output`，旧服务根地址补全 `/api/backup` 并使用 `auth.type=bitwarden-go`。导出不包含本机密钥值、运行历史、订阅进度或收件箱记录。普通字段以及请求业务数据仍需人工脱敏。

Task 是 Spec 加上 `id`、`revision`、`created`、`updated` 和可选的 `next`。新建时只提交 Spec。更新、开关、手动执行和删除须传入读取到的 `revision`。编辑中的运行仍使用原快照。

```json
{
  "name": "演练 · 发送日报事件",
  "notes": "没有订阅者也可运行",
  "enabled": false,
  "trigger": {"type": "manual", "zone": "Asia/Shanghai"},
  "params": {"team": "示例小组"},
  "action": {
    "type": "event",
    "event": {"name": "demo.ready", "data": "{{team}} {{date}}"}
  },
  "policy": {
    "timeout": 60,
    "retries": 0,
    "backoff": 3,
    "successEvent": "",
    "failureEvent": ""
  }
}
```

- `name` 为 1 到 100 个字符。说明 `notes` 上限 4 KiB。`params` 最多 64 个字符串参数，每个值最多 16 KiB，不能覆盖内置变量。
- 普通参数和密钥名匹配 `[A-Za-z_][A-Za-z0-9_]{0,47}`，区分大小写。事件名支持汉字、英文字母、数字、下划线，可在首字符后使用点和短横线，最多 64 个字符。
- `policy.timeout` 为 1–86400 秒，默认 60。`retries` 为 0–5 次。`backoff` 为 1–3600 秒，默认 3。填入后续事件名可在最终结果确定后触发其他任务。

### 后续事件

`policy.successEvent` 和 `policy.failureEvent` 为命名事件。失败事件总是传运行 ID。成功事件用 `policy.successData` 选择一项。下游事件触发任务通过 `{{event_data}}` 读取文本值。

| successData | 含义与条件 |
| --- | --- |
| `run_id` 或省略 | 上游运行 ID |
| `http_status` | 检查响应、保存文件或版本归档的状态码。分片成功记为 206 |
| `file` | 保存文件或版本归档的相对路径，分别以 `downloads/` 或 `backups/` 开头 |
| `sha256` | 保存文件或版本归档得到的 SHA-256 |
| `json` | 仅用于未引用密钥的检查响应任务。`policy.jsonPointer` 必填 |
| `count` | 收件箱本批新增条数的十进制文本 |
| `first_title`、`first_link`、`first_attachment` | 新条目中的首条标题、链接或附件地址。地址缺失时不发该事件 |
| `items` | 最多 16 KiB 的 JSON 文本，含本批 `total`、`items`、`truncated`。仅在条目边界截断 |

收件箱在有新增内容时才派发成功事件，每批最多一次。经过密钥引用的订阅只允许 `run_id` 或 `count`。字段可能来自不可信来源，不能把它们直接作为指令执行。

JSON Pointer 从 `/` 开始，最多 32 层及 512 字节。`~0` 和 `~1` 分别表示 `~` 和 `/`。例如 `/data/files/0/id` 取数组首项的 id。只接受 2 MiB 内的有效 UTF-8 JSON 文档，目标必须是 16 KiB 内的字符串、数字或布尔值，不允许含 NUL。缺失、null、对象、数组和错误路径均导致请求失败。不要选择敏感字段。使用预览后仍会按预览选项保留正文片段。

`policy.onlyOnChange` 默认为 false。只支持 `json`、`http_status` 和非签名文件输出的 `sha256`。开启时，若该任务上次成功入队至少一个订阅者，且选定的文本值与当时相同，本次不再发成功事件。保存在内部状态中的比较摘要跨重启保留。修改动作、普通参数、成功事件名称或传递字段，以及关闭此选项后保存时重置。调整调度和启停会保留比较记录。比较范围为整项任务，手动覆盖参数与定时触发共用一份记录。它不等待下游执行成功。参见 [查询版本示例](../examples/query-version.json) 与 [下载示例](../examples/download-version.json)。

### Trigger

| type | 额外字段 |
| --- | --- |
| `manual` | 无，`enabled` 必须为 false |
| `once` | `at`，带偏移的时间，例如 `2030-01-01T09:00:00+08:00` |
| `interval` | `every`，1–31536000 整数秒 |
| `daily` | `clock`，例如 `09:30` |
| `weekly` | `clock` 和 `days`，例如 `[1,3,5]`，0 为星期日 |
| `cron` | `cron`，例如 `0 9 * * 1-5` |
| `event` | `event`，例如 `demo.ready` |

`zone` 可省略，默认使用服务端 Local 时区，也可传入有效的 IANA 时区名。接口预览从当前时间开始，已运行的间隔计划会继续使用原定锚点。

### Action

`action.type` 取 `http`、`command`、`script` 或 `event`。只能包含一个与操作相符的 `request`、`program` 或 `event` 对象。网络请求还可指定 `auth`、`processor` 和 `output`。以下片段可直接放入 Spec 的 `action` 字段。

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

示例需在 `params` 中声明 `city`，密钥管理中添加 `TOKEN`。`/api/check` 只做静态检查，普通请求头和正文中的密钥用 `MASKED_名称` 代替，认证配置只返回引用。

- `method` 默认为 GET，也支持 HEAD、POST、PUT、PATCH、DELETE、OPTIONS。协议和主机必须固定，URL 不允许用户信息、密钥、空格或片段。最多 128 行、合计 64 KiB 的自定义头，允许重复，不支持自定义 Host、Content-Length 及逐跳控制字段。正文配置最多 512 KiB。
- `tls` 默认为 `standard`，可选构建还支持 `chrome`、`firefox`、`safari`，只用于 HTTPS。`follow` 默认关闭，打开后最多 5 次同源跳转。
- `expect` 默认为 `200-299`，可使用 `200,202,300-303` 形式。签名请求和订阅要求完整 200 响应，订阅另外管理条件请求的 304。
- `auth` 省略时可自行添加请求头。配置独立认证时仅接受 HTTPS 和单个 `secretRef`。`bearer` 写入 Authorization，`header` 需另指定 `header` 头名，例如 `X-Api-Key`。不得在 `request.headers` 里重复设置同名头。`bitwarden-go` 使用专用签名协议。
- `output.type` 有四种取值，见下文。未指定 `output` 时等价于 `response`。只有 `inbox` 接受 `processor`。

#### response · 检查响应

可选 `request.contains` 在响应前 2 MiB 内区分大小写查找文本。`request.preview` 可保存前 8 KiB 用于运行详情。请求使用密钥时会隐藏输出。请求默认使用未压缩响应，手动指定压缩编码可能影响文本断言。

#### file · 保存文件

`output.saveAs` 只接受单个非隐藏文件名。`maxMB` 默认 64，范围 1–4096 MiB。`sha256` 可选，填写时需为 64 位十六进制。`replace` 默认 false。文件和归档均不接受 HEAD、响应预览或文本断言。

`output.connections` 省略、0 或 1 表示单连接，不填写其余分片选项。2–16 路分片只支持无正文 GET。`chunkMB` 为 1–128 MiB，默认 4。`partRetries` 为 0–5，API 默认 0。`resume` 默认 false，开启时 `sha256` 必填。分片成功要求 `expect` 接受 200 或 206，回退到单连接时按实际状态码判断。见[分片定义](../examples/split-download.json)。

分片、归档和收件箱自动管理范围、条件和接收编码。禁止手动设置 `Range`、`If-Range`、`If-Modified-Since`、`If-Unmodified-Since`、`If-Match`、`If-None-Match` 和 `Accept-Encoding`。

#### archive · 版本归档

每次单连接保存一份完整原始响应，附有回执和校验清单。`output.maxMB` 默认 128，范围 1–4096 MiB。`sha256` 可选。`keep` 省略或 0 表示保留全部，2–1000 表示同范围保留的份数。归档使用独立目录，不设置 `saveAs` 或 `replace`。见[普通归档](../examples/archive.json)。

```json
{
  "type":"http",
  "request":{"method":"GET","url":"https://vault.example.invalid/api/backup","tls":"standard","expect":"200"},
  "auth":{"type":"bitwarden-go","secretRef":"{{secret.BW_BACKUP}}"},
  "output":{"type":"archive","maxMB":128,"keep":0}
}
```

签名认证只支持固定 HTTPS 地址，保留 `/api/backup` 后缀，可有规范的路径前缀。要求标准 TLS、无正文 GET、不跟随跳转、不附加请求头，每次重新对时与签名。仅能搭配单连接 `file` 或 `archive`。间隔触发最短 10 秒。参见[完整任务](../examples/bitwarden-go-backup.json)与[恢复边界](TRANSFERS.md)。

#### inbox · 订阅收件箱

```json
{
  "type":"http",
  "request":{"url":"https://example.invalid/feed","method":"GET"},
  "processor":{"type":"feed"},
  "output":{"type":"inbox","include":"版本\n发布","exclude":"广告","baseline":false,"firstLimit":20}
}
```

- 只接受无正文 GET。`processor.type=feed` 自动识别 RSS、Atom 或 JSON Feed，不附加映射。`json-list` 使用 `items` 指定列表路径，省略时要求根数组。每条记录的 `title` 必填，`id`、`url`、`published`、`summary`、`attachment` 可选。路径相对条目，语法遵循前述 JSON Pointer 规则。声明了 `id` 时每项都要有非空标识。见[自定义列表](../examples/json-list.json)。
- `include` 与 `exclude` 分别最多 32 行、2 KiB。按行拆分，忽略空行和大小写，在标题和摘要中匹配任一字面关键词，排除优先。`baseline=true` 首次仅记住现有标识。否则按来源顺序收录前 `firstLimit` 条，默认 20、可选 1–200。每个任务去重窗口为 768 个标识。
- 文档要求 UTF-8 和最多 500 条。支持 identity 或单段 gzip，传输和解压后分别限制 2 MiB。拒绝 XML 文档类型与外部实体声明，忽略根元素之前的样式表提示。超限、解析失败或意外的 304 不推进进度。关闭跳转且实际 URL 与请求头一致时支持 ETag 和 Last-Modified 条件请求。条目中出现的地址不会被自动访问。
- `POST /api/preview-items` 请求体是 `{"source":"<feed><entry><title>演练</title></entry></feed>","processor":{"type":"feed"},"output":{"type":"inbox"}}` 一类的对象。可用 `base` 指定相对链接的基准 URL，默认 `https://example.invalid/feed`。整个请求体仍受 2 MiB 限制。响应含 `format`、`total`、`matched`、`duplicates` 和最多 5 条 `items`。只应用解析与关键词过滤，不与已收录条目比较。
- `GET /api/state` 中 `inbox` 含 `total`、`unread`、`revision`、`limit`。任务摘要含可选 `unread` 和 `destination`。摘要和历史中的 `type` 供界面分类，可能为 `http`、`download`、`subscription` 等，旧运行还可能为 `backup`。读取、复制任务定义请使用 `GET /api/tasks/{id}`。
- `GET /api/inbox` 可按任务 ID、关键词（最多 512 字节）、未读状态和页码 1–25 过滤。结果含上述收件箱统计和 `matched`、`sources`、`items`、`page`、`pageSize`。每项含 `id`、`taskId`、`name`、`runId`、`at`、`read`、`title`，可附带 `url`、`attachment`、`published`、`summary`。来源的 `active` 表示仍是收件箱任务，与自动计划开关独立。最近 500 条按批次倒序，同批按来源顺序。
- 标记和删除只接受 1–20 个不同的条目 ID。任一 ID 找不到则整体拒绝，避免并发更新误改新到条目。删除条目保留去重进度，删除任务保留条目。

**指令 / 脚本** 使用 `type: command` 或 `type: script` 和 `program` 对象。`path` 为绝对路径，`args` 为独立字符串数组，`dir` 为可选的绝对工作目录，`stdin` 为可选标准输入。`logOutput` 默认 false。只有脚本类型接受 `script`，最多 128 KiB。脚本代码不做变量替换。

**事件** 使用 `type: event` 和 `event` 对象，含 `name` 和可选的 `data`，数据最多 16 KiB。导入示例见 [发送事件](../examples/publish.json) 和 [订阅事件](../examples/subscribe.json)。

## 运行详情

`source` 为 `manual`、`schedule` 或 `event`。`status` 可能是 `queued`、`running`、`retrying`、`success`、`failed`、`timeout`、`cancelled`、`interrupted` 或 `skipped`。`attempts` 记录真实尝试次数。`queued`、`started`、`ended` 记录相应时间，未发生的时间可能缺省。

订阅成功时 `result.subscription` 记录 `format`、`total`、`matched`、`duplicates`、`added` 和可选的 `baseline`、`unchanged`。HTTP 304 时 `unchanged=true`，本批计数为 0。已接收文档的 `result.size` 为解码后字节数。运行详情不返回条目原文或请求标记。

`parentId`、`rootId` 用于追踪事件链。`result` 可包含摘要、HTTP 状态和协议、退出码、文件名、文件字节数、SHA-256 与受限的输出。`/api/state` 省略输出内容。需要时按运行 ID 单独查询。

对文件传输，`result.transfer` 包含以下字段。进行中的进度直接从内存读取，完成后随运行结果持久化。

| 字段 | 说明 |
| --- | --- |
| `mode` | `probe` 分片探测、`single` 整体下载、`parts` 分片、`clock` 签名对时、`archive` 整份归档，旧记录还可能为 `backup` |
| `received`、`total` | 已计入文件进度的字节数和总字节数。进度含已复用的分片，重试时可能回退，未知总长记作 0 |
| `active`、`peak` | 本次尝试的活跃请求数和峰值 |
| `completed`、`parts` | 已完成片数和总片数 |
| `retries`、`reused` | 单片重试次数、复用的已校验分片数。后者为 0 时可省略 |
| `fallback` | 从分片回退到整份下载时的原因，可省略 |

直接保存文件时 `result.file` 是 `downloads/` 内的文件名。版本归档时 `result.file` 是以 `backups/` 开头的相对路径。`POST /api/runs/{id}/verify` 按成功记录重算文件大小与摘要，同一实例一次处理一份，最长 2 分钟。它不接受路径参数，找不到文件、文件被替换或摘要不符会报错。
