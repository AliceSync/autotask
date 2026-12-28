# 贡献指南

## 构建与检查

在 Linux 项目根目录使用已安装的 Go 工具链。脚本关闭模块下载、工具链自动下载和 VCS 查询。测试使用临时目录、本机回环服务及固定的本机程序，不读取用户实例数据。

| 构建 | 前提 | 检查 | 编译 |
| --- | --- | --- | --- |
| 标准版 | Go 1.25+ | `./check.sh` | `./build.sh` |
| uTLS 版 | Go 1.27+，已缓存 `utls.mod` 和 `utls.sum` 锁定的可信模块 | `./check.sh utls` | `./build.sh utls` |
| 两个版本 | 同 uTLS 版 | `./check.sh all` | `./build.sh all` |

`check.sh` 执行 `go vet` 和乱序测试，uTLS 版另做 `go mod verify`。格式检查使用 `gofmt -l .`。前端使用原生 HTML、CSS 和 JavaScript，修改后重新编译 Go 程序即可。

## 代码位置

| 位置 | 职责 |
| --- | --- |
| `main.go` | 命令行、监听、访问密钥和停止流程 |
| `internal/buildinfo`、`cmd/release-version` | 内嵌版本、RC 序号和正式版选版规则 |
| `.github/workflows/release.yml`、`scripts/package-release.sh` | 手动发布、离线测试和打包 |
| `internal/plan` | 任务字段、校验、变量、触发器和签名规则 |
| `internal/capture`、`internal/jsondata`、`internal/entries` | 静态抓包解析、JSON 处理和订阅解析 |
| `internal/core` | 调度、队列、权限、实例设置、密钥和持久化 |
| `internal/run` | HTTP、认证、代理、DoH、推送、文件和进程执行 |
| `internal/web` | 登录、管理 API 和内嵌静态资源 |
| `examples` | 公开任务模板与示例报文 |

## 修改约定

- 标准版只依赖 Go 标准库。可选依赖留在独立的 `utls.mod` 和 `utls.sum`。常规 `go mod tidy` 会考虑可选构建标签，可能改变默认模块的依赖。
- 新服务优先用现有任务字段和模板表达。解析、导入与预检不得执行外部输入或联系目标。新增执行能力需覆盖权限、取消、超时、失败重试、日志与副作用。
- 新模板使用停用的 `autotask/v3` 定义、保留域名和密钥引用。同步更新 `examples/catalog.go` 的显式嵌入清单、`examples/order.txt` 和[模板索引](examples/README.md)。模板可在登录前读取，禁止写入真实数据。
- 提交前运行相关检查，说明行为变化、复现方式和测试范围。安全问题见[私密报告说明](SECURITY.md)。发行核对步骤见[发布检查](docs/VERIFICATION.md)。
