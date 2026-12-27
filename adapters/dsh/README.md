# DevContext 宿主适配器

[DSH 插件](src/index.ts) · [共用 CLI 边界](src/bridge.ts) · [Codex 回放](../codex/README.md) · [Claude Code 事件映射](../claude-code/README.md)

## 运行

在 `adapters/dsh` 安装锁定依赖。使用 Node.js 24 或更新版本。本次实测为 Windows、Node.js 26.15、Cordis 4.2.1、DSH 0.3.0-rc.4。

```sh
npm ci --ignore-scripts
npm test
```

测试先编译 TypeScript，在本机使用模拟 CLI。启用真实进程测试时，先从 [引擎维护 PR #54](https://github.com/pyz2190/sad/pull/54) 合并后的 main 构建二进制，然后提供绝对路径。测试创建临时 Git 仓库、合成授权和 SQLite 库，只在该目录运行。无需在线模型或凭据。

```sh
DEVCONTEXT_TEST_CLI=/opt/devcontext/bin/devcontext npm test
```

Windows PowerShell 可先设置 `$env:DEVCONTEXT_TEST_CLI` 再执行 `npm test`。如果 Git for Windows 的启动器耗时较高，可在当前测试进程中将受信安装目录下的 `mingw64/bin` 放在 PATH 前面。本次联调用了该方式。未设置二进制路径时，测试会明确跳过真实进程项。

## 桌面插件包

在本目录运行 `npm ci --ignore-scripts` 和 `npm pack`，即可生成 `dsh-plugin-devcontext` 安装包。在 DSH 桌面配置中登记本地包，并通过环境变量 `DEVCONTEXT_DSH_ADAPTER` 或 Cordis 插件参数 `adapter` 指向仓库外的配置文件绝对路径。未配置时插件保持关闭。只有本机工作目录与绑定项目根目录一致时才处理工具结果。授权文件、状态目录和 Go CLI 由本地操作员管理，不包含在包内。

默认保留签名匹配模式。使用本地测试采集时，为项目分配独立的私有状态目录，使用集成了本地测试源的 CLI 并开启 `collect`。在插件配置中启用 `dynamicTestRun` 即可解析 Python、pytest、unittest 和 Go 测试失败。可选的 `triggerOnChange` 从绑定项目的 Git 工作区读取受跟踪文件的变化。只有明确恢复干净才报告清空，采集失败跳过。两种采集都不提供 CI 身份。采集与推荐共用最多 300 ms 的等待预算。

## 接入 Cordis

把 [config.example.json](config.example.json) 复制到仓库之外，配置受信二进制、固定项目根目录、私有状态目录和本次测试标识。先由本地授权流程准备 trust.json、context.json 并同步规则。使用采集模式时，在 context.json 设置 `"collect": true`，在同一受信目录准备 ci.json、workspace.json 和可选的 proof.json。插件跟踪这些文件的版本，工作区变化时无须重写 CI 材料。对单个项目的 DSH Context 注册插件，切换项目时卸载并重新绑定。不要从当前仓库加载插件路径或授权配置。

```js
import * as devcontext from './dist/index.js'
import { readFileSync } from 'node:fs'

const config = JSON.parse(readFileSync('/var/local/devcontext/adapter.json', 'utf8'))
await ctx.plugin(devcontext, config)
```

- `tools/result` 仅在失败输出中检查配置的故障标记。普通文件读取和重复失败不启动进程。工具输出、用户命令和原始会话标识不会发往 CLI。缺少 failureRef 时省略该字段。
- `agent/pre-step` 只调用一次 next。按 Agent 隔离状态，检查版本、epoch、请求标识及 TTL。使用参数数组和标准输入，无 shell。off 不注册监听，observe 不注入，suggest 才允许 `agent.inject()`。不修改工具权限。
- DSH 在 pre-step 前已取出待处理消息。插件调用 agent.inject() 后，只在队列中核对本次消息的唯一 ID、来源、决策和内容，取回这一条放入当前已获准的步骤。延后的消息会再验版本和 TTL。其他待处理消息不动。
- CLI 子进程和历史日志读取共享 280 ms 截止时间，给 300 ms 总预算预留调度和清理时间。超时终止子进程，迟到的历史读取无法更改后续步骤。当前步不重试。卸载时取消尚未完成的调用。
- receipts 可设为 live、replay 或 off，默认 live。收到合法消息后回传 received。只有在 assistant-stream 事件中确认本会话的节点可见时才回传 exposed。回执异步写入，失败时保持未知，不推断采纳。测试工具默认 replay。
- 停用时在宿主中卸载插件或移除配置并重启。需要先停用规则时，使用 [pause 或 revoke](../../docs/local-review.md)，在仍启用插件的会话里再执行一步，核对失效提示。卸载不会删除审计历史。

## DC-02 历史控制

[实现](src/history.ts)按 Agent 和当前会话对象保存最多 32 条未失效的本插件交付。历史 ID 通过可选 --history 传递。受信 CLI 标准错误流中的独立控制记录必须绑定本次 request、epoch 和已知决策。去重、普通空结果、取消、超时、坏回包和无效控制记录均不足以确认失效。delivery.version 变化触发复查，本地定时复查也不会自行判失效。

收到确切证据时，插件在原始事件中核验消息 ID、来源、决策和内容，只把该 seq 对应的单个 surface 节点替换为非空短标记。原始事件保留，标记用 sourceEventSeqs 关联原事件。压缩导致原 seq 已退出 surface 时，仅追加一次通知，不覆盖摘要。跨会话、插件重启后无法确认归属的节点不动。摘要已有的转述和模型已受到的影响无法保证消除。

## 真实 DSH 安装验收

[测试入口](test/installed.mjs) · [临时工具和模型适配器](test/installed-probe.mjs) · [脱敏请求统计与回执](test/installed-evidence.json)

在仓库根目录构建发布版 CLI，安装隔离的 DSH，并在本机回环地址启动兼容 chat/completions 的离线模型。验收使用[原实验记录](../../experiments/results/manifest.json)中的 llama.cpp 和 Qwen2.5-Coder-1.5B-Instruct Q4_K_M。DEVCONTEXT_TEST_PORT 填实际本地端口。不要将探针放进个人 DSH 配置。以下为 PowerShell 复现步骤。

```powershell
go build -trimpath -ldflags="-s -w" -o bin/dc-eval.exe ./cmd/devcontext
npm install --prefix ./tmp/dc-host --ignore-scripts --no-audit --no-fund @deepseek-ai/dsh@0.3.0-rc.4
$env:DEVCONTEXT_TEST_CLI = (Resolve-Path bin/dc-eval.exe).Path
$env:DEVCONTEXT_DSH_BIN = (Resolve-Path tmp/dc-host/node_modules/@deepseek-ai/dsh/lib/bin.js).Path
$env:DEVCONTEXT_TEST_PORT = "8080"
Set-Location adapters/dsh
npm ci --ignore-scripts
npm run build
node --test --test-reporter=spec test/live.test.mjs
```

测试以两份临时配置分别执行 dsh headless --patch。真实 DSH 运行工具、插件、上下文与消息循环，测试专用工具抛出合成错误。测试适配器逐次检查完整 messages，只将合成的 DevContext 消息文本送入回环模型做分类。它不转发原始 system、用户或工具消息，不让分类器选择工具或控制任务。此项验证宿主交付和禁用，不评估模型采纳或线上服务。

|启用时的阶段|首个主模型请求消息总数|完整请求中的建议|失效标记数|
|---|---:|---|---:|
|故障前|4|无|0|
|缺少运行库|7|caution|0|
|切至 PostgreSQL|10|apply|1|
|切至 MySQL|12|无|2|

单消息后台请求也保留在证据中。两次交付均收到 received 和 exposed，未产生 adopted。禁用后同一错误仍触发，所有请求均无建议或标记，事件计数不变。小模型在没有建议时也可能回答 apply，不能用它的回答推断旧建议仍在请求里。

## 故障与跨宿主测试

取消设置 DEVCONTEXT_DSH_BIN 后，设置 DEVCONTEXT_TEST_CLI 并执行 npm test。以下为 Windows 11、Node 26.15.0 的一次观测，10 项通过，无跳过。

|测试|观察|
|---|---|
|[真实 CLI 与 DSH AgentLoop testkit](test/live.test.mjs)|缺库、PostgreSQL、MySQL 三次调用 178、134、136 ms。重新切回 PostgreSQL 后执行规则撤销，连续两次完整请求均无旧建议。Codex 和 Claude Code 分别为 Hook 回放、事件映射。|
|[历史和压缩](test/history.test.mjs)|核验原事件不变，用户粘贴的相同正文不动，超时、去重和异常不替换。单节点替换和压缩后追加通知的整步分别为 5.11、4.02 ms。模拟日志读取挂起，整步 292.91 ms，迟到结果无效。|
|[协议与故障](test/bridge.test.mjs)|超时含调度 281 ms，子进程已退出。非法输出、超量、重复键、伪造字段、过期、诱导和敏感标记被拒绝。|
|[生命周期](test/dsh.test.mjs)|取消、卸载、过期消息、跨任务隔离和继续次数通过。|

以上耗时包含测试框架，不能替代 [100 条规则性能验收](../../experiments/results/report.md)。未测线上 KV Cache 成本。下面单列真实 CLI 会话与本地协议测试。

## Codex 和 Claude Code 实机会话

[隔离脚本](test/hosts.mjs) · [脱敏结果](test/hosts-evidence.json)

使用 Windows 11、Node 26.15.0。在前面的真实 CLI 测试环境运行，保留 DEVCONTEXT_TEST_CLI，移除本次测试用的 DEVCONTEXT_DSH_BIN。工作目录为 adapters/dsh。DEVCONTEXT_CODEX_BIN 和 DEVCONTEXT_CLAUDE_BIN 分别指向已安装的原生 codex.exe 与 claude.exe，DEVCONTEXT_GIT_BASH 指向 Git for Windows 的 bash.exe。使用不含空格或 shell 特殊字符的适配器与临时目录。先执行 npm run build。

```powershell
$env:DEVCONTEXT_TEST_HOST = "codex"
node --test --test-reporter=spec test/live.test.mjs
$env:DEVCONTEXT_TEST_HOST = "claude-code"
node --test --test-reporter=spec test/live.test.mjs
Remove-Item Env:DEVCONTEXT_TEST_HOST
```

脚本在临时目录创建独立配置和 Git 仓库。Codex 使用只读模式，通过 [hooks/list](https://github.com/openai/codex/blob/rust-v0.135.0/codex-rs/app-server/README.md#hookslist) 核对唯一 Hook 的文件、命令、事件、匹配器和摘要，只在临时配置中信任该定义。Claude Code 只开放读取特定缺失文件的 Bash 测试。脚本不读取个人会话或使用账号凭据。

两个 CLI 都实际运行工具和 Hook。回环端点返回固定的工具请求和结束消息，检查宿主发出的完整 input 或 messages。hasResult 表示最新工具结果含测试故障标记，visible 表示模型请求中含目标建议。测试不保存原始请求。此证据只说明宿主向模型发送的内容，不能证明线上模型理解或采纳。

|已安装版本|完整请求中的建议|限制|
|---|---|---|
|Codex CLI 0.135.0|初始无，直接非零退出后无，读取合成 CI 故障摘要后有|本机未验证直接非零退出触发成功。单独的事件回放仍测试非零字段映射。|
|Claude Code 2.1.205|初始无，Bash 读取缺失文件失败后有|仅验证 PostToolUseFailure，不扩展权限或代替用户审批。|
