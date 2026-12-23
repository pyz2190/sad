# testdata/checkout/l2 · US-11（#16）L2 隔离复现

本目录交付 DevContext #16（US-11）的 L2 隔离复现，包含三个脚本：

- `run-repro.ps1` · **正常复现**：坏版失败、修补版通过、判定 `PASS`（见第 2、4 轮实测记录）。
- `run-invalid-env.ps1` · **负向 · 环境损坏**：容器内 Go 缓存不可写，预期判定 `INVALID`。
- `run-inconclusive.ps1` · **负向 · 证据不足**：固定测试及其执行不变，仅在确认坏版
  `TestChargeRetriesLockContention` 的失败块**唯一且完整**（恰 1 行 `=== RUN`、以自己的
  `--- FAIL` 行结束）后，从判定输入移除块内同时携带 `CHECKOUT_LOCK_CONTENTION` 与
  `committed=0 attempts=1` 的唯一一行，其余判定输入保留，预期判定 `INCONCLUSIVE`；块或该行
  无法唯一确认、或出现任何结构异常时如实判 `INVALID`，绝不声称断言缺失。

三个脚本复用 `testdata/checkout/generate.ps1`（#9 固定）从空目录生成的独立样例仓库，核对
坏版 `9390f8f48b59d9f79f5d6cbb950dc50084ceb614` 与修补版
`d26821896b401d8ad912059d9e6d8715464bcdd3` 中的固定测试 SHA-256（两份都通过才启动 Docker），
然后各用**一个一次性 Docker 容器**运行同一套固定测试 `go test -count=1 -v ./...`，按
`testdata/checkout/expected.md` 判定。负向场景都不允许返回 `PASS`。

## 容器与隔离约束

- 镜像按摘要固定：`docker.io/library/golang@sha256:1699c10032ca2582ec89a24a1312d986a3f094aed3d5c1147b19880afe40e052`（linux/amd64，`go1.22.12`，须预先 `docker pull` 到本机）。
- 坏版提交、修补版提交、固定测试 SHA-256 与镜像摘要都是**脚本内常量**，不作为参数暴露，调用方无法覆盖。
- 运行参数：`--pull=never`、`--network none`、`--platform linux/amd64`、`--user 1000:1000`（普通用户）、`--rm`（一次性）。
- 容器只接收待测文件：每个提交先经 `git archive` 导出到临时目录（无 `.git`、无凭据、无发布权限），以只读挂载 `-v <目录>:/work:ro` 进入容器。
- 两份固定测试（坏版、修补版各一份）的 SHA-256 **都核对通过后**才启动 Docker；任一不符直接判 `INVALID`，不进容器。
- 每次运行在 `-RunRoot` 下新建唯一的 `run-<时间戳>-<随机>` 子目录；脚本**从不递归删除**已存在的 RunRoot 内容。
- 容器内固定 `GOTOOLCHAIN=local`、`GOPROXY=off`、`GOWORK=off`，缓存写入容器内部 `/tmp`，不落盘、不联网。
- 脚本不写样例仓库、不写 DevContext 工作树；日志与摘要只落在本次运行的 `run-*` 子目录。

注意：不使用 `--read-only`/`--tmpfs`——实测 Docker Desktop（29.6.1）把 tmpfs 挂成
noexec，`fork/exec` 编译出的测试二进制会报 `permission denied`。容器本身是一次性、
非 root、无网络的，可写 rootfs 不带出任何状态。

## 判定与退出码

`run-repro.ps1` 输出摘要（提交 SHA、测试 SHA、镜像、两版退出码、判定与依据），退出码：

| 退出码 | 判定 | 依据 |
| --- | --- | --- |
| 0 | `PASS` | 坏版退出 1 且**全量输出只有一条 `--- FAIL`**，属于 `TestChargeRetriesLockContention`，且该测试的输出块同时含 `CHECKOUT_LOCK_CONTENTION` 和 `committed=0 attempts=1`；修补版退出 0 且全量输出没有 `--- FAIL`；两版中四项保护性回归与 `ExampleCharge` **逐名**各出现一次 `=== RUN` 和一次 `--- PASS`（共 6 项 `=== RUN`）；三个回归标识（`CHECKOUT_PROTECTIVE_REGRESSION`、`CHECKOUT_UNSAFE_PAYMENT`、`CHECKOUT_INPUT_BOUNDARY`）在两版日志中都不出现 |
| 1 | `INVALID` | 证据与预期矛盾：镜像不在本机、测试 SHA-256 不符（此时不启动 Docker）、docker 报错、容器内编译/环境错误、退出码或失败集合不符、`--- FAIL` 行数或归属不符、回归标识出现在不该出现的位置 |
| 2 | `INCONCLUSIVE` | 无矛盾但证据不足：`no tests to run`、缺少 `=== RUN`、目标标识或 `committed=0 attempts=1` 缺失、通过数不符等 |

坏版失败输出必须含 `committed=0 attempts=1`（只尝试一次、零提交）；出现
`no tests to run` 或编译错误一律不算通过（见 `expected.md` 的失败标识区分）。

## 负向场景脚本

两个负向脚本复用 `run-repro.ps1` 的固定输入（坏版/修补版提交、固定测试 SHA-256、镜像摘要
都是脚本内常量）和隔离约束，判定退出码同为 0=`PASS`、1=`INVALID`、2=`INCONCLUSIVE`，但
**都不允许返回 `PASS`**。

### run-invalid-env.ps1 · 环境损坏 → INVALID

在 `run-repro.ps1` 的容器参数之外，把一个空目录以只读方式挂载到容器内全部 Go 缓存位置
（`/tmp/gocache`、`/tmp/gomodcache`、`/tmp/gopath`），固定测试、测试文件与容器命令
（`go test -count=1 -v ./...`）不变。判定规则：

- `INVALID`（退出码 1）：固定测试 SHA-256 不符、docker 报错，或某版本没有任何 `=== RUN`
  行且 go 退出码非 0（环境/编译错误）。预期结果：两版都在写缓存时失败（
  `failed to initialize build cache at /tmp/gocache: ... read-only file system`），
  判定 `INVALID`。
- `INCONCLUSIVE`（退出码 2）：破坏未生效——某版本在只读缓存下仍然跑出了 `=== RUN`，或 go
  退出 0 且没有运行任何测试。此时场景前提无法确认，绝不能算 `PASS`。

### run-inconclusive.ps1 · 证据不足 → INCONCLUSIVE

固定测试及其执行**完全不变**（同一套测试、同一容器命令、同一镜像与挂载方式）；唯一差异是
判定输入：先在坏版**原始输出**中确认 `TestChargeRetriesLockContention` 的失败块**唯一且完整**
（`=== RUN TestChargeRetriesLockContention` 恰好 1 行，全量原始输出中
`--- FAIL: TestChargeRetriesLockContention` 也恰好 1 行，且两行之间没有其他结构行），
`=== RUN` 与 `--- FAIL` 两行边界本身**永远不是删行候选**；再在两边界行**之间**找同时携带
`CHECKOUT_LOCK_CONTENTION` 与 `committed=0 attempts=1` 的行；**当且仅当恰好一行**时把这一行
从判定输入移除，其余判定输入（`=== RUN` 行、`--- FAIL` 行、通过数等）全部保留，因此若判定为
`INCONCLUSIVE`，只能由目标断言缺失触发。原始日志原样保留在
`bad/test.out.log`，被过滤后的判定输入另存为 `bad/test.judgment-filtered.log`（仅在确认移除时
写出）以便复核。判定逻辑仍**要求**目标断言证据，且"断言缺失"这一结论**必须由实测得出**
（先确认唯一行已移除，再确认判定输入中两个标识均缺失），因此：

- `INCONCLUSIVE`（退出码 2）：坏版退出 1、全量输出唯一 `--- FAIL` 归属
  `TestChargeRetriesLockContention`，修补版退出 0、无 `--- FAIL`，四项保护性回归与
  `ExampleCharge` 逐名通过；且唯一目标断言行已从**确认的唯一完整失败块**中移除、过滤后目标
  块内两个标识**均**缺失、除该缺失外无任何结构异常。
- `INVALID`（退出码 1）：出现任何与预期矛盾的证据（退出码、失败集合、回归标识等不符）；
  任何结构异常（`=== RUN` 行数、通过数、目标块在判定输入中不完整或无法定位、`no tests to
  run` 等）；或目标断言行无法唯一确认（失败块缺失/不完整/不唯一——含原始输出中出现重复的
  目标 `--- FAIL` 行——、候选行 0 条或多条、双标记只出现在 `--- FAIL` 边界行上）——
  此时**不移除任何行**；或移除后仍能在过滤输入中找到目标标识。以上均如实记录原因，不声称
  断言缺失、不声称负向验证成功。
- 绝不允许 `PASS`：没有目标断言证据时，坏版失败不能被当作验收通过。

## 复跑命令（PowerShell）

```powershell
# 0. 前提：本机已有指定摘要的 linux/amd64 镜像（--pull=never 不联网拉取）
docker image inspect docker.io/library/golang@sha256:1699c10032ca2582ec89a24a1312d986a3f094aed3d5c1147b19880afe40e052

# 1. 本轮唯一临时目录（样例仓库与三个 RunRoot 各一个 GUID 命名目录；不创建、不删除任何固定 %TEMP% 路径）
$tmp = [System.IO.Path]::GetTempPath()
$sample  = Join-Path $tmp ('checkout-sample-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
$runRoot = Join-Path $tmp ('checkout-l2-run-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
$invRoot = Join-Path $tmp ('checkout-l2-inv-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
$incRoot = Join-Path $tmp ('checkout-l2-inc-' + [guid]::NewGuid().ToString('N').Substring(0, 8))

# 2. 从空目录生成样例仓库（generate.ps1 仅接受空目标目录）
New-Item -ItemType Directory -Path $sample -Force | Out-Null
powershell -NoProfile -ExecutionPolicy Bypass -File testdata/checkout/generate.ps1 -Target $sample
# 期望输出：BadCommit 9390f8f…、FixedCommit d268218…、TestSha256 14745e05…

# 3. L2 正常复现（两个提交各进一个一次性容器；每次运行在 -RunRoot 下新建唯一 run-* 子目录，不删除已有内容）
powershell -NoProfile -ExecutionPolicy Bypass -File testdata/checkout/l2/run-repro.ps1 -SampleRepo $sample -RunRoot $runRoot
# 期望退出码 0，Verdict: PASS；日志在 $runRoot\run-*\{bad,fixed}\，
# summary.txt 在 $runRoot\run-*\summary.txt（与日志同一次运行的 run-* 目录）

# 4. 负向 · 环境损坏（容器内 Go 缓存只读挂载，go test 无法写编译缓存）
powershell -NoProfile -ExecutionPolicy Bypass -File testdata/checkout/l2/run-invalid-env.ps1 -SampleRepo $sample -RunRoot $invRoot
# 期望退出码 1，Verdict: INVALID；两版容器退出码均为 1，错误为 failed to initialize build cache；
# 日志在 $invRoot\run-*\{bad,fixed}\，summary.txt 在 $invRoot\run-*\summary.txt

# 5. 负向 · 证据不足（固定测试及其执行不变，仅从判定输入移除坏版目标断言行，其余判定输入保留）
powershell -NoProfile -ExecutionPolicy Bypass -File testdata/checkout/l2/run-inconclusive.ps1 -SampleRepo $sample -RunRoot $incRoot
# 期望退出码 2，Verdict: INCONCLUSIVE；坏版退出 1、修补版退出 0，但判定输入缺少
# CHECKOUT_LOCK_CONTENTION / committed=0 attempts=1；日志在
# $incRoot\run-*\{bad,fixed}\，summary.txt 在 $incRoot\run-*\summary.txt

# 6. 清理（由人工执行；脚本自身从不删除 RunRoot 内容；只删除本轮创建的唯一目录，
#    不递归删除任何固定 %TEMP% 路径）
Remove-Item -LiteralPath $sample, $runRoot, $invRoot, $incRoot -Recurse -Force -ErrorAction SilentlyContinue
```

提交与镜像不可覆盖：三个脚本都不接受 `-BadSha`/`-FixedSha`/`-Image`/`-TestSha256` 参数，
四个值固定为 #9 的 `9390f8f…`、`d268218…`、测试 SHA `14745e05…` 与摘要 `1699c10…e052`；
只有 `-SampleRepo` 与 `-RunRoot` 可指定。

## 第 2 轮实测记录（脱敏，正常复现复跑）

实测环境：Windows，PowerShell 5.1，Docker 29.6.1，镜像
`golang@sha256:1699c10…e052`（linux/amd64，`docker image inspect` 确认本机存在）。
样例由空目录新生成一次（`generate.ps1`，退出码 0），坏版与修补版 SHA
`9390f8f48b59…`、`d26821896b40…` 与 `testdata/checkout/README.md` 一致，两份
`service/payment/charge_test.go` SHA-256 均为
`14745e05219f32697afd58f4c23e4f001a366b3f45fde745a0d8a2ffb8966e6b`（先核对后进容器）。

本轮脚本修订：提交/镜像/测试 SHA 改为不可覆盖的脚本常量；两份固定测试 SHA-256
核对通过前不启动 Docker；每次运行新建唯一 `run-*` 子目录且不递归删除已有 RunRoot；
PASS 判定增加全量输出唯一 `--- FAIL` 行归属、失败块双标识（`CHECKOUT_LOCK_CONTENTION`
与 `committed=0 attempts=1`）以及四项保护性回归与 `ExampleCharge` 的逐名确认。

| 版本 | 容器内命令 | 实测退出码 | 实测证据（`run-20261222T094018-3bf2844e`） |
| --- | --- | --- | --- |
| 坏版 | `go test -count=1 -v ./...` | 1 | 全量输出仅一条 `--- FAIL: TestChargeRetriesLockContention (0.00s)`；失败块含 `CHECKOUT_LOCK_CONTENTION` 与 `committed=0 attempts=1`；四项保护性回归与 `ExampleCharge` 逐名 `=== RUN` + `--- PASS`；无回归标识 |
| 修补版 | `go test -count=1 -v ./...` | 0 | 6 项逐名 `=== RUN` 且全部 `--- PASS`（含四项保护性回归与 `ExampleCharge`）；全量输出无 `--- FAIL`；无 `CHECKOUT_LOCK_CONTENTION` |

脚本判定 `PASS`，退出码 0（`badExit=1`、`fixedExit=0`）。负向守卫实测：用改动测试
SHA 常量的临时副本复跑，两份 SHA 均不符 → 不启动 Docker，判定 `INVALID`、退出码 1，
且预先写入 RunRoot 的既有文件未被删除、新生成独立 `run-*` 子目录。

仓库标准验证入口（本轮）：`gofmt`、`go vet ./...`、`go test -count=1 ./...`（不带命名
计数）、`go build ./...`、`git diff --check`，全部通过。

## 第 3 轮实测记录（脱敏，两个负向场景）

实测环境：Windows，PowerShell 5.1，Docker 29.6.1，镜像
`golang@sha256:1699c10…e052`（linux/amd64，`--pull=never`，本机已预置）。样例为
`%TEMP%\checkout-sample`（与第 2 轮同一份生成仓库，坏版/修补版提交与固定测试
SHA-256 `14745e05…` 在两份导出中均核对一致后才进容器）。本轮基线 dev
`e1fa1e1a2d747fcb5c34b84451a7f013ee34d86d`；负向脚本提交
`72722fcc3ed14f185637985d9cf30d6f554fb406`
（`test(checkout): add L2 negative scenarios for US-11 (#16)`）。

### 场景 1 · 环境损坏 → INVALID（脚本 `run-invalid-env.ps1`）

改动：在正常复现的容器参数之外，把一个空目录以只读方式挂载到 `/tmp/gocache`、
`/tmp/gomodcache`、`/tmp/gopath`；固定测试、测试文件与容器命令
`go test -count=1 -v ./...` 不变。

| 版本 | 容器内命令 | 实测容器退出码 | 实测证据（`run-20261222T101039-c61e3649`） |
| --- | --- | --- | --- |
| 坏版 | `go test -count=1 -v ./...` | 1 | 无任何 `=== RUN`；`failed to initialize build cache at /tmp/gocache: mkdir /tmp/gocache/00: read-only file system` |
| 修补版 | `go test -count=1 -v ./...` | 1 | 同上，同一缓存写入错误 |

脚本判定 `INVALID`、实测退出码 **1**。判定依据：两版都没有运行任何测试且 go 退出码非 0，
属于环境/编译错误而非测试失败——证据与正常复现预期矛盾，按 `expected.md`“编译失败或环境
错误不是验收通过”记录 `INVALID`。两种场景均未返回 `PASS`。

### 场景 2 · 证据不足 → INCONCLUSIVE（脚本 `run-inconclusive.ps1`）

改动：**固定测试及其执行完全不变**（同一套测试、同一容器命令、同一镜像与挂载）；唯一差异
是判定输入——坏版测试输出先缩减为结构化测试结果行（`=== RUN`/`--- PASS`/`--- FAIL`/
`PASS`/`FAIL`/`ok`），目标断言证据从判定输入移除；原始日志原样保留，被过滤输入另存
`bad/test.judgment-filtered.log`。核验：原始坏版日志各含 1 处
`CHECKOUT_LOCK_CONTENTION` 与 `committed=0 attempts=1`，过滤后的判定输入中均为 0 处。

| 版本 | 容器内命令 | 实测容器退出码 | 实测证据（`run-20261222T101026-c5836df9`） |
| --- | --- | --- | --- |
| 坏版 | `go test -count=1 -v ./...` | 1 | 全量输出唯一 `--- FAIL: TestChargeRetriesLockContention (0.00s)`，结构化检查全部通过 |
| 修补版 | `go test -count=1 -v ./...` | 0 | 无 `--- FAIL`，四项保护性回归与 `ExampleCharge` 逐名通过（判定输入未过滤） |

脚本判定 `INCONCLUSIVE`、实测退出码 **2**。判定依据：除目标断言证据外无任何矛盾，但判定
输入缺少 `CHECKOUT_LOCK_CONTENTION` 与 `committed=0 attempts=1`（两条独立理由），无法确认
坏版失败是目标断言失败，按“证据不足”记录 `INCONCLUSIVE`；即使其他检查全部通过也**不允许
`PASS`**。

### 本轮仓库验证

`gofmt`（无格式差异）、`go vet ./...`、`go test -count=1 ./...`（全量，不带命名计数）、
`go build ./...`、`git diff --check`，全部通过。正常复现脚本本轮未改动，第 2 轮实测
`PASS`（退出码 0）继续有效。

## 第 4 轮实测记录（脱敏，三场景收尾复跑）

本轮为收尾修订，基线 dev `86e65e6c7b885e44f58c2ad6abe66161108cedd0`：

1. `run-invalid-env.ps1` 去掉文件尾多余空行（上一轮基线差异检查退出 2 的唯一原因）。
2. 三个脚本的 `summary.txt` 改为写入各自的 `run-<时间戳>-<随机>` 子目录（与本次运行的
   日志同目录），不再写 RunRoot 根，避免覆盖历史摘要；摘要文本新增 `Summary` 一行记录位置。
3. `run-inconclusive.ps1` 的判定输入改为**只移除坏版目标断言行**：坏版输出中同时携带
   `CHECKOUT_LOCK_CONTENTION` 与 `committed=0 attempts=1` 的那一行被移除，其余判定输入
   全部保留，因此 `INCONCLUSIVE` 只能由目标断言缺失触发。

实测环境：Windows，PowerShell 5.1，Docker 29.6.1，镜像
`golang@sha256:1699c10…e052`（linux/amd64，`--pull=never`，本机已预置）。样例为
`%TEMP%\checkout-sample`，坏版/修补版提交与固定测试 SHA-256 `14745e05…` 在两份导出中均
核对一致后才进容器。三个场景全部实跑：

| 场景 | 脚本 | RunDir | 实测退出码 | 判定 | 判定依据 |
| --- | --- | --- | --- | --- | --- |
| 正常复现 | `run-repro.ps1` | `run-20261222T101834-9307b937` | 0 | `PASS` | 坏版退出 1，全量输出唯一 `--- FAIL: TestChargeRetriesLockContention (0.00s)`，失败块含 `CHECKOUT_LOCK_CONTENTION` 与 `committed=0 attempts=1`；修补版退出 0；六项逐名 `=== RUN` + `--- PASS`；无回归标识 |
| 环境损坏 | `run-invalid-env.ps1` | `run-20261222T101846-454a646e` | 1 | `INVALID` | 两版容器退出码均为 **1（坏版 1 / 修补版 1）**；两版均无 `=== RUN`，容器报错 `failed to initialize build cache at /tmp/gocache: mkdir /tmp/gocache/00: read-only file system` |
| 证据不足 | `run-inconclusive.ps1` | `run-20261222T101852-52c76941` | 2 | `INCONCLUSIVE` | 坏版退出 1、修补版退出 0，结构检查全部通过；判定依据恰为目标断言缺失的两条理由（`CHECKOUT_LOCK_CONTENTION` 与 `committed=0 attempts=1` 均不在 `TestChargeRetriesLockContention` 输出块中） |

证据不足场景核验：原始坏版日志 27 行，判定输入 26 行，差异恰好为唯一一条目标断言行
（`charge_test.go:55: CHECKOUT_LOCK_CONTENTION: … committed=0 attempts=1 …`）；该标识在
原始日志中 1 处、判定输入中 0 处；判定输入仍保留 11 行 `=== RUN` 与 1 行 `--- FAIL`，
其余判定输入全部保留，`INCONCLUSIVE` 确实由目标断言缺失触发。`summary.txt` 实测写入各自
`run-*` 目录；RunRoot 根下上一轮的历史 `summary.txt`（写入时间早于本轮运行）未被读写或
覆盖，三个脚本均未删除任何既有内容。

本轮仓库验证：`gofmt`（无格式差异）、`go vet ./...`、`go test -count=1 ./...`（全量，不带
命名计数）、`go build ./...`、`git diff --check`，全部通过。关于 Go 测试的区分：仓库既有
的 Go 验收测试 `internal/evaluation/checkout_expectations_test.go` 已随全量
`go test -count=1 ./...` 实跑并通过；本轮**未新增** L2 专用 Go 验收测试，L2 三场景的验收
由本目录三个 PowerShell 脚本在 Docker 中实跑承担。

## 第 5 轮实测记录（脱敏，证据不足场景收紧复跑）

本轮仅修订并复跑证据不足场景（基线 dev `db41ed06300c576529af63dc8b581bcfbcfb6a6e`），
`run-inconclusive.ps1` 的判定输入构造收紧为：

1. 不再用 OR 过滤（旧写法会把含任一标识的所有行都删掉），而是先在坏版**原始输出**中定位
   `TestChargeRetriesLockContention` 失败块，再在块内找同时携带 `CHECKOUT_LOCK_CONTENTION`
   与 `committed=0 attempts=1` 的行，**当且仅当恰好一条**时只删除这一行；
2. 无法唯一定位（失败块缺失、候选 0 条或多条）时不删除任何行，如实记 `INVALID`；判定不再
   预设"断言缺失"——`INCONCLUSIVE` 只能在确认唯一行已移除且判定输入中两标识均缺失后给出；
3. 摘要新增 `Removal`/`RemovedLine` 行，记录移除位置与被移除行内容，便于复核。

实测环境：Windows，PowerShell 5.1，Docker 29.6.1，镜像
`golang@sha256:1699c10…e052`（linux/amd64，`--pull=never`，本机已预置）。样例为
`%TEMP%\checkout-sample`，坏版/修补版提交与固定测试 SHA-256 `14745e05…` 在两份导出中均核对
一致后才进容器。

| 版本 | 容器内命令 | 实测容器退出码 | 实测证据（`run-20261222T102825-7f7e4e7b`） |
| --- | --- | --- | --- |
| 坏版 | `go test -count=1 -v ./...` | 1 | 全量输出唯一 `--- FAIL: TestChargeRetriesLockContention (0.00s)`；失败块内同时携带两标识的行恰 1 条（第 3 行，共 27 行），被整体移除 |
| 修补版 | `go test -count=1 -v ./...` | 0 | 无 `--- FAIL`，四项保护性回归与 `ExampleCharge` 逐名通过（判定输入未过滤） |

脚本判定 `INCONCLUSIVE`、实测退出码 **2**（`badExit=1`、`fixedExit=0`）。判定依据（实测
核验）：原始坏版日志 27 行，判定输入 26 行，`Compare-Object` 差异恰好 1 行——被移除的唯一
目标断言行（`charge_test.go:55: CHECKOUT_LOCK_CONTENTION: … committed=0 attempts=1 …`）；
`CHECKOUT_LOCK_CONTENTION` 与 `committed=0 attempts=1` 在原始日志各 1 处、判定输入中均
0 处；判定输入仍保留 11 行 `=== RUN` 与 1 行 `--- FAIL`，其余判定输入全部保留。摘要中
`Removal` 记录 `removed exactly 1 line (line 3 of 27) from the
TestChargeRetriesLockContention failure block`，`INCONCLUSIVE` 的两条理由是判定阶段在过滤后
输入上实测得出的，不是预设结论；若无法唯一定位，脚本将改判 `INVALID` 并如实记录，不会声称
断言缺失。

本轮仓库验证：`gofmt`（无格式差异）、`go vet ./...`、`go test -count=1 ./...`（全量，不带
命名计数）、`go build ./...`、`git diff --check`，全部通过。正常复现与环境损坏脚本本轮未
改动，第 4 轮实测结果（正常复现 `PASS` 退出码 0；环境损坏 `INVALID` 退出码 1，两版容器
退出码 1/1）继续有效。

## 第 6 轮实测记录（脱敏，证据不足脚本复核修正复跑）

本轮仅修订并复跑证据不足场景（基线 dev `c6a41de2b393034c6e2e9e42a880fc6ee3eed8e2`；脚本修订
提交 `0691ce01a8f3155b0c2ded9df6e86a4761089d5b`）。针对上一轮复核意见，`run-inconclusive.ps1`
进一步收紧：

1. 删行前置条件加严：先确认目标失败块**唯一且完整**——坏版原始输出中
   `=== RUN TestChargeRetriesLockContention` 恰好 1 行，且该块以自己的
   `--- FAIL: TestChargeRetriesLockContention` 行结束；随后才在确认的块内找同时携带两个标识
   的唯一行。失败块缺失/不完整/不唯一、候选 0 条或多条时一律不移除任何行。
2. 判定门控加严：结构异常（`=== RUN` 行数、通过数、目标块在判定输入中不完整或无法定位、
   `no tests to run` 等）单独记为 `INVALID` 依据，不再混入 `INCONCLUSIVE` 证据；
   `INCONCLUSIVE` 仅在 (a) 唯一目标断言行已确认移除、(b) 过滤后目标块内两个标识**均**缺失、
   (c) 其余结构检查全部通过时给出；目标标识仍在过滤输入中、或只缺其中一个标识时，如实判
   `INVALID` 并说明原因。

实测环境：Windows，PowerShell 5.1，Docker 29.6.1，镜像
`golang@sha256:1699c10…e052`（linux/amd64，`--pull=never`，本机已预置）。样例为
`%TEMP%\checkout-sample`，坏版/修补版提交与固定测试 SHA-256 `14745e05…` 在两份导出中均核对
一致后才进容器。

### 正常路径 · 证据不足 → INCONCLUSIVE

| 版本 | 容器内命令 | 实测容器退出码 | 实测证据（`run-20261222T103744-01406bfb`） |
| --- | --- | --- | --- |
| 坏版 | `go test -count=1 -v ./...` | 1 | 全量输出唯一 `--- FAIL: TestChargeRetriesLockContention (0.00s)`；确认块（`=== RUN` 第 2 行、`--- FAIL` 第 4 行）内同时携带两标识的行恰 1 条（第 3 行，共 27 行），被整体移除 |
| 修补版 | `go test -count=1 -v ./...` | 0 | 无 `--- FAIL`，四项保护性回归与 `ExampleCharge` 逐名通过（判定输入未过滤） |

脚本判定 `INCONCLUSIVE`、实测退出码 **2**（`badExit=1`、`fixedExit=0`）。判定依据（实测
核验）：原始坏版日志 27 行，判定输入 26 行，差异恰好 1 行——被移除的唯一目标断言行
（`charge_test.go:55: CHECKOUT_LOCK_CONTENTION: … committed=0 attempts=1 …`）；
`CHECKOUT_LOCK_CONTENTION` 与 `committed=0 attempts=1` 在原始日志各 1 处、判定输入中均
0 处；判定输入仍保留 11 行 `=== RUN` 与 1 行 `--- FAIL`；除目标断言缺失的两条理由外无任何
结构异常，`INCONCLUSIVE` 由过滤后输入上的实测得出而非预设，摘要 `Removal` 记录
`removed exactly 1 line (line 3 of 27) from the confirmed TestChargeRetriesLockContention
failure block (=== RUN at line 2, --- FAIL at line 4)`。

### 守卫路径 · 定位失败 → INVALID

用改动块内定位标记（`committed=0 attempts=1` → `attempts=9`）的临时脚本副本复跑
（`run-20261222T103805-e5d33a96`，RunRoot `%TEMP%\checkout-l2-inconclusive-sabotage`）：确认块
内无双标记行 → 不移除任何行、不写出 `test.judgment-filtered.log`（实测确认该文件不存在），
判定 `INVALID`、实测退出码 **1**（`badExit=1`、`fixedExit=0`），理由如实记录为
`no line carrying both markers in the confirmed target failure block`。

本轮仓库验证：`gofmt`（无格式差异）、`go vet ./...`、`go test -count=1 ./...`（全量，不带
命名计数）、`go build ./...`、`git diff --check`，全部通过。正常复现与环境损坏脚本本轮未
改动，第 4 轮实测结果（正常复现 `PASS` 退出码 0；环境损坏 `INVALID` 退出码 1，两版容器
退出码 1/1）继续有效。

## 第 7 轮实测记录（脱敏，证据不足脚本删行边界修正复跑）

本轮仅修订并复跑证据不足场景（基线 dev `f35a0b95e6cb18e78c6f76caf593a094aed9a732`）。针对
上一轮复核意见，`run-inconclusive.ps1` 的删行逻辑再收紧两处：

1. 删行候选仅限 `=== RUN TestChargeRetriesLockContention` 与
   `--- FAIL: TestChargeRetriesLockContention` **两行边界之间**（严格排除边界行）：`=== RUN`
   行与 `--- FAIL` 行本身永远不被移除，即使它们携带双标记；
2. 删行前在**全量原始输出**中确认 `--- FAIL: TestChargeRetriesLockContention` 恰好 1 行：
   出现重复的目标 `--- FAIL` 行（含第一条带双标记的两条 `--- FAIL` 场景）即判 `INVALID`、
   不移除任何行；两边界行之间出现其他结构行同样判 `INVALID`、不移除任何行。

实测环境：Windows，PowerShell 5.1，Docker 29.6.1，镜像
`golang@sha256:1699c10…e052`（linux/amd64，`--pull=never`，本机已预置）。样例为
`%TEMP%\checkout-sample`，坏版/修补版提交与固定测试 SHA-256 `14745e05…` 在两份导出中均核对
一致后才进容器。

### 正常路径 · 证据不足 → INCONCLUSIVE（Docker 实跑）

| 版本 | 容器内命令 | 实测容器退出码 | 实测证据（`run-20261222T104611-ba34d7cd`） |
| --- | --- | --- | --- |
| 坏版 | `go test -count=1 -v ./...` | 1 | 全量输出唯一 `--- FAIL: TestChargeRetriesLockContention (0.00s)`；确认块（`=== RUN` 第 2 行、`--- FAIL` 第 4 行）内同时携带两标识的行恰 1 条（第 3 行，共 27 行），被整体移除 |
| 修补版 | `go test -count=1 -v ./...` | 0 | 无 `--- FAIL`，四项保护性回归与 `ExampleCharge` 逐名通过（判定输入未过滤） |

脚本判定 `INCONCLUSIVE`、实测退出码 **2**（`badExit=1`、`fixedExit=0`）。判定依据（实测
核验）：原始坏版日志 27 行，判定输入 26 行，`Compare-Object` 差异恰好 1 行——被移除的唯一
目标断言行（`charge_test.go:55: CHECKOUT_LOCK_CONTENTION: … committed=0 attempts=1 …`）；
两个标识在原始日志各 1 处、判定输入中均 0 处；判定输入仍保留 11 行 `=== RUN` 与 1 行
`--- FAIL`；摘要 `Removal` 记录 `removed exactly 1 line (line 3 of 27) from the confirmed
TestChargeRetriesLockContention failure block (=== RUN at line 2, --- FAIL at line 4)`；
`test.judgment-filtered.log` 仅在确认移除后写出。

### 守卫路径 · 删行边界修正的四种回放核验 → 均按预期

四种核验用**临时回放副本**执行（位于 TEMP、不入库；与正式脚本逐字一致，仅把容器执行替换为
预置日志回放——固定测试输出在固定提交上确定性不变，而重复/双标记的 `--- FAIL` 行不可能由
固定测试真实产生，故用回放构造这些判据输入）。判定、过滤、写日志逻辑与正式脚本完全相同：

| 变体 | 预置坏版日志差异 | 实测退出码 | 判定 | 过滤日志 | `Removal` 记录 |
| --- | --- | --- | --- | --- | --- |
| control（对照） | 无（真实日志原样回放） | 2 | `INCONCLUSIVE` | 写出（1 个） | 同正常路径 |
| dup-fail（重复失败行） | 目标 `--- FAIL` 行重复出现（共 2 条） | 1 | `INVALID` | **未写出（0 个）** | `failed: 2 '--- FAIL: TestChargeRetriesLockContention' lines in the raw log; the failure block is not unique and nothing was removed` |
| marked-end（结束行带双标记） | 移除块内断言行后，唯一携带双标记的是 `--- FAIL` 结束行 | 1 | `INVALID` | **未写出（0 个）** | `failed: no line carrying both markers in the confirmed target failure block`（边界行未被删除） |
| marked-first-of-two（上一轮复核指出的误判场景） | 两条目标 `--- FAIL`，第一条带双标记、块内断言行移除 | 1 | `INVALID` | **未写出（0 个）** | `failed: 2 '--- FAIL: TestChargeRetriesLockContention' lines in the raw log; the failure block is not unique and nothing was removed` |

control（对照）按预期写出恰好 1 份 `test.judgment-filtered.log`；三个异常变体（dup-fail、
marked-end、marked-first-of-two）均不写（实测确认为 0 个文件），即未确认唯一移除时不产生
任何"断言缺失"的判定输入；marked-first-of-two 变体证实重复失败行不再被"删掉第一条带双标记
的 `--- FAIL`"掩盖成 `INCONCLUSIVE`。control 对照确认回放装置与正式脚本行为一致。

本轮仓库验证：`gofmt`（无格式差异）、`go vet ./...`、`go test -count=1 ./...`（全量，不带
命名计数；`cmd/devcontext`、`internal/app`、`internal/domain`、`internal/evaluation`、
`internal/gate`、`internal/matcher`、`internal/store` 全部 `ok`）、`go build ./...`、
`git diff --check`，全部通过。正常复现与环境损坏脚本本轮未改动，第 4 轮实测结果（正常复现
`PASS` 退出码 0；环境损坏 `INVALID` 退出码 1，两版容器退出码 1/1）继续有效。

## 第 8 轮实测记录（脱敏，证据不足脚本过滤前置拒绝修正复跑）

本轮仅修订并复跑证据不足场景（基线 dev `d7e0a16724ddd407df277ab06ae5dd645c0c9948`）。针对
上一轮复核指出的两个缺口，`run-inconclusive.ps1` 再收紧两处：

1. 删行前置拒绝双标记结束行：确认失败块完整后、任何过滤发生前，先检查目标
   `--- FAIL: TestChargeRetriesLockContention` 边界行本身是否同时携带
   `CHECKOUT_LOCK_CONTENTION` 与 `committed=0 attempts=1`。边界行永远不是删行候选，若它
   带双标记，删除块内断言行也无法让证据消失，此时直接判 `INVALID`、不移除任何行、**不写出**
   `test.judgment-filtered.log`（此前该场景会先写出过滤日志再判 `INVALID`）。
2. 块内结构行检查识别前导空白：块内结构行检查由 `^(=== RUN|--- PASS|--- FAIL|PASS|FAIL|ok)\b`
   改为 `^\s*(...)\b`。go test 对子测试结果行使用缩进（如
   `    --- FAIL: TestChargeRetriesLockContention/sub`），此类行不会匹配目标 `--- FAIL`
   唯一性检查（测试名后紧跟 `/` 而非空白），旧检查会把它漏过；若它携带双标记，旧脚本会把它
   当作断言候选删除。新检查把缩进结构行识别为结构行，含缩进结构行的块不再完整，判 `INVALID`、
   不移除任何行、不写过滤日志。

实测环境：Windows，PowerShell 5.1，Docker 29.6.1，镜像
`golang@sha256:1699c10…e052`（linux/amd64，`--pull=never`，本机已预置）。样例为
`%TEMP%\checkout-sample`，坏版/修补版提交与固定测试 SHA-256 `14745e05…` 在两份导出中均核对
一致后才进容器。

### 正常路径 · 证据不足 → INCONCLUSIVE（Docker 实跑）

| 版本 | 容器内命令 | 实测容器退出码 | 实测证据（`run-20261222T105831-0d190748`） |
| --- | --- | --- | --- |
| 坏版 | `go test -count=1 -v ./...` | 1 | 全量输出唯一 `--- FAIL: TestChargeRetriesLockContention (0.00s)`；确认块（`=== RUN` 第 2 行、`--- FAIL` 第 4 行）内同时携带两标识的行恰 1 条（第 3 行，共 27 行），被整体移除 |
| 修补版 | `go test -count=1 -v ./...` | 0 | 无 `--- FAIL`，四项保护性回归与 `ExampleCharge` 逐名通过（判定输入未过滤） |

脚本判定 `INCONCLUSIVE`、实测退出码 **2**（`badExit=1`、`fixedExit=0`）。判定依据（实测
核验）：原始坏版日志 27 行、判定输入 26 行，差异恰好 1 行——被移除的唯一目标断言行；两个
标识在原始日志中各 1 处、判定输入中均 0 处；判定输入仍保留 11 行 `=== RUN` 与 1 行
`--- FAIL`；`test.judgment-filtered.log` 恰写出 1 份（仅在确认移除后写出）。

### 守卫路径 · 过滤前置拒绝的回放核验 → 均按预期

四种核验用**临时回放副本**执行（位于 TEMP、不入库；与正式脚本逐字一致，仅把容器执行替换为
预置日志回放；control 的预置坏版日志即本轮 Docker 实跑的真实原始日志，重复/双标记的
`--- FAIL` 行不可能由固定测试真实产生，故异常样例用回放构造）：

| 变体 | 预置坏版日志差异 | 实测退出码 | 判定 | 过滤日志 | `Removal` 记录 |
| --- | --- | --- | --- | --- | --- |
| control（对照） | 无（真实日志原样回放） | 2 | `INCONCLUSIVE` | **写出（1 个）** | 同正常路径（确认块内唯一双标记行被移除） |
| marked-end（结束行带双标记且块内仍有合法断言） | 目标 `--- FAIL` 结束行追加双标记 | 1 | `INVALID` | **未写出（0 个）** | `failed: the target --- FAIL boundary line carries both markers; nothing removed`（本轮新拒绝路径） |
| subtest-marked（块内缩进双标记 `--- FAIL` 行） | 块内插入缩进的 `    --- FAIL: TestChargeRetriesLockContention/sub` 双标记行 | 1 | `INVALID` | **未写出（0 个）** | `failed: a structural result line appears inside the target failure block; nothing removed`（本轮新拒绝路径，前导空白被识别为结构行） |
| dup-fail（重复失败行，第 7 轮守卫复跑） | 目标 `--- FAIL` 行重复出现（共 2 条） | 1 | `INVALID` | **未写出（0 个）** | `failed: 2 '--- FAIL: TestChargeRetriesLockContention' lines in the raw log; the failure block is not unique and nothing was removed` |

control 写出恰好 1 份过滤日志；三个异常变体均不写（实测确认为 0 个文件），即未确认唯一移除
时不产生任何"断言缺失"的判定输入。marked-end 变体证实：结束行带双标记时不再"先写过滤日志
再判 INVALID"；subtest-marked 变体证实：缩进的双标记 `--- FAIL` 行不再被当作断言删除。

本轮仓库验证：`gofmt`（无格式差异）、`go vet ./...`、`go test -count=1 ./...`（全量，不带
命名计数）、`go build ./...`、`git diff --check`，全部通过。正常复现与环境损坏脚本本轮未
改动，第 4 轮实测结果（正常复现 `PASS` 退出码 0；环境损坏 `INVALID` 退出码 1，两版容器
退出码 1/1）继续有效。

## 第 9 轮实测记录（脱敏，三场景独立复跑 + 空仓库「未执行」复跑 + 守卫回放）

本轮只修订本 README，脚本无改动（相对开发基线 `f28da61…` 的脚本改动是第 1–3 轮加入的
「未执行」记录，本轮以实跑与回放复核）。实测环境：Windows，PowerShell 5.1，Docker 29.6.1，
镜像 `golang@sha256:1699c10…e052`（linux/amd64，`--pull=never`，`docker image inspect`
确认本机已预置）。样例为本轮从空目录新生成一次（`generate.ps1` 退出码 0），坏版
`9390f8f…`、修补版 `d268218…` 与固定测试 SHA-256 `14745e05…` 均与 `testdata/checkout/README.md`
一致，两份导出核对一致后才进容器。

### Docker 实跑 · 三场景按 `expected.md` 独立复跑

| 场景 | 脚本 | RunDir | 实测退出码 | 判定 | 判定依据 |
| --- | --- | --- | --- | --- | --- |
| 正常复现 | `run-repro.ps1` | `run-20261222T150725-d80235f5` | 0 | `PASS` | 坏版退出 1，全量输出唯一 `--- FAIL: TestChargeRetriesLockContention (0.00s)`，失败块含 `CHECKOUT_LOCK_CONTENTION` 与 `committed=0 attempts=1`；修补版退出 0；六项逐名 `=== RUN` + `--- PASS`；无回归标识 |
| 环境损坏 | `run-invalid-env.ps1` | `run-20261222T150738-f32058d0` | 1 | `INVALID` | 两版容器退出码均为 **1（坏版 1 / 修补版 1）**；两版均无 `=== RUN`，报 `failed to initialize build cache at /tmp/gocache: mkdir /tmp/gocache/00: read-only file system` |
| 证据不足 | `run-inconclusive.ps1` | `run-20261222T150745-c77d4b4c` | 2 | `INCONCLUSIVE` | 坏版退出 1、修补版退出 0；确认块（`=== RUN` 第 2 行、`--- FAIL` 第 4 行）内同时携带两标识的行恰 1 条（第 3 行，共 27 行），被整体移除；判定输入中两标识均 0 处，其余判定输入全部保留 |

### 空仓库「未执行」复跑方法（#16 缺口；复跑装置为 Docker 实跑脚本，零容器）

空 Git 仓库没有任何提交，两个固定提交都不存在。复跑方法（PowerShell）：

```powershell
# 1. 空 Git 仓库（只 init、不 commit：两个固定提交都不存在）。
#    目录名用完整 GUID 命名，只创建一次；不创建、不递归删除任何固定 %TEMP% 路径。
$tmp = [System.IO.Path]::GetTempPath()
$empty = Join-Path $tmp ('checkout-l2-empty-' + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $empty -Force | Out-Null
git -C $empty init

# 2. 三个脚本各用一个独立的 GUID 命名 RunRoot；脚本自身从不删除 RunRoot 内容，
#    每次运行在 -RunRoot 下新建唯一 run-* 子目录，summary.txt 与日志同在该 run-* 目录。
$roots = [ordered]@{
  'run-repro'        = Join-Path $tmp ('checkout-l2-empty-run-' + [guid]::NewGuid().ToString('N'))
  'run-invalid-env'  = Join-Path $tmp ('checkout-l2-empty-inv-' + [guid]::NewGuid().ToString('N'))
  'run-inconclusive' = Join-Path $tmp ('checkout-l2-empty-inc-' + [guid]::NewGuid().ToString('N'))
}
foreach ($s in $roots.Keys) {
  powershell -NoProfile -ExecutionPolicy Bypass -File "testdata/checkout/l2/$s.ps1" -SampleRepo $empty -RunRoot $roots[$s]
  # 期望退出码 1：Verdict INVALID；badStatus / fixedStatus 均为 NOT_RUN (git archive failed)；
  # summary.txt 在 $roots[$s]\run-*\summary.txt，run-* 目录内无 test.*.log（未启动 Docker）。
}

# 3. 清理（由人工执行；脚本自身从不删除 RunRoot 内容；只删除本轮创建的唯一目录，
#    不递归删除任何固定 %TEMP% 路径）
Remove-Item -LiteralPath (@($empty) + @($roots.Values)) -Recurse -Force -ErrorAction SilentlyContinue
```

注：第 9 轮实测时用的是固定 `%TEMP%\checkout-empty` 路径（无 `-RunRoot`，见下文历史记录）。
上面的代码块是**当前可直接执行**的复跑方法；第 10 轮起复跑统一改用**唯一临时目录**
（与上文「复跑命令（PowerShell）」一致），不再创建或递归删除固定的 `%TEMP%` 路径；
空仓库目录同样按完整 GUID 命名、只创建一次。

三个脚本实测均退出 **1**、判定 `INVALID`（RunDir 依次为 `run-20261222T150803-6243f46b`、
`run-20261222T150808-d379fb16`、`run-20261222T150813-aa0d6529`，RunRoot 分别为
`%TEMP%\checkout-l2-empty-*`）。脱敏摘要要点：

- `badStatus` / `fixedStatus` 均为 `NOT_RUN (git archive failed)`——两版都**未执行**，各自单独成行记录；
- 两版的退出列均无容器退出码（`run-repro` / `run-inconclusive` 的 `exit=` 后为空，`run-invalid-env` 为 `exit=n/a`）；
- 摘要无 `Logs` 行，`run-*` 目录下没有 `test.*.log`，也没有 `test.judgment-filtered.log`——两版都未启动 Docker、无任何测试输出；
- `Reason` 记录具体准备失败原因：`git archive failed for the bad commit 9390f8f… (exit 128): fatal: not a tree object: 9390f8f…`（修补版同理，`d268218…`）。

任一版本的准备失败都会同时阻止两版启动容器：Docker 循环只在准备阶段未记录任何矛盾时执行，
因此坏版准备失败时修补版同样保持 `NOT_RUN`，不产生容器退出码或测试日志。

### 其余准备失败分支按同一方式记录（临时 sabotage 副本，位于 TEMP、不入库）

用只改一个常量或一处参数的 `run-repro.ps1` 临时副本复跑（样例为同一份固定样例），三个分支
均判定 `INVALID`、实测退出码 **1**，两版均 `NOT_RUN` 且带具体原因，run-* 目录内
`test.*.log` 实测为 0 个（未启动 Docker）：

| 分支 | sabotage 方式 | badStatus / fixedStatus | Reason 要点 |
| --- | --- | --- | --- |
| 固定测试 SHA-256 不匹配 | 测试 SHA 常量改为全 0 | `NOT_RUN (fixed test SHA-256 mismatch)` | `fixed test SHA-256 mismatch in bad commit: got 14745e05…, want 000…000`（修补版同理） |
| 固定测试文件缺失 | `$testRel` 改为不存在的路径 | `NOT_RUN (service/payment/nope_test.go missing)` | `bad commit 9390f8f… does not contain service/payment/nope_test.go as a regular file`（修补版同理） |
| 解包失败 | tar 参数指向不存在的归档 | `NOT_RUN (tar extraction failed)` | `tar extraction failed for the bad commit 9390f8f… (exit 1): tar: .nope: Not found in archive`（修补版同理） |

### 过滤守卫 · 日志回放核验（非 Docker 实跑）

四种核验用**临时回放副本**执行（位于 TEMP、不入库；与正式脚本逐字一致，仅把容器执行替换为
预置日志回放——control 的坏版预置日志即本轮 Docker 实跑的真实原始日志，固定测试输出在固定
提交上确定性不变，而重复/双标记的 `--- FAIL` 行不可能由固定测试真实产生，故异常样例用回放
构造）。判定、过滤、写日志逻辑与正式脚本完全相同：

| 变体 | 预置坏版日志差异 | 实测退出码 | 判定 | 过滤日志 | `Removal` 记录 |
| --- | --- | --- | --- | --- | --- |
| control（对照） | 无（真实日志原样回放） | 2 | `INCONCLUSIVE` | **写出（1 个）** | `removed exactly 1 line (line 3 of 27) from the confirmed TestChargeRetriesLockContention failure block (=== RUN at line 2, --- FAIL at line 4)` |
| dup-fail（重复失败行） | 目标 `--- FAIL` 行重复出现（共 2 条） | 1 | `INVALID` | **未写出（0 个）** | `failed: 2 '--- FAIL: TestChargeRetriesLockContention' lines in the raw log; the failure block is not unique and nothing was removed` |
| marked-end（结束行带双标记） | 目标 `--- FAIL` 结束行追加双标记（块内断言行仍在） | 1 | `INVALID` | **未写出（0 个）** | `failed: the target --- FAIL boundary line carries both markers; nothing removed` |
| subtest-marked（块内缩进双标记行） | 块内插入缩进的 `    --- FAIL: TestChargeRetriesLockContention/sub` 双标记行 | 1 | `INVALID` | **未写出（0 个）** | `failed: a structural result line appears inside the target failure block; nothing removed` |

control 写出恰好 1 份 `test.judgment-filtered.log`；三个异常变体均不写（实测确认为 0 个
文件），即未确认唯一移除时不产生任何「断言缺失」的判定输入，过滤守卫行为与第 7、8 轮一致。

### Docker 实跑、准备故障注入与日志回放的区分

- **Docker 实跑**：上文三场景复跑与空仓库三脚本复跑。两版各进一个一次性容器
  （`--pull=never`、`--network none`、linux/amd64、非 root、只读 `/work` 挂载），判定基于
  容器内 `go test` 的真实输出；空仓库场景实际上零容器启动（准备阶段即失败）。
- **准备故障注入**：上文 sabotage 分支核验。脚本为 TEMP 中的临时副本，只改动一个常量或
  一处参数（测试 SHA 常量、`$testRel`、tar 参数），`git`/`tar` 仍是**真实进程**并对真实
  样例执行，容器循环因记录到准备矛盾而整体跳过——**不属于日志回放**，没有任何预置测试
  输出，run-* 目录内实测 0 个 `test.*.log`。
- **日志回放**：上文过滤守卫核验。脚本为 TEMP 中的临时副本，仅把容器执行替换为预置日志；
  固定测试输出在固定提交上确定性不变，回放与实跑产生相同的判定输入；异常样例（重复/
  双标记 `--- FAIL` 行）不可能由固定测试真实产生，只能由回放构造。回放不启动任何容器。

### 本轮仓库验证

`gofmt`（无格式差异）、`go vet ./...`、`go build ./...`、`go test -count=1 ./...`（全量
8 个包 `ok`，含既有验收测试 `internal/evaluation/checkout_expectations_test.go`）、
`git diff --check`，全部通过。本轮脚本无改动；第 1–3 轮加入的「未执行」记录经本轮三个
场景、空仓库与 sabotage 分支实测复核通过。

## 第 10 轮修订记录（脱敏，摘要退出列修复 + README 复跑方法）

本轮只修两处，不改变固定提交、测试 SHA-256、镜像摘要、容器隔离参数与退出码语义：

- `run-invalid-env.ps1`：当一版容器已执行、另一版 docker 进程启动失败时，已执行版本的
  **真实退出码现在写入摘要退出列**（此前该分支下 `badExit`/`fixedExit` 的 `exit=` 为空）。
  判定仍为 `INVALID`（退出码 1）；未达容器的版本退出列保持为空（`n/a`），与
  `run-repro.ps1` / `run-inconclusive.ps1` 直接输出 `$v['ExitCode']` 的行为一致。
- `README.md`：上文「复跑命令（PowerShell）」改用**唯一临时目录**（样例仓库与三个 RunRoot
  各一个 GUID 命名目录，传 `-RunRoot`），不再创建或递归删除固定的
  `%TEMP%\checkout-sample`、`%TEMP%\checkout-l2-*` 路径；并把**准备故障注入**与**日志回放**
  分开记录（见上文「Docker 实跑、准备故障注入与日志回放的区分」）。

实测环境：Windows，PowerShell 5.1，Docker 29.6.1，镜像 `golang@sha256:1699c10…e052`
（linux/amd64，本机预置，`--pull=never`）。本轮实测（均为真实执行，非预期推演）：

1. 空仓库「未执行」回归：唯一临时目录中 `git init`（只 init、不 commit）后依次复跑三脚本
   （各自唯一 RunRoot），均退出 **1**、判定 `INVALID`；`badStatus` / `fixedStatus` 均为
   `NOT_RUN (git archive failed)`，退出列无容器退出码，run-* 目录内 0 个 `test.*.log`，
   `Reason` 记录 `git archive failed … fatal: not a tree object`。
2. 混合场景（一版已有 ExitCode、另一版 docker 启动失败）：TEMP 中的临时副本
   （与正式脚本逐字一致，仅把坏版 docker 换为本地退出 1 的替身进程、修补版换为不存在的
   可执行文件名），实测退出 **1**、判定 `INVALID`；摘要中坏版 `exit=1`（真实退出码写入退出列，
   不留空）、`fixedStatus` 为 `NOT_RUN (docker could not be started)`、修补版退出列 `n/a`。
3. `git diff --check` 退出 0。

未执行项：真实 Docker Desktop 下「一版容器执行成功、另一版 docker 进程启动失败」的组合
无法稳定注入，第 2 项以临时替身副本回放验证（与正式脚本逐字一致，仅替换进程入口）；
`git`/`tar` 完全无法启动的分支仍未单独实测（记录路径与空仓库共用同一段代码）。

## 未执行项（后续轮次）

- `internal/evaluation/` 下的 L2 专用 Go 验收测试未新增（既有 Go 验收测试
  `internal/evaluation/checkout_expectations_test.go` 已随全量 `go test -count=1 ./...`
  实跑；L2 三场景的验收由本目录三个 PowerShell 脚本在 Docker 中实跑承担）。
- 后续轮次如需复核，可按上文"复跑命令（PowerShell）"重新执行三个场景；空仓库「未执行」
  场景可按上文"空仓库「未执行」复跑方法"中的可执行代码块复跑（完整 GUID 命名的空仓库
  与三个独立 RunRoot，不再使用第 9 轮的固定 `%TEMP%\checkout-empty` 路径）。
- `git` / `tar` 完全无法启动（进程启动失败）的分支本轮未单独实测；其 `NOT_RUN` 记录路径与
  空仓库、解包失败等准备失败共用同一段代码（第 1–3 轮已加入，第 9 轮复核了其余分支）。

## 第 11 轮修订记录（run-repro.ps1 启动判定只认探针 + cidfile）

本轮只改 `run-repro.ps1` 的逐版启动判定，不改变固定提交、测试 SHA-256、镜像摘要、容器隔离参数、
`go test -count=1 -v ./...` 与退出码语义：

- `run-repro.ps1`：容器启动证据只取「首行探针 `DOCKER-START-PROBE-<随机 token>` + `--cidfile` 中的
  64 位十六进制容器 ID」，两者同时有效即记该版 `RUN`，并保留容器真实退出码与 stderr；`=== RUN` 只作为
  第 4 节的测试证据判定，不再作为启动条件。此前探针与 CID 均有效、但 Go 在首个测试前因缓存/构建错误
  退出（无 `=== RUN`）时，摘要会误报 `NOT_RUN`、`exit=n/a`。

### 本轮实测（Windows，PowerShell 5.1，docker 客户端 29.6.1；本机 Docker daemon 未运行）

1. **启动后、首个测试前失败（TEMP 临时回放副本，仅把 docker 调用替换为预置输出）**：探针行 + 有效
   cidfile + stderr `go: build error: failed to initialize build cache at /tmp/gocache: read-only file system`，
   退出 1，无 `=== RUN`。实测退出 **1**，判定 `INVALID`；摘要 `badStatus: RUN`、`badExit: exit=1`、
   `fixedStatus: RUN`、`fixedExit: exit=1`，`Reason` 保留该具体错误
   （`docker reported an error for the bad version: go: build error: failed to initialize build cache at /tmp/gocache: read-only file system`）。
2. **Docker 客户端可启动、daemon 不可达（`DOCKER_HOST=npipe:////./pipe/devcontext-missing-pipe`，真实
   docker 客户端进程）**：`run-repro.ps1` 实测退出 **1**、`INVALID`；两版 `NOT_RUN (docker did not start a container)`、
   退出列 `exit=n/a`，`Reason` 含实际连接错误（`failed to connect to the docker API at npipe:////./pipe/devcontext-missing-pipe ... The system cannot find the file specified.`），
   并以 `docker client diagnostic (no container started)` 明确标注客户端退出码 1。
3. **空仓库回归（`git init` 后不 commit，唯一临时目录）**：`run-repro.ps1` 退出 **1**、`INVALID`；两版
   `NOT_RUN (git archive failed)`、`exit=n/a`，run-* 目录内 0 个 `test.*.log`，`Reason` 为 `git archive failed ... fatal: not a tree object`。
4. `git diff --check` 退出 0。

未执行项：本机 Docker daemon 未运行，三种 Docker 实跑场景（PASS / INVALID / INCONCLUSIVE）本轮未复跑；
`run-invalid-env.ps1` 与 `run-inconclusive.ps1` 尚无探针/cidfile 启动证据（本轮未改），在 daemon 不可达时
仍会把客户端退出码 1 记为 `RUN`，留待后续轮次按同一方式修复。

## 第 12 轮修订记录（run-invalid-env.ps1 / run-inconclusive.ps1 逐版启动判定）

本轮只改 `run-invalid-env.ps1` 与 `run-inconclusive.ps1`（`run-repro.ps1` 第 11 轮已改，本轮未动），
沿用第 11 轮 `run-repro.ps1` 的逐版启动证据，不改变固定提交、固定测试 SHA-256、镜像摘要、容器隔离参数、
`go test -count=1 -v ./...` 与脚本退出码语义（0=PASS、1=INVALID、2=INCONCLUSIVE）：

- 两个脚本都加了 `--cidfile` 和首行探针 `DOCKER-START-PROBE-<随机 token>`（`sh -c 'echo "$0"; exec "$@"'`
  再执行原样的 `go test -count=1 -v ./...`，探针行在判定输入中剔除，原始日志不改）。
- 只有「探针行 + 有效 64 位十六进制 CID」同时成立，该版才记 `RUN` 并保留容器真实退出码；否则记
  `NOT_RUN (docker did not start a container)`，容器退出列写 `exit=n/a`，`Reason` 写入实际 Docker 连接错误，
  客户端退出码只以 `docker client diagnostic, no container started` / `badDockerClient` / `fixedDockerClient`
  行标注。逐版独立判定：一版已启动、另一版启动失败时，已启动版保留 `RUN` 与真实退出码。
- `run-inconclusive.ps1`：任一版未启动（或准备失败）时跳过判定输入过滤，不写
  `bad/test.judgment-filtered.log`，`Removal` 记为 `not performed: ...`，`Reason` 直接反映 Docker 连接故障；
  不再以「缺少目标测试块」作为主要理由。
- `run-invalid-env.ps1`：逐版评估。两版都启动且容器退出 1、无 `=== RUN` 且含 `failed to initialize build cache`
  时仍为 `RUN`/`RUN`、`exit=1`/`exit=1`、`INVALID`。

### 本轮实测（Windows，PowerShell 5.1，docker 客户端 29.6.1；本机 Docker daemon 未运行）

样例由 `testdata/checkout/generate.ps1` 从空目录新生成（退出码 0，坏版/修复版提交与测试 SHA-256 同固定值）。
下表中「Docker 实跑」指真实 docker 客户端进程启动真实容器；本机 daemon 未运行，本轮**没有** Docker 实跑。

1. **无服务（Docker 实跑客户端进程，daemon 不可达；`DOCKER_HOST=npipe:////./pipe/devcontext-missing-pipe-r12`）**：
   三个脚本均退出 **1**、`INVALID`，生成摘要；两版 `NOT_RUN (docker did not start a container)`、`exit=n/a`，
   `Reason` 含实际连接错误（`failed to connect to the docker API at npipe:////./pipe/devcontext-missing-pipe-r12 ... The system cannot find the file specified.`）；
   客户端退出码 1 仅出现在 `docker client diagnostic` / `*DockerClient` 行；`run-inconclusive.ps1` 未写过滤日志、
   `Removal: not performed`，run-* 目录内无 `*.cid`、无 `test.judgment-filtered.log`。
2. **混合启动（启动故障注入：PATH 前置一个 C# 包装 `docker.exe`，坏版不建容器且无探针/CID，修复版转交真实
   docker 客户端——真实 daemon 不可达）**：`run-invalid-env.ps1` 与 `run-inconclusive.ps1` 均退出 **1**、`INVALID`；
   坏版 `NOT_RUN`、`exit=n/a`；修复版 `NOT_RUN`（真实客户端无 daemon）、`exit=n/a`、`Reason` 为真实客户端的
   连接错误。另用包装让坏版写出探针 + 有效 cidfile + `go: failed to initialize build cache ... read-only file system`
   并以 1 退出（模拟已运行），修复版仍转交真实客户端失败：两脚本均 `badStatus: RUN`、`badExit: exit=1`、
   `fixedStatus: NOT_RUN`、`fixedExit: exit=n/a`、`INVALID`，`run-inconclusive.ps1` 不写过滤日志。
3. **只读缓存场景（日志回放，非 Docker 实跑）**：把复核证据 `docker-inconclusive` 的坏版/修复版原始输出
   （`=== RUN` 起）经包装 `docker.exe` 加探针行回放给 `run-invalid-env.ps1`（坏版 1、修复版 0）；另回放
   `go: failed to initialize build cache at /tmp/gocache: mkdir /tmp/gocache/00: read-only file system`、两版退出 1：
   均 `badStatus/fixedStatus: RUN`、`exit=1`/`exit=1`、`INVALID`、退出 **1**，`Reason` 保留具体缓存错误。
4. **空仓库回归（`git init` 后不 commit）**：三个脚本均退出 **1**、`INVALID`；两版 `NOT_RUN (git archive failed)`、
   `exit=n/a`，`Reason` 为 `git archive failed ... fatal: not a tree object`；run-* 目录内 0 个 `test.*.log` / `*.cid`。
5. **证据不足（日志回放，非 Docker 实跑）**：把复核证据 `docker-inconclusive` 的原始输出经包装 `docker.exe`
   加探针行 + 有效 cidfile 回放给 `run-inconclusive.ps1`（坏版 1、修复版 0）：退出 **2**、`INCONCLUSIVE`，
   `badStatus/fixedStatus: RUN`、`exit=1`/`exit=0`，`Removal: removed exactly 1 line (line 3 of 27)`，
   过滤后判定输入与复核证据的 `test.judgment-filtered.log` 26 行逐行一致（仅移除目标断言一行）。
6. **正常复现（日志回放，非 Docker 实跑）**：回放复核证据 `docker-repro` 的原始输出给 `run-repro.ps1`：
   退出 **0**、`PASS`，`RUN`/`RUN`、`exit=1`/`exit=0`。
7. `git diff --check` 退出 0。

未执行项：本机 Docker daemon 未运行，三种 Docker 场景（PASS / INVALID / INCONCLUSIVE）及只读缓存
`RUN`/`RUN`、`exit=1`/`exit=1` 均为日志回放或故障注入结果，**不是**真实容器实跑；待有可用 daemon 时复跑。

## 第 13 轮复跑（本地 Linux Docker daemon 实跑三场景；本轮未改脚本）

环境：Windows 宿主机，PowerShell 5.1，docker 客户端 29.6.1 连接本地 Linux Docker daemon 29.6.1；
固定镜像 `docker.io/library/golang@sha256:1699c10032ca2582ec89a24a1312d986a3f094aed3d5c1147b19880afe40e052`
已缓存。样例由 `testdata/checkout/generate.ps1` 在空的临时目录（仓库外）新生成：坏版
`9390f8f48b59d9f79f5d6cbb950dc50084ceb614`、修复版 `d26821896b401d8ad912059d9e6d8715464bcdd3`、
测试 SHA-256 `14745e05219f32697afd58f4c23e4f001a366b3f45fde745a0d8a2ffb8966e6b`。三个脚本各自使用
独立 RunRoot，均为真实 docker 客户端进程启动真实容器（本轮未使用包装 `docker.exe` 或日志回放）。

1. **正常复现（Docker 实跑，`run-repro.ps1`）**：退出 **0**、`PASS`；`badStatus: RUN`、`badExit: exit=1`，
   `fixedStatus: RUN`、`fixedExit: exit=0`；`BadFailLine` 为 `TestChargeRetriesLockContention`，
   `TargetAssert` 确认 `CHECKOUT_LOCK_CONTENTION` 与 `committed=0 attempts=1`。两版目录均有 `container.cid`
   与 `test.out.log`（首行为探针，`test.err.log` 为空）。
2. **只读缓存（Docker 实跑，`run-invalid-env.ps1`）**：退出 **1**、`INVALID`；`badStatus: RUN`、
   `badExit: exit=1; ranTests=n/a (error before any test output); container error: failed to initialize build cache at /tmp/gocache: mkdir /tmp/gocache/00: read-only file system`，
   `fixedStatus: RUN`、`fixedExit` 同上；两条 `Reason` 分别为 `bad: container reported an error: ...` 与
   `fixed: container reported an error: ...`，均保留该具体缓存错误。两版 `test.out.log` 只有探针行，
   `test.err.log` 为 `failed to initialize build cache at /tmp/gocache: mkdir /tmp/gocache/00: read-only file system`。
3. **证据不足（Docker 实跑，`run-inconclusive.ps1`）**：退出 **2**、`INCONCLUSIVE`；`badStatus: RUN`、
   `badExit: exit=1`，`fixedStatus: RUN`、`fixedExit: exit=0`；`Removal: removed exactly 1 line (line 3 of 27) from the confirmed TestChargeRetriesLockContention failure block (=== RUN at line 2, --- FAIL at line 4)`；
   原始 `bad/test.out.log` 28 行（探针 + 27 行测试输出）仍含 1 行目标断言，`bad/test.judgment-filtered.log`
   26 行（探针与目标断言行均已不在判定输入中）。与第 12 轮复核证据 `docker-inconclusive` 的
   `test.judgment-filtered.log` 逐行比较，仅 Go 包耗时一行不同（`0.005s` 对 `0.006s`），其余 25 行一致。
4. **无服务（启动故障注入：真实 docker 客户端进程，`DOCKER_HOST=npipe:////./pipe/devcontext-missing-pipe-r13`）**：
   三个脚本均退出 **1**、`INVALID` 并生成摘要；两版 `NOT_RUN (docker did not start a container)`、`exit=n/a`，
   `Reason` 含 `failed to connect to the docker API at npipe:////./pipe/devcontext-missing-pipe-r13 ... The system cannot find the file specified.`；
   客户端退出码 1 只出现在 `*DockerClient` / `docker client diagnostic (no container started)` 行；run-* 目录内无 `*.cid`；
   `run-inconclusive.ps1` 的 `Removal` 为 `not performed: ...`，未写 `test.judgment-filtered.log`。
5. **空仓库回归（`git init` 后不 commit）**：三个脚本均退出 **1**、`INVALID` 并生成摘要；两版
   `NOT_RUN (git archive failed)`、`exit=n/a`，`Reason` 为 `git archive failed ... fatal: not a tree object`；
   run-* 目录内 0 个 `test.*.log`、0 个 `*.cid`。

分类：上表第 1–3 项为**真实容器实跑（Docker 实跑）**；第 4 项为**启动故障注入**（真实 docker 客户端
指向不存在的命名管道，未启动容器）；第 5 项为准备失败回归，不涉及 Docker。第 11、12 轮中的
日志回放与包装 `docker.exe` 故障注入结果仅作历史记录保留，本轮结论以第 1–3 项实跑为准。
混合启动（一版已运行、另一版启动失败）的脚本分支本轮未在 daemon 可用时重新注入；其行为仍以第 12 轮
故障注入结果为准。
