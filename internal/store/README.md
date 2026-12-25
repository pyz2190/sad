# store：SQLite 与受信 Git 规则

本包负责 2 号的本地持久化与规则读取边界。

## SQLite

- `Open(ctx, path)` 为每个连接设置 `journal_mode=WAL`、`foreign_keys=1`、
  `busy_timeout(50)`；写事务使用 immediate 锁。
- `Migrate(ctx)` 用 `PRAGMA user_version` 管理迁移，在写事务内复核版本，
  重复执行或并发启动都是幂等的。
- 表：`run`、`decision`、`fact_head`、`event`、`rule_index`，以及迁移 v2/v3
  增加的 `draft`、`proposal_gate`、`repo_state`、`rule_state`。
- 写锁等待超过 50 ms 时返回 `ErrBusy`，事务回滚并调用脱敏诊断回调
  （只含 operation / table / code / waited_ms）。调用方应跳过本轮，下一次请求再试。
- `IngestFactHead` 额外处理同序号异值冲突、撤回与过期保留，`ListFactHeads` 可按
  run 读取全部事实头（供 `internal/providers` 采集使用）。
- `PutFactHead` 只接受更大的 `sequence`；`InsertEvent` 按
  `(repo, source, event_id)` 幂等；`ReplaceRuleIndex` 在一个事务内替换一个
  repo / commit / parser version 的全部规则行。
- `IngestFeedbackEvent` 在幂等键之外保存 payload digest、回放标记和同键异值冲突；
  冲突事件写入 `event_conflict`，不覆盖原事件。`DecisionRecord.SnapshotFields`
  保存 C48 导出所需的已验证快照字段。

## 本机信任配置

信任配置必须放在所有被授权仓库之外。示例：

```json
{
  "v": 1,
  "repositories": [
    {
      "repo_id": "checkout",
      "root": "D:/work/checkout",
      "branch": "main",
      "commit": "0123456789abcdef0123456789abcdef01234567",
      "synced_at": "2026-12-20T03:00:00Z"
    }
  ]
}
```

- `commit` 必须是完整的 40/64 位提交号，且必须可从 `branch` 对应的本地分支到达。
  未合并分支上的提交、缩写提交、缺少字段、重复 `repo_id`、未知字段都会被拒绝。
- `root` 必须是被授权仓库的顶层目录（符号链接会先规范化）。配置若位于任一被授权仓库内，
  `LoadTrustPolicy` 直接报错。
- `LoadTrustPolicy(path)` 返回 `TrustPolicy`；`policy.Ref("checkout")` 可取得
  `domain.TrustedRef`，交给 `GitRuleStore.Load(ctx, ref)`。

## 受信规则清单

`GitRuleStore.Load` 只读取 `TrustedRef.Commit` 对应的 Git 对象树，不读工作树，
也不读当前检出分支。规则清单位于仓库内固定路径 `.devcontext/rules.json`，
且必须是普通文件（模式 100644/100755）。清单版本为 `v: 1`：

```json
{
  "v": 1,
  "rules": [
    {
      "id": "payment.retry",
      "owner": "payments",
      "project": "checkout",
      "kind": "correction",
      "risk": "medium",
      "revision": 3,
      "expires_at": "2030-01-01T00:00:00Z",
      "include_all": [
        {"field": "path", "op": "prefix", "values": ["service/payment/"]},
        {"field": "stage", "op": "in", "values": ["fix_ci", "debug"]},
        {"field": "retry_safe", "op": "eq", "values": ["true"]}
      ],
      "include_any": [
        {"field": "stack_tag", "op": "eq", "values": ["retry_transaction"]}
      ],
      "exclude_any": [
        {"field": "runtime.db_engine", "op": "neq", "values": ["postgres"]}
      ],
      "no_exclusions_confirmed": false,
      "evidence": ["review-41"],
      "watch_paths": ["service/payment/charge.go"],
      "suite": "payment_valid",
      "hint": "请核实当前集成测试的数据库引擎。"
    }
  ]
}
```

- 仅允许 `eq`、`neq`、`prefix`、`in`；除 `in` 外必须恰有一个值。
- `watch_paths` 是仓库相对路径。`..`、绝对路径、盘符路径、反斜杠、控制字符会被拒绝；
  指向符号链接或子模块（gitlink）的引用也会被拒绝。文件在受信提交中不存在时保留为未知，
  不编造值。
- 每个 `rule.digest` 由解析后的规则内容计算（`sha256:` 前缀），
  `ruleset.digest` 由按 id 排序的规则摘要计算。修改 `hint` 或任何条件都会改变摘要。
- `RuleParserVersion` 标识解析与摘要算法；改变它会让旧 `rule_index` 自然失效。

## 规则索引

每次读取都用一次 `git rev-parse` 核实工作树根目录并将受信分支解析到提交。
当分支正好指向固定提交时，该提交已通过类型和可达性检查。分支前进后，
仍要另行验证固定提交的类型，并用 `git merge-base --is-ancestor` 检查它与已解析分支提交的关系。

`GitRuleStore` 可传入 `WithRuleCache(sqliteStore)`。命中时先验证每个
`rule_digest`、`ruleset_digest` 和 `rule_json`；任一项损坏就丢弃该缓存，
重新从受信提交读取并原子替换。缓存键包含 repo、commit 和 parser version；
信任配置改指新提交后，旧提交的缓存不能作为新版本返回，旧 ref 也会被本机策略拒绝。
