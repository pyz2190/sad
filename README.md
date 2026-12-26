# DevContext

**开发与评审基线**　[DC-01 / DC-02 有条件批准的设计](docs/design-baseline.md) · [需求追踪矩阵](docs/requirements.md) · [P0 验收](docs/handoff.md)。运行形态采用本地优先，DSH 后续完整模型请求须纳入验收。下方五天计划和既有实验是历史记录。

DevContext 根据故障现场和当前代码，判断一条团队经验能否用于本次任务。Go 引擎通过本地 CLI 提供统一协议，宿主保留工具执行和审批权限。

[Backlog](docs/backlog.md) · [开发方案](#开发方案) · [认领开发任务](#认领开发任务) · [快速验证](#快速验证) · [验收基线](#验收基线) · [联调与答辩清单](docs/handoff.md)

**当前进度**　CLI 已接通受信 Git、SQLite、现场采集、策略、草稿、反馈和规则变更检查。[本地采集、审核、发布及撤销](docs/local-review.md) · [复现与演示](experiments/README.md) · [八题配对实验和性能报告](experiments/results/report.md) · [DSH 与 Hook 接入](adapters/dsh/README.md)。下文保留原五天开发方案。

## Backlog

[可认领](https://github.com/pyz2190/sad/issues?q=is%3Aissue%20label%3Abacklog%20is%3Aopen%20label%3Astatus%3Aready%20no%3Aassignee%20sort%3Acreated-asc) · [进行中](https://github.com/pyz2190/sad/issues?q=is%3Aissue%20label%3Abacklog%20is%3Aopen%20label%3Astatus%3Ain-progress) · [已阻塞](https://github.com/pyz2190/sad/issues?q=is%3Aissue%20label%3Abacklog%20is%3Aopen%20label%3Astatus%3Ablocked%20sort%3Acreated-asc) · [已完成](https://github.com/pyz2190/sad/issues?q=is%3Aissue%20label%3Abacklog%20is%3Aclosed%20reason%3Acompleted) · [五天里程碑](https://github.com/pyz2190/sad/milestone/1)

本轮按 [23 条用户故事和 2 项工程任务](docs/backlog.md#五天交付清单) 跟踪。先[认领分工](#认领开发任务)，再从[本组可认领项](docs/backlog.md#从自己的分工开始)选取子任务。每项都列出前置依赖、Given / When / Then 验收标准和交付证据。

## 开发方案

四个人用同一个 `checkout` 支付故障联调。DSH 提取失败线索，调用本地 `devcontext prepare --json`。Go 引擎从受信 Git 提交读取规则，结合历史故障和当前工作区做三值判断。SQLite 保存事实版本、决策与反馈。宿主只展示允许交付的提示，执行操作仍由用户和宿主决定。

### 认领开发任务

在下表的分工总单留言「我认领 X 号」，有权限时将自己设为 Assignee。开工时在具体子任务上登记负责人，从最新 `main` 建分支。PR 关联并关闭已验收的子任务，每天在总单同步进度。整组验收后再关闭总单。

| 认领入口 | 负责范围 | 主要交付 |
| --- | --- | --- |
| [1 号 · 核心引擎与协议](https://github.com/pyz2190/sad/issues/1) | `contracts/v1/`、`cmd/devcontext/`、`internal/{domain,builder,matcher,policy}/`、`internal/app/prepare.go` | JSON v1、Go 接口、事实归并、三值匹配、交付策略与 CLI 入口 |
| [2 号 · 存储、准入与反馈](https://github.com/pyz2190/sad/issues/2) | `internal/{store,providers,gate,feedback}/`、`internal/app/{propose,feedback}.go` | 受信 Git、SQLite、现场采集、Value Gate、草稿、撤销与反例导出 |
| [3 号 · 宿主适配与故障测试](https://github.com/pyz2190/sad/issues/3) | `adapters/dsh/`、`adapters/codex/`、`adapters/claude-code/` | DSH 真实接入、Codex Hook 和回放、Claude Code 事件映射、超时与取消 |
| [4 号 · 评测与实验](https://github.com/pyz2190/sad/issues/4) | `internal/evaluation/`、`.devcontext/`、`testdata/`、CI 配置和实验脚本 | checkout 示例仓、L1 变更检查、L2 隔离复现、受保护分支 CI、对照实验与压测 |

### 第 1 天 · 确认接口，验证真实 DSH

上午用两小时共同核对 [JSON v1 请求、响应和事件](contracts/v1/) 与 [Go 公共类型](internal/domain/)。1 号提交确认后的版本，其余三人同步后并行开发。

- **1 号和 4 号**核对独立重建的 114 组匹配用例与 17 项重叠边界测试的预期。4 号把用例整理进 `testdata/`，准备含坏提交、修补提交和固定测试的 `checkout` 仓库。在 `payment.retry` 之外再放 4～5 条规则，让普通检索也能召回看似相关的干扰项。
- **2 号**从受信分支固定提交读取规则，检查路径越界和符号链接。建好 `run`、`decision`、`fact_head`、`event`、`rule_index` 五张表并验证读写。
- **3 号优先做真实 DSH 探针**。先用约 50 行 TypeScript 在 Cordis 中验证 `tools/result` 能取得失败输出、`agent/pre-step` 能启动本地进程、`agent.inject()` 的测试标记能在后续模型请求中看到。记录宿主版本和脱敏证据，再接[模拟 CLI](#插件联调)。

**晚间交接**　目标是跑通 114 组匹配用例、演示 Git 和 SQLite 读写、让 DSH 调通模拟 CLI。保留预期来源，避免重复计数。

### 第 2 天 · 打通支付故障的端到端流程

1 号隔离项目、历史故障、当前工作区、当前验证四类事实，按来源流和序号归并。2 号接入 Git、工作区和 CI 采集。3 号将 DSH 切到真实二进制，限制总等待时间为 300 ms，取消时终止子进程，丢弃迟到回包。

4 号完成 L1 结构化条件求差并自动生成边界输入。放宽到 `service/` 时应找出购物车反例，新增 `maintenance` 时应列出新增命中，改宽 `hint` 时应逐行标红并使旧审批失效。L2 在隔离的 Docker 环境里用同一测试复现坏提交的目标失败，确认修补提交通过该测试和保护性回归。

**晚间联调**　固定历史 CI 数据库为 PostgreSQL，保持其余前提成立。在 `suggest` 模式下只改变当前测试库，按顺序验证以下三步。

| 当前库 | 预期判定与动作 | 在宿主中检查 |
| --- | --- | --- |
| 未知 | `UNKNOWN → caution` | 只询问数据库类型，不给重试步骤 |
| PostgreSQL | `TRUE → apply` | 证据补齐后展示一次已审核的诊断建议 |
| MySQL | `FALSE → abstain` | 记录旧决策失效，返回 `items: []`，不再提示重试 |

### 第 3 天 · 补齐功能，晚间封板

- **1 号**完成 `init`、`doctor`、主动查询 `query`（CP-03）和语义召回开关（AP-04）。查询详情重新鉴权，召回只增加候选。验证 `off` 停采集、`observe` 只记录、`suggest` 按预算交付。默认最多 3 条、共 800 Token，重复不发，超预算整条跳过。
- **2 号**完成 Value Gate 准入、`propose` 和 `feedback`。IN-03 仅在授权并脱敏后可选用模型生成草稿。同步撤销后立即停用，受信同步超过 24 小时只允许预览，演示环境用逻辑时钟模拟过期。验证事件幂等和 [C48](testdata/payment/C48.jsonl) 脱敏导出。
- **3 号**完成 Codex Hook 适配和协议回放、Claude Code 事件映射。用相同事实核对各宿主结论，分别记录真实运行、协议回放和仅完成映射的部分。
- **4 号**将 `devcontext check --base <sha> --head <sha>` 接入受保护分支 CI。使用受信基准的检查器和既有反例评估候选，防止删测绕过检查。启动首批四组实验。

### 第 4 天 · 复验故障，完成对照实验

1～3 号按 [V1～V7 交叉复验清单](docs/handoff.md#第-4-天交叉复验) 检查超时、非法输出、伪造字段、诱导文本、跨仓越界、工作树私改、撤销后旧缓存和重复事件。4 号汇总证据，关键反例一旦误推就阻止发布。

4 号选取 **8～12 个独立任务**，覆盖适用、相似但不适用、信息不足和无关场景。固定宿主、模型、初始代码、权限、时限和评分用例，每个任务随机安排四组顺序，组间清空会话和缓存。

| 组别 | 实验条件 |
| --- | --- |
| A · 原生宿主 | 关闭额外经验，保留原有配置 |
| B · 静态规则 | 将同源经验写入人工维护的规则文件 |
| C · 普通检索 | 按词法相关性取 TopK，限定提示预算 |
| D · DevContext | 复用 C 的候选召回与预算，增加事实核验、三值匹配和交付策略 |

1 号协助 4 号在同机、单仓、单并发下测 **100 条规则的冷启动和热启动**。分别记录启动、读取、计算和返回耗时，保留超时样本。若本地 p95 超过 150 ms，排查进程启动、Git 读取及 SQLite 锁等待。

**晚间归档**　每次运行保留 `manifest.json`、`cases.jsonl`、`decisions.jsonl`、`report.md`。报告列出各组分母、首份补丁通过率、误推、超时、额外 Token、返工时间和失败案例。公开前先脱敏。

### 第 5 天 · 修复缺陷，排练答辩

上午只修第 4 天发现的缺陷，复验后锁定演示分支和提交号。下午按[五分钟演示脚本](docs/handoff.md#五分钟演示)完整排练 2～3 次，依次展示纠错生成草稿、规则变宽检查、跨宿主复用、切库失效、反馈与撤销。最后在演示机桌面留一份可离线播放的连续录屏。

### 协作与实现约定

1. **协议由 1 号维护。** 每次让 AI 写代码前先读 `contracts/v1/*.json` 和 `internal/domain/*.go`。新增字段先在 Issue 说明用途、兼容性和样例，待 1 号同步更新契约、Go 类型和测试并合入 `main` 后，其他人再拉取。
2. **独立写测试预期。** 边界生成器只生成输入。三值逻辑、先到序号 9 后到 7、`maintenance` 和 `hint` 变宽的预期由团队先确认。禁止用待测实现的输出生成答案。序号 9 过期后应保持未知，不能恢复 7。
3. **固定依赖摘要和锁等待。** 规则或证明用 `watch_paths` 列出依赖文件，按文件内容计算 SHA-256，无需分析 Go AST。SQLite 启用 WAL，每个连接设置 `busy_timeout=50` ms。超时后记录脱敏诊断并跳过本轮，宿主继续运行。

## 快速验证

使用 Go 1.22 或更高版本和 Git。Windows 发布构建建议安装 MinGW-w64 GCC，将其加入 PATH，确认 `go env CGO_ENABLED` 输出 `1`，以启用原生 SQLite。没有 C 编译器时设置 `$env:CGO_ENABLED = '0'`，仍可使用纯 Go 驱动。两种构建共享数据库格式。[性能复测步骤](experiments/README.md#复测-windows-性能)。

```powershell
go test ./...
go vet ./...
go build -trimpath -ldflags="-s -w" -o bin/devcontext.exe ./cmd/devcontext
Get-Content -Raw -Encoding utf8 contracts/v1/prepare.request.json | .\bin\devcontext.exe prepare --json
```

macOS 或 Linux 下可直接运行 `go run ./cmd/devcontext prepare --json < contracts/v1/prepare.request.json`。

升级时请同步更新共用同一个 DEVCONTEXT_HOME 的 CLI。首次打开状态库时会迁移到 v6，旧版 CLI 无法打开 v6。迁移保留暂停和撤销记录。执行一次 `devcontext sync --repo <仓库标识>` 可为符合条件的仓库建立加速所需的校验记录。沿用旧的同步时间不会延长 24 小时有效期。

未配置受信仓库时，样例请求会安全返回空结果。用 `python cmd/devcontext/replay.py bin/devcontext.exe` 可在临时仓库运行含真实决策的六步回放。

```json
{"v":1,"request":"r7","epoch":8,"ruleset":"none","items":[]}
```

`items: []` 只表示没有可交付建议。基础 CI 检查 Go 代码，另有 Docker 隔离复现和默认分支的[只读规则检查](.github/workflows/devcontext.yml)。按维护者选择，检查只提供预览，未启用分支保护。

在本仓库根目录运行以下命令即可只读复验当前提交。比较变更时，把 `--head` 换成候选的完整提交号。发布审查须用基准版本构建的 CLI。

```powershell
$sha = git rev-parse HEAD
.\bin\devcontext.exe check --repo pyz2190/sad --base $sha --head $sha --color
```

### 插件联调

安装 Node.js 后，用测试进程替身模拟不同回包。它只读取本地样例，禁止注册为正式引擎。

```powershell
Get-Content -Raw -Encoding utf8 contracts/v1/prepare.request.json | node adapters/fixture-cli.mjs caution
```

将最后一个参数换成 `empty`、`apply`、`stale`、`invalid` 或 `timeout`，可分别测试空结果、建议、请求标识不符、乱码和超时。真实适配器须限制等待时间至 300 ms，丢弃异常响应并继续宿主流程。测试替身不能证明模型收到提示。

## 验收基线

- [匹配测试](internal/matcher/matcher_test.go) 固定了三值真值表、支付边界与按设计维度重建的 108 组矩阵。矩阵预期为 1 真、15 未知、92 假。
- [C48](testdata/payment/C48.jsonl) 覆盖 [payment_valid](testdata/payment/payment_valid.json) 中的字段。历史库为 PostgreSQL、当前库为 MySQL 时，交付结果必须为空且不含禁用正文。加上[五条独立扩展](.devcontext/cases/checkout.jsonl)和矩阵共 114 组，另有 17 项重叠边界断言。验收采用[独立重建的预期](internal/evaluation/check_test.go)，不重复计数。
