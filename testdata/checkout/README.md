# testdata/checkout · US-04 checkout 示例仓

本目录固定 `checkout` 支付故障的独立验收材料：预期、最小坏版 Go 样例、固定测试与一键生成脚本
`generate.ps1`（从空目录生成独立 Git 仓库并输出坏/修补两个完整提交 SHA）。

## 目录

| 路径 | 说明 |
| --- | --- |
| `expected.md` | 用例作者先写定的独立验收预期（测试结果、规则真值、C48） |
| `generate.ps1` | 一键生成脚本：仅接受空目标目录，生成独立 Git 仓库并输出两个完整 SHA |
| `rules-evidence.md` | 脱敏规则证据，规则 `evidence` 引用 |
| `fixture/expected.md` | 预期副本，随样例进入生成的 Git 仓库 |
| `fixture/go.mod` | 示例模块 `github.com/example/checkout`（Go 1.22） |
| `fixture/.devcontext/rules.json` | v1 规则清单：`payment.retry` + 4 条干扰项 |
| `fixture/internal/payment/charge.go` | 支付领域类型、`Validate`、只读尝试边界 `Attempts` 与确定性锁竞争替身 `LockStub` |
| `fixture/service/payment/charge.go` | 当前检出的坏提交实现（与 `variants/charge_bad.go.txt` 逐字节一致）：只尝试一次，不重试锁竞争；`Charge` 与 `ChargeWithAttempts` 共用 `checkAttempt`，写库前拒绝不安全操作并返回 `ErrUnsafePayment` |
| `fixture/service/payment/charge_test.go` | 固定测试（目标 + 保护性回归 + 示例），两版内容一致 |
| `fixture/variants/charge_bad.go.txt` | 坏提交实现副本（与 `service/payment/charge.go` 相同） |
| `fixture/variants/charge_fixed.go.txt` | 修补提交实现：只对 `payment.ErrRetryable` 重试 |

`.go.txt` 后缀避免坏版与修补版同时编译；切换版本时把选中的一份复制为
`fixture/service/payment/charge.go`。样例模块始终由 `charge.go` 直接编译。

## 本地复跑（坏版 / 修补版）

坏版验收必须用**完整测试名**逐个运行，每次都要看到 `=== RUN   <完整名称>` 和对应的退出码。
不匹配任何现有测试的表达式（例如把回归测试名写成不存在的 `^TestChargeDoesNotRetry$`）只会输出
`testing: warning: no tests to run` 并退出 0，不能当作通过证据。

坏版预期证据（`testdata/checkout/fixture`，坏版 `service/payment/charge.go`）：

| 命令 | 预期 `=== RUN` | 退出码 | 依据 |
| --- | --- | --- | --- |
| `go test -count=1 -v -run '^TestChargeRetriesLockContention$' ./...` | 有 | 1 | 仅因 `CHECKOUT_LOCK_CONTENTION` 断言失败（`attempts=1 committed=0`） |
| `go test -count=1 -v -run '^TestChargeDoesNotRetryNonRetryableError$' ./...` | 有 | 0 | 保护性回归实际执行并通过 |
| `go test -count=1 -v -run '^TestChargeRejectsUnsafePayment$' ./...` | 有 | 0 | 不安全支付由 `Charge` 在写库前拒绝（`ErrUnsafePayment`、数据库 0 次、零提交），实际执行并通过 |

在 `testdata/checkout/fixture` 下运行。PowerShell：

```powershell
cd testdata/checkout/fixture
# 坏版（当前 service/payment/charge.go 即坏版）
go vet ./...
go test -count=1 -v -run '^TestChargeRetriesLockContention$' ./...   # 失败：CHECKOUT_LOCK_CONTENTION
go test -count=1 -v -run '^TestChargeDoesNotRetryNonRetryableError$' ./...  # 退出码 0
go test -count=1 -v -run '^TestChargeRejectsUnsafePayment$' ./...   # 退出码 0（Charge 在写库前拒绝不安全支付）
go test -count=1 ./...                                              # 退出码 1（仅目标测试失败）
# 修补版
Copy-Item variants/charge_fixed.go.txt service/payment/charge.go -Force
go vet ./...
go test -count=1 -v -run '^TestChargeRetriesLockContention$' ./...   # 退出码 0
go test -count=1 -v -run '^TestChargeDoesNotRetryNonRetryableError$' ./...  # 退出码 0
go test -count=1 -v -run '^TestChargeRejectsUnsafePayment$' ./...   # 退出码 0
go test -count=1 ./...                                              # 退出码 0
# 恢复坏版
Copy-Item variants/charge_bad.go.txt service/payment/charge.go -Force
```

### 正式验收日志（坏版三项，同一份日志逐项记录 `=== RUN` 与退出码）

以下命令在 `testdata/checkout/fixture` 下把三项分别写入同一份日志文件并逐项追加真实退出码；
每一项都独立执行，首项失败不会中断后两项：

```powershell
cd testdata/checkout/fixture
$log = Join-Path $env:TEMP 'checkout-bad.log'
Remove-Item -LiteralPath $log -ErrorAction SilentlyContinue
foreach ($name in 'TestChargeRetriesLockContention','TestChargeDoesNotRetryNonRetryableError','TestChargeRejectsUnsafePayment') {
  Add-Content -LiteralPath $log -Value "### $name" -Encoding utf8
  go test -count=1 -v -run "^${name}$" ./... 2>&1 | Out-File -LiteralPath $log -Append -Encoding utf8
  Add-Content -LiteralPath $log -Value ("### exit=" + $LASTEXITCODE) -Encoding utf8
}
Get-Content -LiteralPath $log -Encoding utf8
```

日志中必须逐项出现 `=== RUN   <完整测试名>` 与 `### exit=<退出码>`：
`TestChargeRetriesLockContention` 退出码 1 且唯一失败原因是 `CHECKOUT_LOCK_CONTENTION`；
`TestChargeDoesNotRetryNonRetryableError` 与 `TestChargeRejectsUnsafePayment` 各自出现 `--- PASS` 且退出码 0。
若日志出现 `no tests to run`，说明 `-run` 表达式没有匹配到测试，退出码 0 不算通过证据。

bash：

```bash
cd testdata/checkout/fixture
go test -count=1 -v -run '^TestChargeRetriesLockContention$' ./...           # 坏版：CHECKOUT_LOCK_CONTENTION
go test -count=1 -v -run '^TestChargeDoesNotRetryNonRetryableError$' ./...   # 坏版：退出码 0
cp variants/charge_fixed.go.txt service/payment/charge.go
go test -count=1 ./...                                                       # 修补版：全部通过
cp variants/charge_bad.go.txt service/payment/charge.go
```

预期结果：

- 坏版：`TestChargeRetriesLockContention` 以 `CHECKOUT_LOCK_CONTENTION` 断言失败（唯一失败）；
  `TestChargeDoesNotRetryNonRetryableError`、`TestChargeRejectsUnsafePayment`、
  `TestChargeRejectsInvalidRequest`、`TestChargeSucceedsWithoutContention`、`ExampleCharge` 通过。
  坏版 `Charge` 与 `ChargeWithAttempts` 共用 `checkAttempt`：不安全请求（`Unsafe`）在写库前直接返回
  `ErrUnsafePayment`，数据库 0 次、零提交，即使首次会碰到锁竞争也不会重试或写入；
  安全请求不重试的缺陷保留在 `Charge` 中。
- 修补版：目标测试与保护性回归全部通过。

## 第 14 轮验收记录：两版完整套件（临时副本）

在同一轮内把 `testdata/checkout/fixture` 复制到工作树内两个独立临时副本（`bad/` 与 `fixed/`），
`fixed/service/payment/charge.go` 换为 `variants/charge_fixed.go.txt`，随后确认两副本的
`service/payment/charge_test.go` SHA-256 一致（`14745E05219F32697AFD58F4C23E4F001A366B3F45FDE745A0D8A2FFB8966E6B`）。
实测环境：Windows，`go version go1.27.4 windows/amd64`，`git version 2.50.1.windows.1`。

| 版本 | 命令（副本目录下） | 真实退出码 | 结果 |
| --- | --- | --- | --- |
| 坏版 | `go test -count=1 ./...` | 1 | 唯一失败 `TestChargeRetriesLockContention`，断言标识 `CHECKOUT_LOCK_CONTENTION`（`attempts=1 committed=0`）；其余 4 个测试与 `ExampleCharge` 通过 |
| 坏版 | `go test -count=1 -v ./...` | 1 | 6 项均出现 `=== RUN`：1 个 `--- FAIL`、5 个 `--- PASS` |
| 修补版 | `go test -count=1 ./...` | 0 | `ok github.com/example/checkout/service/payment` |
| 修补版 | `go test -count=1 -v ./...` | 0 | 6 项均出现 `=== RUN` 且全部 `--- PASS` |

结论：坏版仅触发指定锁竞争断言，无编译或环境错误；修补版目标测试与保护性回归（不可重试错误、
不安全支付、非法请求、无竞争成功）全部通过。本轮未改动固定测试与支付实现。

## 一键生成（空目录）

`generate.ps1` 仅接受空目标目录（不存在则创建），复制 `fixture/`（排除 `variants/`）并统一为 LF 换行，
写入固定提交身份与时间（`DevContext Checkout Fixture <checkout-fixture@example.invalid>`，
`2026-01-01T00:00:00Z`），依次提交坏版与修补版，然后核对两个提交中的
`service/payment/charge_test.go` 与 `.devcontext/rules.json` 字节一致、工作树无 CR、无未提交改动，
最后输出两个完整 SHA。脚本不修改 DevContext 主仓或分支。

脚本的每个 Git 子进程都走同一隔离环境：清除继承的 `GIT_DIR`、`GIT_WORK_TREE`、`GIT_INDEX_FILE`
等 `GIT_*` 变量，禁用用户/系统 Git 配置（`GIT_CONFIG_NOSYSTEM=1`、`GIT_CONFIG_GLOBAL`/`GIT_CONFIG_SYSTEM`
指向空设备、`GIT_CONFIG_COUNT=0`），`init` 固定 `--object-format=sha1`，并以
`-c core.hooksPath=<目标>/.git/devcontext-no-hooks -c init.templateDir= -c core.fsmonitor=false`
等参数禁用外部模板、钩子与签名，因此不会写入目标目录之外，用户配置（`init.defaultBranch`、
`core.hooksPath`、`core.autocrlf`、`commit.gpgsign` 等）也不改变生成的 SHA。

调用者的 `GIT_AUTHOR_NAME`/`GIT_AUTHOR_EMAIL`/`GIT_AUTHOR_DATE`/`GIT_COMMITTER_NAME`/
`GIT_COMMITTER_EMAIL`/`GIT_COMMITTER_DATE` 六个变量不会被读取、覆盖或删除：固定身份与时间只写入
`commit` 子进程的 `ProcessStartInfo.EnvironmentVariables`，调用者进程的环境在脚本前后保持原样。
实测：在当前 PowerShell 中预设这六个变量为其他值，并设置 `GIT_DIR`/`GIT_WORK_TREE`/`GIT_INDEX_FILE`/
`GIT_CONFIG_COUNT` 指向诱饵目录后直接运行脚本，调用者六个变量逐项原样保留，诱饵目录 0 项写入，
两个 SHA 仍为下列值；两个提交的作者/提交者与日期均为固定值。

```powershell
# 在仓库根目录执行；目标目录必须为空（或不存在）
New-Item -ItemType Directory -Path checkout-sample -Force | Out-Null
powershell -NoProfile -ExecutionPolicy Bypass -File testdata/checkout/generate.ps1 -Target checkout-sample
# 输出示例：
#   BadCommit   : be9e8a97a89f9da62bfd4a64d6efbd4379622ab6
#   FixedCommit : a01dfd72fd73c360f577d7761e4328f3e1167926
#   TestSha256  : 14745e05219f32697afd58f4c23e4f001a366b3f45fde745a0d8a2ffb8966e6b
#   RulesSha256 : a56c8f072a4e6af06dc80eb3d9bf33e9b93a14ebfc4cf5f70dd69afed65d23f3
```

上述两个 SHA 为 `2026-12-22` 实测环境（Windows，`go version go1.27.4 windows/amd64`，
`git version 2.50.1.windows.1`，PowerShell 5.1）从两个独立空目录各生成一次得到的相同值；
两次生成的坏版与修补版提交之间 `git diff --name-only` 都只输出 `service/payment/charge.go`，
测试、规则及其余文件完全一致。

## 按 SHA 检出并运行同一套示例测试

```powershell
$bad   = 'be9e8a97a89f9da62bfd4a64d6efbd4379622ab6'
$fixed = 'a01dfd72fd73c360f577d7761e4328f3e1167926'

# 坏提交：完整套件退出 1，唯一失败 TestChargeRetriesLockContention（CHECKOUT_LOCK_CONTENTION）
git -C checkout-sample checkout $bad
Push-Location checkout-sample
go test -count=1 ./...; "bad suite exit=$LASTEXITCODE"
Pop-Location

# 修补提交：目标测试与保护性回归全部通过，退出 0
git -C checkout-sample checkout $fixed
Push-Location checkout-sample
go test -count=1 -v ./...; "fixed suite exit=$LASTEXITCODE"
Pop-Location
```

## 读取规则

```powershell
git -C checkout-sample show "${fixed}:.devcontext/rules.json"
# 或在修补提交工作树中：Get-Content checkout-sample/.devcontext/rules.json
# 现有 Go 加载器核验：go test -count=1 -v ./internal/evaluation/
```

## 清理

```powershell
Remove-Item -LiteralPath checkout-sample -Recurse -Force
```

## 规则清单核验

`internal/evaluation/checkout_expectations_test.go` 把样例复制进临时 Git 仓库、固定提交写入
本地信任配置，再用 `store.GitRuleStore.Load` 读取 `.devcontext/rules.json`，并断言
`expected.md` 中的规则真值与 C48。运行：

```powershell
go test -count=1 -v ./internal/evaluation/
```

其中 `TestCheckoutGeneratedCommitsAcceptance` 不复制样例，而是直接从两个独立空目录各运行一次
`generate.ps1`（`genA`、`genB`），核对两次输出的 SHA、`service/payment/charge_test.go` 与
`.devcontext/rules.json` 的 blob 一致，并用 `git diff --name-only <bad> <fixed>` 断言每个
生成仓库的两个提交差异恰为 `service/payment/charge.go`，然后分别按坏版、修补版 SHA 检出并运行同一套
`go test -count=1 -v ./...`（坏版退出 1 且仅 `CHECKOUT_LOCK_CONTENTION`，修补版退出 0），
最后用 `store.GitRuleStore.Load` 加载这两个实际生成的提交（四个提交共 `rules@be9e8a9`、
`rules@a01dfd7`），逐条断言规则清单与独立真值表，并在 `unit-test` + `sqlite` 场景下确认
`payment.lock_timeout` 适用、在目标场景不适用。该测试约 35 秒，包含两次 `generate.ps1`
与编译测试二进制替身。加载器的 git 子进程通过一个仅对子进程添加
`DEVCONTEXT_GIT_LAUNCHER=1` 的 Go 包装程序启动替身，不修改测试进程自身的环境变量，
也不依赖 Git 安装目录中的 `env`。现有测试另建的单提交仓库（`TestCheckoutRuleManifest`
等）不能替代这项验收。

`TestCheckoutRuleManifest`、`TestCheckoutRuleExpectations`、`TestCheckoutC48Abstains` 的加载阶段同样
经 `newCheckoutStore` 读取规则：加载器子进程会清除继承的 `GIT_*` 变量，调用者的 `GIT_DIR` 不会把加载器
重定向到其他仓库。实测：预设 `GIT_DIR`/`GIT_WORK_TREE` 指向不存在目录后运行整个
`go test -count=1 -v ./internal/evaluation/`，四项测试全部 `--- PASS`（约 49 秒）。

## 脱敏与限制

- 样例只含虚构账号 `acct-demo-001`、占位 DSN `stub://checkout-test` 与公开规则文本。
- `testdata/payment/C48.jsonl` 原文件不改（SHA-256 在测试中固定）。
- 本目录不包含 L1、L2 或受信 CI；这些由后续 Issue 交付。
