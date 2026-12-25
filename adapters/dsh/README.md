# DevContext 宿主适配器

[DSH 插件](src/index.ts) · [共用 CLI 边界](src/bridge.ts) · [Codex 回放](../codex/README.md) · [Claude Code 事件映射](../claude-code/README.md)

## 运行

在 `adapters/dsh` 安装锁定依赖。使用 Node.js 24 或更新版本。本次实测为 Windows、Node.js 26.15、Cordis 4.2.1、DSH 0.3.0-rc.4。

```sh
npm ci --ignore-scripts
npm test
```

测试先编译 TypeScript，在本机使用模拟 CLI。启用真实进程测试时，先从 [1 号 PR #38](https://github.com/pyz2190/sad/pull/38) 构建二进制，然后提供绝对路径。测试创建临时 Git 仓库、合成授权和 SQLite 库，只在该目录运行。无需在线模型或凭据。

```sh
DEVCONTEXT_TEST_CLI=/opt/devcontext/bin/devcontext npm test
```

Windows PowerShell 可先设置 `$env:DEVCONTEXT_TEST_CLI` 再执行 `npm test`。如果 Git for Windows 的启动器耗时较高，可在当前测试进程中将受信安装目录下的 `mingw64/bin` 放在 PATH 前面。本次联调用了该方式。未设置二进制路径时，测试会明确跳过真实进程项。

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
- 注入消息入队后，在下次模型请求接收消息时再次校验。已进入模型历史的旧消息不能撤回。改变观测或监控文件会重新判断，在 MySQL 下没有新提示。
- 280 ms 时终止未完成的直接子进程，给 300 ms 的宿主预算预留清理时间。进程启动、调度和系统负载仍会影响墙钟时间，超时不重试。切换任务、取消和卸载会隔离或中止旧请求。

## 可复核的证据

[探针](test/loop.mjs) 运行 DSH 的 ToolRuntime、AgentLoop 和 Cordis。测试工具抛出脱敏标记，录制用 LlmAdapter 检查传入模型适配器的实际消息，按消息 ID 统计新增内容。没有调用远程推理服务。另两个宿主的证据止于 Hook 输入输出。

| 测试 | 本次 Windows 实测 |
| --- | --- |
| 模拟 CLI 和 DSH | bash 失败标记 CHECKOUT_LOCK_CONTENTION，三次子进程为 114、105、121 ms，7 次录制请求中依次出现核实问题、建议，没有第三条新增提示 |
| [真实 CLI](test/live.test.mjs) | 通过 Collector 读取独立 CI、工作区和证明文件。只更新工作区，缺库、PostgreSQL、MySQL 依次为 caution、apply、静默，DSH 分别为 254、221、216 ms。两种 Hook 可执行入口的动作一致 |
| [故障测试](test/bridge.test.mjs) | 非零退出、非法 JSON、重复键、超大输出、伪造字段、过期、诱导文本、私密标记均跳过。超时实测 294 ms，随后检查直接子进程 PID 已退出 |
| [中间件](test/dsh.test.mjs) | 测试取消、卸载、过期消息、跨任务隔离和继续次数。off 不采集，observe 无注入 |

以上是单轮原始观测。Windows 冷启动曾超过 300 ms，故障时应静默继续。测试未测量线上模型采纳率或百规则延迟分位数。
