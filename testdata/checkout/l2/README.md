# testdata/checkout/l2 · US-11（#16）L2 隔离复现

本目录交付 DevContext #16（US-11）的 L2 隔离复现。当前包含**正常复现**脚本
`run-repro.ps1`：复用 `testdata/checkout/generate.ps1`（#9 固定）从空目录生成的
独立样例仓库，核对坏版 `9390f8f48b59d9f79f5d6cbb950dc50084ceb614` 与修补版
`d26821896b401d8ad912059d9e6d8715464bcdd3` 中的固定测试 SHA-256（两份都通过才启动
Docker），然后各用**一个一次性 Docker 容器**运行同一套固定测试
`go test -count=1 -v ./...`，按 `testdata/checkout/expected.md` 判定。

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

## 复跑命令（PowerShell）

```powershell
# 0. 前提：本机已有指定摘要的 linux/amd64 镜像（--pull=never 不联网拉取）
docker image inspect docker.io/library/golang@sha256:1699c10032ca2582ec89a24a1312d986a3f094aed3d5c1147b19880afe40e052

# 1. 从空目录生成样例仓库（generate.ps1 仅接受空目标目录）
$sample = Join-Path $env:TEMP 'checkout-sample'
Remove-Item -LiteralPath $sample -Recurse -Force -ErrorAction SilentlyContinue
New-Item -ItemType Directory -Path $sample -Force | Out-Null
powershell -NoProfile -ExecutionPolicy Bypass -File testdata/checkout/generate.ps1 -Target $sample
# 期望输出：BadCommit 9390f8f…、FixedCommit d268218…、TestSha256 14745e05…

# 2. L2 正常复现（两个提交各进一个一次性容器；每次运行新建唯一 run-* 子目录，不删除已有内容）
powershell -NoProfile -ExecutionPolicy Bypass -File testdata/checkout/l2/run-repro.ps1 -SampleRepo $sample
# 期望退出码 0，Verdict: PASS；日志与 summary.txt 在 %TEMP%\checkout-l2-run\run-*\{bad,fixed}\

# 3. 清理（由人工执行；脚本自身从不删除 RunRoot 内容）
Remove-Item -LiteralPath $sample -Recurse -Force
Remove-Item -LiteralPath (Join-Path $env:TEMP 'checkout-l2-run') -Recurse -Force -ErrorAction SilentlyContinue
```

提交与镜像不可覆盖：`run-repro.ps1` 不再接受 `-BadSha`/`-FixedSha`/`-Image`/`-TestSha256`
参数，四个值固定为 #9 的 `9390f8f…`、`d268218…`、测试 SHA `14745e05…` 与摘要
`1699c10…e052`；只有 `-SampleRepo` 与 `-RunRoot` 可指定。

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

## 未执行项（后续轮次）

- 环境损坏场景（记录 `INVALID`）与证据不足场景（记录 `INCONCLUSIVE`）的独立脚本与实跑。
- `internal/evaluation/` 下的 Go 验收测试。
