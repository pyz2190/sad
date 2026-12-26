# 本地采集、审核、发布和复核

[设计基线](design-baseline.md) · [验收命令与独立断言](../experiments/maintenance.py) · [原有 CLI 用法](../README.md)

先从仓库根目录构建，再执行隔离演示。它新建临时 Git 仓库，用固定的 checkout 样例模拟受信作业输出，实际读取 Git 和工作区文件，调用生产 CLI，最后检查 SQLite。不使用用户的真实 CI、会话或授权。建议 Python 3.11 以上。

```sh
go build -trimpath -ldflags="-s -w" -o ./bin/devcontext ./cmd/devcontext
python experiments/maintenance.py ./bin/devcontext
```

## 同步与紧急停用

以下命令在被授权的目标仓库根执行。私有目录 DEVCONTEXT_HOME 放在所有受信仓库外，只允许本地操作者和受信导出流程写入。每个工作区使用独立目录。仓库内同名文件、工具输出和 Hook 参数均不能充当证明。

```sh
devcontext sync --repo checkout
devcontext pause --repo checkout
devcontext resume --repo checkout
```

受信更新流程从已审核分支取得完整提交号，更新 trust.json 中的 commit 和实际同步时间 synced_at，再执行 sync。该命令验证 Git、证据并激活，不能靠重复执行刷新旧时间。暂停跨进程、跨同步保持。恢复后仍检查撤销、当前提交和 24 小时有效期。离线设备收到撤销前仍可能看到旧规则，超过 24 小时不得自动推荐。

## 采集来源与时序

在私有目录的 context.json 使用 `{"v":1,"mode":"suggest","project_mode":"suggest","collect":true}`。启用前由受信作业写入 inbox/ci.json，独立验证程序写入 inbox/proof.json。字段定义见 [CI](../internal/providers/ci.go) 和 [证明](../internal/providers/proof.go)。示例中的时间、提交号和摘要由演示脚本实时产生。

|来源|职责和检查|
|---|---|
|CI|提供 v=1、repo、operation、test、sequence、observed_at、expires_at，以及 failure_ref、failure_revision、run、job、job_attempt、error_code、stack_tag、db_engine。完整失败提交须在本地可读，时间为 RFC 3339。|
|工作区|操作者或受信本地环境检测器传入阶段、被 Git 跟踪的相对路径和当前数据库。未确认数据库时省略 --engine。CLI 绑定当前 CI 的操作与测试，分配独立序号，15 分钟后过期。|
|证明|除共有身份、时间及序号外，提供 retry_safe 和 dependency_digest。受信验证程序在通过测试的文件版本上调用 digest，把结果与实际测试结论一起写入。摘要本身不能证明测试成功。|

```sh
devcontext collect ci --repo checkout
devcontext collect workspace --repo checkout --stage fix_ci --path service/payment/charge.go --engine postgres
devcontext digest --repo checkout --rule payment.retry --operation charge --test lock
devcontext collect proof --repo checkout --rule payment.retry
```

CI 和证明各自使用递增正整数序号。导入检查范围、时效、路径与 watch_paths 摘要，成功后原子替换本地观察。拒绝的导入不覆盖上一份有效材料。撤回请提供更高序号的 withdrawn 记录。材料过期、同序冲突、依赖变化均不能继续证明安全。首次绑定与更新来源由操作者负责，CLI 不会连接远程 CI 或自行猜测当前运行库。

## 经验审核与 Git 发布

```sh
devcontext propose --json < proposal.json
devcontext draft list --repo checkout
devcontext draft show --repo checkout --id "$draft"
devcontext draft diff --repo checkout --id "$draft"
devcontext draft edit --repo checkout --id "$draft" --digest "$digest" < edited-rule.json
devcontext draft approve --repo checkout --id "$draft" --digest "$new_digest"
devcontext draft export --repo checkout --id "$draft" --digest "$new_digest" > candidate.json
devcontext draft log --repo checkout
```

draft 取提案结果中的 Decision.draft_id，digest 取 show 返回值。只编辑 rule 对象。每次编辑重新验字段和证据，回到 pending_review，使用新摘要重审。拒绝用 reject 替换 approve。diff 返回固定提交的 before 和候选 after。log 按顺序保留动作、摘要、基准和时间。这里采用单机操作者身份，Git PR 记录发布审核人。IN-03 的模型辅助仍为可选接口，默认关闭。

导出只生成一个规则对象。将它和独立用例放入规则 PR，按 L1、必要的 L2 及人工审核发布，再更新固定提交和同步。编辑后或基准变化后，旧批准不能继续导出。未发布草稿不会被引擎加载。

## 反馈和撤销

```sh
devcontext audit summary --repo checkout
devcontext audit trace --repo checkout --decision "$decision"
devcontext audit record --repo checkout --decision "$decision" --verdict negative --evidence rules-evidence.md
devcontext audit queue --repo checkout
devcontext draft active --repo checkout
devcontext draft revoke --repo checkout --id payment.retry --digest "$rule_digest"
```

decision 取交付结果的 decision_id。trace 串联请求、任务、固定 SHA、修订、策略、预测和事件。eligible、retrieved 表示该候选通过了授权和召回，不保证匹配。observe 没有 delivered。received 表示收到，exposed 表示宿主确认可见，二者均不能推断 adopted。人工标注 positive、negative 或 adopted 需要给出受信提交中的证据路径。同键冲突隔离，回放单列，无采用证据保持 unknown。

queue 按规则摘要聚合负面结果，两个不同交付触发 Repeated 复核提示。人工核查后从 active 列表中选 State 为 active 的 RuleDigest 执行本地撤销。撤销写入持久记录，再同步相同修订会失败。团队撤销还须通过受信 Git 删除或发布新修订，其余设备同步后生效。

## 历史控制

DSH 可在 prepare --json 后附加 --history 和最多 32 个逗号分隔的已交付决策 ID。标准输出仍符合 JSON v1。标准错误的单条控制记录只含 request、epoch、invalidated。校验绑定仓库、宿主任务、尝试、操作和测试。只有已确认的失效才进入列表。普通空结果、去重、缺失证明、无效控制记录和进程异常都不能触发替换。
