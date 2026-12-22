# checkout 示例：脱敏规则证据

本文件是 `.devcontext/rules.json` 中各规则 `evidence` 引用的公开脱敏材料。
它只记录可公开的复现步骤与观察，不含个人状态、原始日志、凭据或会话。

## 复现步骤

1. 在 DevContext 仓库根目录运行 `testdata/checkout/generate.ps1`，将 `-Target` 指向空目录。脚本生成独立的 `checkout` Git 仓库，并输出坏提交和修补提交的 SHA。
2. 在坏提交上运行 `go test -count=1 ./...`：`TestChargeRetriesLockContention`
   以 `CHECKOUT_LOCK_CONTENTION` 失败，保护性回归通过。
3. 在修补提交上运行同一命令：目标测试与保护性回归全部通过。
4. 规则清单放在仓库内 `.devcontext/rules.json`，由受信 Git 加载器按固定提交读取。

## 观察

- 坏提交在第一次锁竞争后直接返回错误，没有重试事务。
- 修补提交只对 `payment.ErrRetryable` 重试。不可重试的写入错误在第一次数据库调用后返回，不写入记录。
- 两个提交的 `Charge` 都在调用数据库前拒绝不安全请求，返回 `ErrUnsafePayment`。数据库调用和写入均为 0 次。
- 历史 CI 样例的 `db.engine` 为 `postgres`。当前测试库不同则弃权，见 `testdata/payment/C48.jsonl`。

## 规则用途

- `payment.retry`：`flaky_db_lock` 的集成测试事务重试建议，与 `testdata/payment/payment_valid.json` 对齐。
- `payment.lock_timeout`：词法相近但只适用于 `unit-test` + `sqlite`，在目标场景不适用。
- `payment.schema_migration`、`payment.currency_rounding`、`payment.webhook_signature`：干扰项，各自适用条件不同。
