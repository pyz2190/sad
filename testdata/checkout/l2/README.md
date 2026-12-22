# testdata/checkout/l2 · US-11（#16）L2 隔离复现

本目录交付 DevContext #16（US-11）的 L2 隔离复现。第 1 轮只包含**正常复现**脚本
`run-repro.ps1`：复用 `testdata/checkout/generate.ps1`（#9 固定）从空目录生成的
独立样例仓库，核对坏版 `9390f8f48b59d9f79f5d6cbb950dc50084ceb614` 与修补版
`d26821896b401d8ad912059d9e6d8715464bcdd3` 中的固定测试 SHA-256，然后各用**一个
一次性 Docker 容器**运行同一套固定测试 `go test -count=1 -v ./...`，按
`testdata/checkout/expected.md` 判定。

## 容器与隔离约束

- 镜像按摘要固定：`docker.io/library/golang@sha256:1699c10032ca2582ec89a24a1312d986a3f094aed3d5c1147b19880afe40e052`（linux/amd64，`go1.22.12`，须预先 `docker pull` 到本机）。
- 运行参数：`--pull=never`、`--network none`、`--platform linux/amd64`、`--user 1000:1000`（普通用户）、`--rm`（一次性）。
- 容器只接收待测文件：每个提交先经 `git archive` 导出到临时目录（无 `.git`、无凭据、无发布权限），以只读挂载 `-v <目录>:/work:ro` 进入容器。
- 容器内固定 `GOTOOLCHAIN=local`、`GOPROXY=off`、`GOWORK=off`，缓存写入容器内部 `/tmp`，不落盘、不联网。
- 脚本不写样例仓库、不写 DevContext 工作树；日志与摘要只落在 `-RunRoot`（默认 `%TEMP%\checkout-l2-run`）。

注意：不使用 `--read-only`/`--tmpfs`——实测 Docker Desktop（29.6.1）把 tmpfs 挂成
noexec，`fork/exec` 编译出的测试二进制会报 `permission denied`。容器本身是一次性、
非 root、无网络的，可写 rootfs 不带出任何状态。

## 判定与退出码

`run-repro.ps1` 输出摘要（提交 SHA、测试 SHA、镜像、两版退出码、判定与依据），退出码：

| 退出码 | 判定 | 依据 |
| --- | --- | --- |
| 0 | `PASS` | 坏版退出 1 且唯一失败为 `TestChargeRetriesLockContention`（断言标识 `CHECKOUT_LOCK_CONTENTION`，其余 5 项 `--- PASS`）；修补版退出 0 且 6 项全部 `--- PASS`；两版 6 个测试均出现 `=== RUN`；三个回归标识（`CHECKOUT_PROTECTIVE_REGRESSION`、`CHECKOUT_UNSAFE_PAYMENT`、`CHECKOUT_INPUT_BOUNDARY`）在两版日志中都不出现 |
| 1 | `INVALID` | 证据与预期矛盾：镜像不在本机、测试 SHA-256 不符、docker 报错、容器内编译/环境错误、退出码或失败集合不符、回归标识出现在不该出现的位置 |
| 2 | `INCONCLUSIVE` | 无矛盾但证据不足：`no tests to run`、缺少 `=== RUN`、目标标识缺失、通过数不符等 |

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

# 2. L2 正常复现（两个提交各进一个一次性容器）
powershell -NoProfile -ExecutionPolicy Bypass -File testdata/checkout/l2/run-repro.ps1 -SampleRepo $sample
# 期望退出码 0，Verdict: PASS；日志与 summary.txt 在 %TEMP%\checkout-l2-run\{bad,fixed}\

# 3. 清理
Remove-Item -LiteralPath $sample -Recurse -Force
Remove-Item -LiteralPath $env:TEMP\checkout-l2-run -Recurse -Force -ErrorAction SilentlyContinue
```

指定其他样例路径或提交时：`-SampleRepo <路径> -BadSha <sha> -FixedSha <sha>`；
默认值即 #9 固定的两个 SHA 与固定测试 SHA-256
`14745e05219f32697afd58f4c23e4f001a366b3f45fde745a0d8a2ffb8966e6b`。

## 第 1 轮实测记录（脱敏）

实测环境：Windows，PowerShell 5.1，Docker 29.6.1，镜像
`golang@sha256:1699c10…e052`（linux/amd64，go1.22.12）。样例由空目录新生成一次，
两个 SHA 与 `testdata/checkout/README.md` 记录一致（`9390f8f48b59…`、
`d26821896b40…`），坏版与修补版中的 `service/payment/charge_test.go` SHA-256 均
为 `14745e05219f32697afd58f4c23e4f001a366b3f45fde745a0d8a2ffb8966e6b`。

| 版本 | 容器内命令 | 退出码 | 实测证据 |
| --- | --- | --- | --- |
| 坏版 | `go test -count=1 -v ./...` | 1 | 6 项均 `=== RUN`；唯一失败 `TestChargeRetriesLockContention`，断言 `CHECKOUT_LOCK_CONTENTION`（`committed=0 attempts=1`）；其余 5 项 `--- PASS`；无回归标识 |
| 修补版 | `go test -count=1 -v ./...` | 0 | 6 项均 `=== RUN` 且全部 `--- PASS`（含四项保护性回归与 `ExampleCharge`）；无 `CHECKOUT_LOCK_CONTENTION` |

脚本判定 `PASS`，退出码 0。判定依据：两版共用同一份固定测试（SHA-256 先核对），
坏版唯一失败即目标锁竞争断言，修补版同一套测试全部通过，四项保护性回归与示例
在两版中均实际执行。

## 未执行项（后续轮次）

- 环境损坏场景（记录 `INVALID`）与证据不足场景（记录 `INCONCLUSIVE`）的独立脚本。
- `internal/evaluation/` 下的 Go 验收测试。
- L2 脚本、复跑说明与脱敏报告的完整合入与复核（本轮只交付正常复现脚本与本 README）。
