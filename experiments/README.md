# 验证、实验与答辩

[实测报告](results/report.md) · [版本和摘要](results/manifest.json) · [固定任务及预期](results/cases.jsonl) · [32 份决策](results/decisions.jsonl)

## 从干净环境复现

在仓库根目录使用 Go 1.22+、Python 3.12、Git 和 Node.js。以下为 Windows PowerShell，Linux 下去掉可执行文件的 .exe 后缀。演示使用临时 Git 和 SQLite，退出时清理，无需配置个人规则或远端模型。

```powershell
go build -trimpath -ldflags="-s -w" -o bin/devcontext.exe ./cmd/devcontext
go build -o bin/context.exe ./experiments/context
$env:DEVCONTEXT_TEST_CLI = (Resolve-Path bin/devcontext.exe).Path
Push-Location adapters/dsh
npm ci --prefix "$PWD" --ignore-scripts
npm test
Pop-Location
python experiments/demo.py bin/devcontext.exe
python experiments/report.py experiments/results
python experiments/benchmark.py bin/devcontext.exe bin/timing.json 30
```

演示依次核对 Value Gate 草稿、阶段和提示变更、宿主复用、切库失效与 C48 导出和撤销。DSH 使用真正的 Cordis AgentLoop 和本地记录器，Codex 与 Claude Code 走可执行 Hook 回放。输入来自合成 checkout。确认命令输出中没有跳过的测试。演示录像单独保留在演示机，不上传公开仓库。

## 复测 Windows 性能

在安装了 MinGW-w64 GCC 的 Windows 机器上，用同一份代码构建两个版本。下列命令先交替调用它们读写同一个临时库，再对原生版本测量 120 次独立进程。记录 `go version`、`git --version`、`gcc --version` 和主机配置。

```powershell
$env:CGO_ENABLED = '0'
go build -trimpath -ldflags="-s -w" -o bin/pure.exe ./cmd/devcontext
$env:CGO_ENABLED = '1'
go build -trimpath -ldflags="-s -w" -o bin/devcontext.exe ./cmd/devcontext
python experiments/maintenance.py bin/devcontext.exe bin/pure.exe
python experiments/performance.py bin/devcontext.exe bin/performance.json 30
python experiments/verify_performance.py bin/performance.json
```

单仓并发 1，每次配置 100 条规则，分别实际召回 5 和 100 条。冷启动仅清空 rule_index，热启动验证 100 条索引已恢复。首轮和超时样本均保留。验收脚本从每组 30 条原始耗时重算第 29 小的值，任一组 p95 超过 150 ms 或任一请求超过 300 ms 均返回非零。宿主的 300 ms 超时取消另用 DSH 测试验证。

同步时由 Git 检查根目录、受信分支、提交、规则路径和证据。若普通仓库的受信提交正是当前分支尖端，后续调用可直接核对目录归属、配置、分支和未打包的提交对象。冷索引从 Git 对象库读取规则正文并重验摘要。旧提交、打包引用、链接工作树或元数据变化等情况回到 Git 命令校验，耗时可能更高。交付前仍检查暂停、撤销、时效和依赖摘要。

## 规则审查与 CI

`devcontext check --repo pyz2190/sad --base <完整提交号> --head <完整提交号> --color` 将 JSON 报告写入 stdout，逐行正文差异写入 stderr。不通过返回非零。检查目标为 checkout 的 payment.retry。基准决定读取示例清单或独立 checkout 的 .devcontext/rules.json，独立仓还需 testdata/payment 和 .devcontext/cases。工作树和 SQLite 不参与。114 组由 108 组独立矩阵、5 条扩展和 C48 组成，另有 17 项重叠单测。未取得旧压缩包，不能据此证明与旧版逐项等价。

- 受信基准的既有预期和检查代码不可在规则 PR 内替换。可在 .devcontext/cases/ 下新增独立 JSONL 文件，沿用 [checkout 样例](../.devcontext/cases/checkout.jsonl)。重复编号和修改旧文件均拒绝。生成器只构造输入，不写预期。
- 购物车越界或 C48 任何交付均为 FAIL。新增命中、结构变化和正文变化为 INCONCLUSIVE，需独立预期和复审。审查者核对变更后可把本次报告的 Binding 设为仓库 Actions 变量 DEVCONTEXT_REVIEW_BINDING 并重新运行。该值只对同一仓库、基准、候选、规则、用例、检查器有效，无法覆盖失败。没有为本次演示设置任何审批变量。
- [受信工作流](../.github/workflows/devcontext.yml) 在 Go baseline 结束后使用默认分支代码和只读令牌拉取 PR 的 Git 对象。未合入最新 main 时应先同步分支再重跑。受信检查产生独立 Actions 运行和 rule-comparison 产物。可在 main 上手动选择开放 PR 编号重查。若候选更换工作流、检查器或保护套件，按维护变更独立审计，不接受候选自证。
- 修改支付修复规则还需 L2。只有受信工作流在同次运行中完成固定镜像、坏版唯一目标失败、修复版通过及保护回归后才传入 L2 绑定。其他修复场景缺少专用复现时保持阻塞。不得使用候选提交的报告或本地环境变量自证发布。
- GitHub 限制公开仓库的 pull_request_target，已改用 workflow_run。按维护者决定不启用分支保护。因此检查是预览，未承诺平台阻止直接提交或强制合并门禁。负例可查 [#43 自动检查](https://github.com/pyz2190/sad/actions/runs/51895364238) 和 [手动运行](https://github.com/pyz2190/sad/actions/runs/51895304235)。

## 四组实验

[冻结输入](https://github.com/pyz2190/sad/commit/5ecb7aaf52cd60174dd04074b6457bf4f2bb534f) 分为两道适用、两道相近反例、两道缺信息和两道无关题。每题随机排列四组。各组重启独立本地模型进程，固定 CPU 8 线程、温度 0、种子 1729、四个输出 Token。每题每组生成和测试共用 30 秒。模型只收到题面、当前事实和对应组提示，没有文件、网络或工具权限。只执行经审阅的选项，拒绝模型生成的其他文本。隐藏用例由宿主在独立 Python 进程执行。模型初次失败只能得到未通过的信息和上次选项。

A 无注入，B 固定注入五条规则正文。C 和 D 共用生产词法召回池、3 条上限和 800 字节保守预算。C 按精确错误和堆栈词命中数排序，D 经生产三值匹配、冲突处理和策略排序。B、C 的正文计为推荐，D 只统计 apply。选择题的局限及模型偏好见实测报告。

使用 [llama.cpp b7723](https://github.com/ggml-org/llama.cpp/releases/tag/b7723) 和 [Qwen2.5-Coder-1.5B-Instruct GGUF](https://huggingface.co/Qwen/Qwen2.5-Coder-1.5B-Instruct-GGUF/tree/f86cb2c1fa58255f8052cc32aeede1b7482d4361) 的 Q4_K_M 文件。程序校验模型摘要。二进制、权重及服务日志均不入库。输出目录使用新路径，避免覆盖旧数据。

```powershell
python experiments/run.py <llama-server.exe> <q4_k_m.gguf> bin/context.exe bin/run-02
python experiments/report.py bin/run-02
```

## V1～V7 证据索引

|验收|已验证内容|复验入口|
|---|---|---|
|V1|DSH 实际循环、超时取消、卸载、Hook 回放，6 项全过。缺库、PostgreSQL、MySQL 三次真实 CLI 分别 148、147、127 ms|[宿主测试](../adapters/dsh/test/live.test.mjs) 和上方 npm test|
|V2|合格草稿、噪声、重复、缺证据、维护阶段和正文差异|[草稿测试](../internal/app/propose_test.go)、[临时 Git 评测](../internal/evaluation/check_test.go)|
|V3|旧审批失效，过期、暂停、撤销和旧缓存复验，坏版及修复版隔离运行|[投递测试](../internal/gate/delivery_test.go)、[Linux Docker](https://github.com/pyz2190/sad/actions/runs/51894207852)|
|V4|三值矩阵、缺失与冲突、乱序、去重和预算，切库时旧决定失效|[事实](../internal/builder/)、[匹配](../internal/matcher/)、[策略](../internal/policy/)、[演示](demo.py)|
|V5|跨仓、路径越界、工作树私改、伪造、诱导和坏回包|[Git 测试](../internal/store/gitrules_test.go)、[宿主故障注入](../adapters/dsh/test/bridge.test.mjs)|
|V6|同键重复、冲突、回放隔离、C48 预览后导出，与 Git 反例一致|[反馈](../internal/app/feedback_test.go)、[受保护样例](../testdata/payment/C48.jsonl)|
|V7|四组逐题对照、失败复盘和双环境冷热压测|[报告与原始样本](results/)|

未执行在线模型的宿主交互、人工审查计时和原型包逐项比对。真实推理仅用于上述本地配对实验。
