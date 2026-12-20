# gate：Value Gate 与草稿准入

`propose` 先做结构校验，再依次检查本地仓库授权、证据定位、重复项、复用价值，
最后才生成 `pending_review` 草稿。草稿只写入 `draft` 表，不写入 `rule_index`，
`GitRuleStore.Load` 也不会返回它。

## Proposal v1

```json
{
  "v": 1,
  "repo": "checkout",
  "source": {"kind": "review", "ref": "review-42"},
  "project": "checkout",
  "failure": "flaky_db_lock",
  "operation": "charge",
  "summary": "Retry only when postgres and retry_safe are verified.",
  "occurrences": 3,
  "rule": {
    "id": "payment.retry.v2",
    "owner": "payments",
    "project": "checkout",
    "kind": "correction",
    "risk": "medium",
    "revision": 4,
    "expires_at": "2030-01-01T00:00:00Z",
    "include_all": [
      {"field": "path", "op": "prefix", "values": ["service/payment/"]},
      {"field": "retry_safe", "op": "eq", "values": ["true"]}
    ],
    "include_any": [],
    "exclude_any": [],
    "no_exclusions_confirmed": true,
    "evidence": ["docs/reviews/review-42.md"],
    "watch_paths": ["service/payment/charge.go"],
    "suite": "payment_valid",
    "hint": "Verify the current database before retrying the payment lock."
  }
}
```

- `source.kind` 为 `review` 或 `failure_record`，`source.ref` 是手选记录引用。
- `rule.evidence` 必须是固定受信提交中的普通文件路径（仓库相对、规范路径）。
- 未知字段、任意层级的重复 JSON 键、非法操作符、空值、非正 `occurrences` 会被拒绝。
- 摘要、hint、条件值等文本出现脚本/命令替换/控制字符等可执行内容时拒绝。
- 输入上限 64 KiB；`app.DecodeProposal` 使用关闭字段集合的严格 JSON 解码。

## 结果去向

| Outcome | Reason 示例 | 处理 |
| --- | --- | --- |
| `draft` | `qualified` | 生成可编辑模板，`draft.status = pending_review` |
| `needs_evidence` | `missing_evidence`、`evidence_not_found` | 退回补材料，不建草稿 |
| `duplicate` | `duplicate` | `duplicate_of` 指向已有草稿的 rule id，不重复建草稿 |
| `archived` | `one_off_noise` | 只写脱敏 gate 审计行，不建草稿 |
| `rejected` | `unauthorized_repo`、`unauthorized_reference`、`illegal_operator`、`executable_content`、`invalid_rule` | 拒绝，不建草稿 |

查重键为 `sha256(project, failure, operation, summary)`（忽略大小写与多余空白），
只保存摘要与结果，不保存被拒绝/噪声项的正文。`proposal_gate` 表可用于计数与审计。

## 撤销、暂停与离线有效期

- `DeliveryGate.Sync(ctx, repoID)` 从当前 `TrustPolicy` 取固定提交，经
  `GitRuleStore.Load` 读取后调用 `Store.ActivateRules`，在一个事务内切换
  `repo_state` 与 `rule_state`。规则集中不再出现的旧修订标为 `revoked`，
  已被撤销的修订不能再次激活（`ErrRevokedRevision`）；切换失败全部回滚。
- `SetPaused(ctx, repoID, true)` 立即阻止正文，且后续同步不会清除本机暂停。
- `DeliveryGate.Check` 的优先级：`not_synced` / `paused` / `not_current` /
  `not_active` / `revoked` 都返回 `blocked`（无正文、无预览）；
  距上次受信同步严格超过 24 小时返回 `preview_only/stale_sync`
  （`AllowText=false`、`AllowPreview=true`）；恰好 24 小时仍允许交付。
- 离线期间无法得知远端撤销；已知撤销需要下一次受信同步，超过 24 小时后本地
  旧规则自动降为只预览。工作树私改、旧 `rule_index` 与损坏缓存均不能绕过活动
  状态检查。
- 演示逻辑时钟必须显式设置 `DEVCONTEXT_DEMO=1` 和
  `DEVCONTEXT_DEMO_NOW=<RFC3339>`，再调用 `ClockFromEnv()` 或
  `NewDeliveryGateFromEnv`。`GitRuleStore` 的信任检查从不读取这两个变量；
 它们只影响交付新鲜度，不能把未授权提交变成受信提交。

## 可选模型辅助起草

- `app.AssistDraft` 默认 `Drafter == nil`，不调用模型；只有同时提供 drafter 和
  显式 `Authorize: true` 才调用。`Authorize: false`（包括授权撤回）与
  `Drafter == nil` 路径都不会发起调用。
- `BuildModelInput` 只发送白名单字段：project / failure / operation / summary、
  rule id / kind / risk / suite / hint / conditions / no_exclusions_confirmed。
  owner、source ref、evidence、watch paths、repo id 与 fingerprint 不发送。
  自由文本中的邮箱、URL、IPv4、用户目录、Bearer / 密码 / token 键值对及长 token
  会先替换为占位符，并折叠空白、截断到 512 个字符。
- 模型输出只能包含 `hint`、`include_all`、`include_any`、`exclude_any`；
  `DecodeSuggestion` 关闭字段集合，`authorized`、`verified`、`status` 等字段会被拒绝。
  `ApplySuggestion` 只替换 hint 与条件组，保留负责人、证据、suite、watch paths、
  revision、expiry、排除确认等字段并重新校验操作符与可执行内容。
- 模型失败或建议非法时返回原因 `model_failed` / `invalid_suggestion`，原草稿保持
  `pending_review` 且仍可编辑；成功时也仍为 `pending_review`，不会自动批准或进入
  正式 `rule_index`。只有 pending_review 草稿允许调用模型。
