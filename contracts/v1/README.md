# JSON v1

[请求](prepare.request.json) · [请求 Schema](prepare.request.schema.json) · [响应 Schema](prepare.response.schema.json) · [事件](event.json) · [事件 Schema](event.schema.json) · [Go 类型](../../internal/domain/protocol.go)

## 进程边界

`devcontext prepare --json` 从标准输入读取一个 UTF-8 JSON 对象。写完关闭输入。标准输出只有一个 JSON 对象，诊断只写标准错误。非法请求退出非零且没有响应正文。调用方在超时、退出失败、输出无效或超限时跳过本轮。

- 请求上限暂定 64 KiB。拒绝未声明字段、重名键、大小写别名、空值和额外对象。整数使用十进制整数字面量，最大为 2⁵³−1，`attempt` 从 1 开始，`epoch` 从 0 开始。
- `stage`、`failure_ref`、`operation`、`test` 缺失时省略。标识符按 Schema 传递，均只作查找键，禁止直接拼接路径或命令。权限、CI 终态和操作安全证明由受信来源取得。
- `off` 在宿主停止采集，`observe` 只记录预测，`suggest` 才允许建议。本地和项目权限只能进一步收紧模式。

## 交付与反馈

[空结果](prepare.response.empty.json) · [缺字段](prepare.response.json) · [条件已确认](prepare.response.apply.json)

- 原样回传 `request`、`epoch`。无受信规则集使用保留值 `ruleset: "none"`，此时 `items` 必为空数组。样例中的短摘要仅供测试。
- `items` 仅含 `caution` 或 `apply`。前者列出待核实字段，后者的 `missing` 为空数组。弃权 `abstain` 仅写内部决策。插件逐项检查 `ttl_ms` 并丢弃过期、任务已切换或版本不符的回包。
- 用 `decision_id` 关联事件，按 `(repo, source, event_id)` 幂等。事件 Schema 用于交换，不能据此信任事件。写入方核验来源、决策归属及事件权限，本机补接收时间。引擎发出提示不能证明模型已读或用户已采纳。
- `event.json` 为回执样例。当前 CLI 仅实现 `prepare --json` 的无规则集路径，反馈写入仍待接入。
