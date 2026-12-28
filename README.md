# AutoTask

在 Linux 上用中文 Web 控制台管理定时任务。一个 Go 可执行文件内置界面和时区数据，无需 npm 或外部数据库。默认只监听本机回环地址。

你可以定时调用接口、订阅 RSS、分片下载文件、逐次归档响应，或运行本机指令和脚本。任务之间用命名事件传递结果，通知可发往 ntfy、Bark、Gotify 和 JSON Webhook。

## 快速开始

从 GitHub Releases 下载对应的 Linux 发行包（amd64 或 arm64），解压后可直接启动。**从源码构建**需要 Linux 和 Go 1.25 或更高版本，标准版只用 Go 标准库。

```sh
./build.sh
```

在项目或发行包目录启动服务。

```sh
./bin/autotask
```

1. 在本机浏览器打开终端显示的完整登录链接。默认监听 `127.0.0.1:7810`，链接包含管理密钥，请勿分享。
2. 打开「任务模板」，搜索「演练 · 发送日报事件」，选「使用模板」并保存。
3. 在「任务总览」点击「立即运行」，核对参数后确认。在「运行历史」查看结果。新实例中这项演练不访问外网，也不执行本机程序。
4. 按 `Ctrl+C` 停止服务。关闭浏览器不会停止调度。

**已有旧版数据时**，2.2.0 只读取格式 4 的私有状态和 `autotask/v3` 任务定义，不迁移旧数据。请改用新目录启动，例如 `./bin/autotask -data "$HOME/.config/autotask-2.2"`。详见[版本变更](CHANGELOG.md)。

## 配置任务

| 用途 | 入口 |
| --- | --- |
| 手动、定时、Cron、事件触发，参数和重试 | [任务指南](docs/GUIDE.md) |
| 导入 cURL、Fetch、原始 HTTP 或 HAR | 「抓包导入」生成停用草稿，支持[示例报文](examples/request.http) |
| 收集 RSS、Atom、JSON Feed 或 JSON 列表 | [订阅指南](docs/SUBSCRIPTIONS.md) |
| 保存文件、分片续传、版本归档 | [下载与归档](docs/TRANSFERS.md) |
| Bearer、OAuth 2.0、JWT、AWS SigV4、客户端证书等 | [请求认证](docs/AUTH.md) · [HMAC 签名](docs/SIGNING.md) |
| 按实例、任务或渠道设置代理和解析器 | [代理与 DoH](docs/NETWORK.md) · [推送通知](docs/NOTIFICATIONS.md) |

内置 31 个[任务模板](examples/README.md)，默认关闭自动执行。使用前请替换示例地址，核对密钥引用、时区和接收方。

## 运行与开发

- 本机程序、回环代理和私网访问默认关闭。可在「实例设置 → 运行权限」调整，保存后立即对实例生效。**管理员可以开启本机执行，子进程具有当前系统账户的权限。** 请用普通账户运行，勿公开管理端口。
- 需要 Chrome、Firefox 或 Safari 的 TLS ClientHello 配置时，使用 `./bin/autotask-utls`。从源码运行 `./build.sh utls` 需要 Go 1.27 或更高版本，以及本机已缓存的锁定模块。构建脚本不会下载依赖。
- [启动参数、数据与恢复](docs/OPERATIONS.md) · [管理 API](docs/API.md) · [安全说明](SECURITY.md) · [贡献与检查](CONTRIBUTING.md) · [手动发布 RC 和正式版](docs/VERIFICATION.md)

项目代码采用 [MIT 许可](LICENSE)。分发二进制时请附带[第三方许可声明](THIRD_PARTY_NOTICES.md)。
