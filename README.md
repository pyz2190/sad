# DevContext

DevContext 根据故障现场和当前代码，判断一条团队经验能否用于本次任务。Go 引擎通过本地 CLI 提供统一协议，宿主保留工具执行和审批权限。

## 认领开发任务

每人选一个分工，在对应 Issue 留言「我认领 X 号」，有权限时将自己设为 Assignee。领取后先读 [JSON v1](contracts/v1/) 和 [Go 公共类型](internal/domain/)，再从最新 `main` 建分支。PR 关联对应 Issue，整个分工验收完毕再关闭。

| 认领入口 | 负责范围 | 第一天交接 |
| --- | --- | --- |
| [1号-核心与协议](https://github.com/pyz2190/sad/labels/1%E5%8F%B7-%E6%A0%B8%E5%BF%83%E4%B8%8E%E5%8D%8F%E8%AE%AE) | `contracts/v1`、`cmd/devcontext`、`internal/{domain,builder,matcher,policy}`、`internal/app/prepare.go` | 联审 v1，复核匹配用例 |
| [2号-存储与反馈](https://github.com/pyz2190/sad/labels/2%E5%8F%B7-%E5%AD%98%E5%82%A8%E4%B8%8E%E5%8F%8D%E9%A6%88) | `internal/{store,providers,gate,feedback}`、`internal/app/{propose,feedback}.go` | 受信提交读取和 SQLite 读写 |
| [3号-宿主适配](https://github.com/pyz2190/sad/labels/3%E5%8F%B7-%E5%AE%BF%E4%B8%BB%E9%80%82%E9%85%8D) | `adapters/{dsh,codex,claude-code}` | 真实 DSH 探针和模拟进程回放 |
| [4号-评测与实验](https://github.com/pyz2190/sad/labels/4%E5%8F%B7-%E8%AF%84%E6%B5%8B%E4%B8%8E%E5%AE%9E%E9%AA%8C) | `internal/evaluation`、`.devcontext`、`testdata`、CI 和实验脚本 | checkout 示例仓和旧原型向量来源 |

## 快速验证

使用 Go 1.22 或更高版本。基础引擎只依赖标准库。Windows PowerShell 下运行以下命令。

```powershell
go test ./...
go vet ./...
go build -o bin/devcontext.exe ./cmd/devcontext
Get-Content -Raw -Encoding utf8 contracts/v1/prepare.request.json | .\bin\devcontext.exe prepare --json
```

macOS 或 Linux 下可直接运行 `go run ./cmd/devcontext prepare --json < contracts/v1/prepare.request.json`。

当前版本只打通输入校验与没有受信规则集时的返回路径。合法请求会得到以下结果。

```json
{"v":1,"request":"r7","epoch":8,"ruleset":"none","items":[]}
```

`items: []` 表示没有可交付建议，不代表验证通过。Git、SQLite、事实采集与完整策略接入前，真实 CLI 不会返回建议。基础 CI 只检查格式、构建、静态检查和 Go 测试。受信分支检查及宿主实测由对应 Issue 跟踪。

### 插件联调

安装 Node.js 后，用测试进程替身模拟不同回包。它只读取本地样例，禁止注册为正式引擎。

```powershell
Get-Content -Raw -Encoding utf8 contracts/v1/prepare.request.json | node adapters/fixture-cli.mjs caution
```

将最后一个参数换成 `empty`、`apply`、`stale`、`invalid` 或 `timeout`，可分别测试空结果、建议、请求标识不符、乱码和超时。真实适配器须限制等待时间至 300 ms，丢弃异常响应并继续宿主流程。测试替身不能证明模型收到提示。

## 验收基线

- [匹配测试](internal/matcher/matcher_test.go) 固定了三值真值表、支付边界与按设计维度重建的 108 组矩阵。矩阵预期为 1 真、15 未知、92 假。原型 114 组和 17 项单测的原文件尚未导入，两组数量有重叠。
- [C48](testdata/payment/C48.jsonl) 覆盖 [payment_valid](testdata/payment/payment_valid.json) 中的字段。历史库是 PostgreSQL，当前库是 MySQL 时必须弃权。当前只断言匹配与动作上限。接入交付链后还须检查正文中不出现禁止内容。
- 第 2 天联调 `payment.retry`，第 3 天功能封板，第 4 天复验 V1–V7 和实验数据，第 5 天只修缺陷并排练。[交接和演示清单](docs/handoff.md) 记录共同验收口径。
