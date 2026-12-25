# 本地 CLI 和支付回放

在仓库根目录运行以下命令。需要 Git、Go 1.22 或更新版本。独立进程回放使用 Python 3.9 以上的标准库，Windows 给文件名加 `.exe`。

```sh
go build -trimpath -ldflags="-s -w" -o bin/devcontext ./cmd/devcontext
python cmd/devcontext/replay.py bin/devcontext
go test -count=1 ./internal/domain ./internal/matcher ./internal/builder ./internal/policy ./cmd/devcontext
```

[回放脚本](replay.py) 将 checkout 复制到临时目录，生成独立的 Git 提交、本地授权、合成 CI 证明和 SQLite 库。它只输出虚构项目的输入、响应与耗时，退出后清理目录。重复请求应静默，主动查询仍可查看详情。切到 MySQL 后引擎记录旧决策失效。

| 当前观测 | 自动提示 | 主动查询 |
| --- | --- | --- |
| 缺少当前数据库 | caution，只问 runtime.db_engine | 同样只给核实问题 |
| PostgreSQL | 首次 apply，重复为空 | apply |
| MySQL | 空数组 | 空数组 |
| 移除授权、暂停或同步超过 24 小时 | 空数组 | 空数组 |

## 接入受信项目

1. 在项目根执行 `devcontext init` 创建工作区目录。此命令没有授予权限。将本机 `DEVCONTEXT_HOME` 指向仓库以外、只有受信用户可写的绝对目录，默认使用用户配置目录下的 `devcontext`。
2. 由授权流程准备 [trust.json](../../internal/store/README.md)，绑定仓库 ID、根目录、受信分支、完整提交和同步时点。运行 `devcontext sync --repo checkout` 校验证据文件并激活该版本。执行 `devcontext doctor --host dsh` 查看协议版本、二进制、项目和同步检查结果。另支持 `codex` 和 `claude-code`。
3. 在同目录写入 `context.json`，例如 `{"v":1,"mode":"suggest","project_mode":"suggest","collect":true}`。CLI 会通过 [Collector](../../internal/providers/README.md) 读入已同步的 CI 材料、工作区观测和独立证明。采集文件格式见下文。缺少运行身份或授权时静默。不要用宿主日志或用户输入代填。
4. `devcontext digest --repo checkout --rule payment.retry --operation charge --test lock` 根据受信规则的 `watch_paths`、实际文件内容、操作和测试计算 SHA-256 摘要。摘要仅用于绑定独立验证结果，不能证明重试安全。示例的合成证明仅用于临时仓库。
5. 在受信根目录向 `devcontext prepare --json`、`devcontext query --json` 或 `devcontext query --json --rule payment.retry` 的标准输入传入一份 [v1 请求](../../contracts/v1/prepare.request.json)。详情查询会重新鉴权。自动提示写出后记录 delivered。宿主另行用 `feedback --json` 关联真实的 received、exposed 或 adopted 证据，不能根据写出成功推测这些结果。草稿入口为 `propose --json`。
6. `feedback --json --replay` 把回放事件隔离标记，不进入真实采用计数。`feedback --preview --decision <id>` 预览脱敏 C48 反例；确认后用 `feedback --confirm --decision <id> --out <path>` 写出，文件独占创建且不覆盖已有路径。重复投递按仓库、来源、事件 ID 幂等；同键异值进入隔离冲突记录。详见 [feedback 说明](../../internal/feedback/README.md)。

## 采集文件

在 `DEVCONTEXT_HOME` 下分别更新以下文件。CLI 仅做本机采集，CI 服务下载和证明签发由受信流程完成。工作树里的同名 JSON 不能提供授权或安全证明。

| 文件 | 内容与用途 |
| --- | --- |
| `ci.json` | 已同步的历史失败、作业和尝试。请求的 failure_ref 必须匹配 |
| `workspace.json` | 当前阶段、路径、数据库。缺少当前库时不会使用上次的值 |
| `proof.json` | 可选。retry_safe 只在独立证明绑定当前操作、测试和受信规则的 watch_paths 时生效 |

三个文件使用各自的正整数 sequence，更新时各自递增，时间使用 UTC。避免直接就地覆盖半份文件。工作区变化无需改写历史故障。Git 项目标识取自已经通过根目录、固定提交和受信分支校验的规则集。采集器会持久化各字段的最高序号，交付前再次核对文件和来源版本。完整示例见 [独立进程回放](replay.py)。

原有单文件 `observation` 入口可用于兼容回放，字段见 [Local](../../internal/builder/local.go)。它与 `collect: true` 互斥，采集失败不会自动切换来源。

## 可调项

- `mode`、`project_mode` 和请求模式取最严格值。off 不采集，observe 仅记录预测，suggest 允许展示。默认最多 3 条、800 Token，按 UTF-8 字节保守估算，计入来源、标识、核实问题等开销。`budget` 只能调低，超限跳过整条。
- `semantic` 默认关闭。设置为 true 并在本地给出预计算的 `neighbors`，例如 `{"flaky_db_lock":["payment.retry"]}`，可在词法候选之外提名本项目中已授权的规则。引擎再次匹配所有条件，失败时保留词法路径。此实现不会调用在线模型。
- 存储忙、协议非法或校验错误时检查进程退出码，丢弃失败回包。宿主超时或取消后不得继续使用上一次提示。
