# checkout 独立验收预期（用例作者先写定）

本文件是 `testdata/checkout` 的独立验收预期。预期先于实现固定，禁止从匹配器或候选规则输出反填。
输入来自 `testdata/payment/payment_valid.json`、`testdata/payment/C48.jsonl` 与 `.devcontext/rules.json`。

## 固定测试（Go 样例）

同一套测试分别检出坏提交和修补提交，测试文件 `service/payment/charge_test.go` 内容一致。
样例模块位于 `testdata/checkout/fixture/`；坏版直接由 `service/payment/charge.go` 编译。

| 测试 | 坏提交 | 修补提交 | 断言标识 |
| --- | --- | --- | --- |
| `TestChargeRetriesLockContention`（目标） | 失败 | 通过 | `CHECKOUT_LOCK_CONTENTION` |
| `TestChargeDoesNotRetryNonRetryableError`（保护性回归） | 通过 | 通过 | `CHECKOUT_PROTECTIVE_REGRESSION` |
| `TestChargeRejectsUnsafePayment`（保护性回归） | 通过 | 通过 | `CHECKOUT_UNSAFE_PAYMENT` |
| `TestChargeRejectsInvalidRequest`（保护性回归） | 通过 | 通过 | `CHECKOUT_INPUT_BOUNDARY` |
| `TestChargeSucceedsWithoutContention`（保护性回归） | 通过 | 通过 | `CHECKOUT_PROTECTIVE_REGRESSION` |
| `ExampleCharge` | 通过 | 通过 | 示例输出 |

- 目标场景：`LockStub{Contention: 1}`，安全支付首次遇到锁竞争、第二次成功。坏提交只尝试一次，
  目标测试必须以 `CHECKOUT_LOCK_CONTENTION` 失败；修补提交恰好尝试 2 次并提交 1 次。
- 保护性回归：不可重试错误（`WriteConflict`）只尝试一次、不提交、返回 `ConflictError`。
  不安全支付（`Unsafe`，首次会碰到 `LockStub{Contention: 1}` 的锁竞争）由 `Charge` 在写库前拒绝：
  数据库调用 0 次、零提交，返回 `ErrUnsafePayment`；`ChargeWithAttempts` 复用同一校验，在只读的
  支付尝试边界（`payment.Attempts`，不写入）被拒绝时同样数据库 0 次、零提交。非法请求在尝试边界
  之前被拒绝：尝试 0 次、数据库 0 次、零提交，返回 `ErrInvalidRequest`。两版都必须通过。
- 失败标识区分：编译失败或环境错误不是验收通过；必须看到 `CHECKOUT_LOCK_CONTENTION` 断言失败。
- 验收命令必须使用完整测试名（如 `-run '^TestChargeRetriesLockContention$'`）。
  不匹配任何测试的表达式（如 `-run '^TestChargeDoesNotRetry$'`）会输出 `no tests to run` 并以退出码 0 结束，
  不能算作通过证据。

## 规则预期（独立断言）

输入快照取 `payment_valid.json` 的全部字段（`path=service/payment/charge.go`、`stage=fix_ci`、
`ci.job=integration-test`、`error.code=flaky_db_lock`、`retry_safe=true`、
`stack_tag=retry_transaction`、`db.engine=postgres`、`runtime.db_engine=postgres`）。

| 规则 | 在 `payment_valid` 上的预期 | 动作上限 | 说明 |
| --- | --- | --- | --- |
| `payment.retry` | 真（命中） | `apply` | 与 `internal/matcher/matcher_test.go` 的支付条件一致 |
| `payment.lock_timeout` | 假（不适用） | `abstain` | 词法相近，但只适用于 `unit-test` + `sqlite` |
| `payment.schema_migration` | 假（不适用） | `abstain` | 需要 `error.code=migration_drift` |
| `payment.currency_rounding` | 假（不适用） | `abstain` | 需要 `error.code=rounding_mismatch` |
| `payment.webhook_signature` | 假（不适用） | `abstain` | 需要 `error.code=webhook_signature` |

- 规则清单共 5 条，包含 `payment.retry` 与 4 条干扰项；至少一条（`payment.lock_timeout`）与支付锁重试
  词法相近但适用条件明确不同，并用独立断言验证它在目标场景不适用。
- 规则清单来自受信提交 `.devcontext/rules.json`，用现有 Go 加载器 `store.GitRuleStore.Load` 核验。
- 证据文件 `rules-evidence.md` 位于同一提交，可被加载器验证为普通文件。

## C48 反例

`testdata/payment/C48.jsonl` 不改动。在 `payment_valid` 基础上把 `runtime.db_engine` 改成 `mysql` 时，
`payment.retry` 必须被排除（假），动作上限为 `abstain`。原文件 SHA-256 保持不变。
