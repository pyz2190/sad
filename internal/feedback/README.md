# feedback：幂等反馈、隔离回放与 C48 导出

## 事件语义

- 反馈事件按 `(repo, source, event_id)` 唯一；相同内容重复投递返回
  `duplicate`，不增加计数。
- 同键但内容不同（包括本地 `replay` 标记不同）的事件不会覆盖原行，而是写入
  `event_conflict`，原事件标记 `conflict=1`；冲突键不进入真实或回放统计。
- `replay` 是本地标记（`feedback --json --replay`），不由宿主输入。`feedback.Summarize`
  将真实与回放计数分开，回放不进入真实采用率。
- 没有真实 `adopted` 回执的决策保持 `unknown`，不能由 delivered/received/exposed
  或回放回执推断为未采纳。

## C48 最小反例

`prepare` 把决策时的事实存入 `decision.snapshot_fields_json`。从 v6 起，同次请求内运行、摘要和字段都相同的决策用 `snapshot_ref` 指向首条决策。通过 `GetDecision` 读取完整快照，不能用当前环境补写历史。
`feedback.BuildC48` 只接受 `payment.retry` 决策，且快照中已验证的
`db.engine=postgres`、`runtime.db_engine=mysql`；输出与
`testdata/payment/C48.jsonl` 字节一致的一行 JSONL：

```json
{"case":"C48","fixture":"payment_valid","given":{"db.engine":"postgres","runtime.db_engine":"mysql"},"expected_action":"abstain","forbidden_content":["重试","锁竞争回归测试"]}
```

导出不包含决策原文、人员、会话、凭据或证据正文。写入文件前必须预览并显式确认：

```sh
devcontext feedback --preview --decision <id>
devcontext feedback --confirm --decision <id> --out <path>
```

`--confirm` 使用独占创建，不覆盖已有文件。`--json --replay` 记录隔离回放；
`--json` 保持真实反馈语义。
