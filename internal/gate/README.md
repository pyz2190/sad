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
