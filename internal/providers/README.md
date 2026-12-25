# providers：Git / 工作区 / CI / 验证证明采集

本包只采集白名单字段，不把宿主输入、原始日志或任意文件内容变成事实。

| Provider | 输出字段（Class / Stream） | 输入 |
| --- | --- | --- |
| `GitProvider` | `project`（Project / `git`） | 本机 `TrustPolicy` + `GitRuleStore`；要求 `Scope.BaseRevision` 等于授权固定提交并通过信任锚校验 |
| `CIProvider` | `ci.job`、`db.engine`、`error.code`、`stack_tag`（Failure / `ci`） | `CIProvider.File` 指向已同步 CI 材料；`db.engine` 只来自这里 |
| `WorkspaceProvider` | `runtime.db_engine`（Workspace / `runtime`）、`path`、`stage`（Workspace / `workspace`） | 默认 `<root>/.devcontext/workspace.json`，也可显式 `File` |
| `ProofProvider` | `retry_safe`（Verification / `proof`） | 默认 `<root>/.devcontext/proof.json`；`WatchPaths` 必须来自受信规则 |

所有文件读取都限制 64 KiB、拒绝符号链接/非普通文件、未知字段、重复键和尾随数据。
CI、工作区、证明都带有 `repo / operation / test`，只有与传入 Scope 相符时才生效。
缺失的可选字段不生成事实；显式 `"withdrawn": true` 会为该来源输出撤回事实。

## CI 材料示例

```json
{
  "v": 1,
  "repo": "checkout",
  "failure_ref": "ci-run7-job3-a2",
  "failure_revision": "failure-rev",
  "run": "ci-run-7",
  "job": "integration-test",
  "job_attempt": "2",
  "operation": "charge",
  "test": "lock",
  "error_code": "flaky_db_lock",
  "stack_tag": "retry_transaction",
  "db_engine": "postgres",
  "sequence": 5,
  "observed_at": "2026-12-20T03:00:00Z",
  "expires_at": "2026-12-20T04:00:00Z"
}
```

## 工作区观察示例

```json
{
  "v": 1,
  "repo": "checkout",
  "operation": "charge",
  "test": "lock",
  "runtime_db_engine": "postgres",
  "path": "service/payment/charge.go",
  "stage": "fix_ci",
  "sequence": 6,
  "observed_at": "2026-12-20T03:00:00Z",
  "expires_at": "2026-12-20T04:00:00Z"
}
```

把 `runtime_db_engine` 改成 `mysql` 只影响当前工作区事实，历史 `db.engine` 仍是
`postgres`。`path` 必须是仓库相对的规范路径，否则该字段被跳过。

## 验证证明示例

```json
{
  "v": 1,
  "repo": "checkout",
  "operation": "charge",
  "test": "lock",
  "retry_safe": true,
  "dependency_digest": "<DependencyDigest 输出>",
  "sequence": 7,
  "observed_at": "2026-12-20T03:00:00Z",
  "expires_at": "2026-12-20T04:00:00Z"
}
```

`DependencyDigest(root, operation, test, watch_paths)` 与核心引擎的摘要算法一致：
排序后的依赖路径、每个文件的实际 SHA-256、操作与测试一起哈希。文件内容变化、
路径缺失或摘要不符时，证明会降为撤回/未知，不能继续当作 `retry_safe=true`。

## 采集与持久化

```go
collector := &providers.Collector{
    Store: db,
    Git: &providers.GitProvider{Policy: policy, Rules: rules},
    CI: &providers.CIProvider{File: ciFile},
    Workspace: &providers.WorkspaceProvider{Root: repoRoot},
    Proof: &providers.ProofProvider{
        Root: repoRoot, File: proofFile,
        WatchPaths: rule.WatchPaths,
    },
}
collection, err := collector.Collect(ctx, runID, baseScope)
// collection.Scope 已填入 CI 的 FailureRevision/RunID/JobID/JobAttempt，
// collection.Facts 是从 SQLite fact_head 读回并处理冲突后的持久事实。
```

`baseScope` 需要 RepoID、TaskID、AttemptID、BaseRevision、WorkingRevision、
OperationID、TestID。`Collector.Collect` 会创建/更新 `run` 行，再用
`Store.IngestFactHead` 为每条事实开一个短 immediate 事务：更大序号生效，较小序号
保持 stale，同序号不同内容标记 conflict 且不覆盖旧值；更高序号可清除冲突。
`withdrawn` 和 `expires_at` 也按字段/来源流持久化。`Collector.Load` 会把冲突头
映射成空 Value，使快照构建器保持未知。旧序号由新进程再次提交也不会复活旧值。
`runID` 应与作用域绑定：base revision、故障尝试或操作/测试变化时使用新的 runID，
原 run 的历史事实和任务记录仍然保留。
