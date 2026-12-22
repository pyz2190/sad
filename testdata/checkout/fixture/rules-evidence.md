# checkout 示例：脱敏规则证据

本文件是 `.devcontext/rules.json` 中各规则 `evidence` 引用的公开脱敏材料。
它只记录可公开的复现步骤与观察，不含个人状态、原始日志、凭据或会话。

## 复现步骤

1. 用 `testdata/checkout/fixture/` 生成独立 checkout Git 仓库（生成脚本由后续 Issue 交付）。
2. 在坏提交上运行 `go test -count=1 ./...`：`TestChargeRetriesLockContention`
   以 `CHECKOUT_LOCK_CONTENTION` 失败，保护性回归通过。
3. 在修补提交上运行同一命令：目标测试与保护性回归全部通过。
4. 规则清单放在仓库内 `.devcontext/rules.json`，由受信 Git 加载器按固定提交读取。

## 观察

- 坏提交在第一次锁竞争后直接返回错误，没有重试事务。
- 修补提交只对 `payment.ErrRetryable` 重试，对不可重试错误和不安全支付只尝试一次。
- 不安全支付在只读的支付尝试边界被拒绝，不进入数据库、不写入。
- 历史 CI 的 `db.engine` 固定为 `postgres`；当前测试库不同时应弃权（见 `testdata/payment/C48.jsonl`）。

## 规则用途

- `payment.retry`：`flaky_db_lock` 的集成测试事务重试建议，与 `testdata/payment/payment_valid.json` 对齐。
- `payment.lock_timeout`：词法相近但只适用于 `unit-test` + `sqlite`，在目标场景不适用。
- `payment.schema_migration`、`payment.currency_rounding`、`payment.webhook_signature`：干扰项，各自适用条件不同。
