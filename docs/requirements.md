# 需求追踪矩阵

[设计基线](design-baseline.md) · [验收标准](handoff.md) · [原五天分工](backlog.md)

|基线要求|优先级|代码与职责|验收和证据|跟踪|
|---|---|---|---|---|
|DC-01.1 独立引擎、CLI、Git 固定提交、本地 SQLite|P0|cmd/devcontext、internal/store|V3、V5，未授权仓库拒绝，工作树改动不发布|[#46](https://github.com/pyz2190/sad/issues/46)|
|DC-01.2 主动同步、暂停、撤销、24 小时上限|P0|internal/gate、internal/store、CLI|V3，两台设备分别计时，撤销不复活，暂停跨进程|[#46](https://github.com/pyz2190/sad/issues/46)|
|DC-01.3 经验审核与 Git 发布|P0|Value Gate、草稿队列、Git PR|V2、V3，编辑后重审，未发布不得推荐|[#48](https://github.com/pyz2190/sad/issues/48)|
|DC-01.4 受信事实与适用性|P0|Context Builder、providers、Applicability Matcher|V4、V5，来源边界、独立序号、摘要和过期|[#52](https://github.com/pyz2190/sad/issues/52)|
|DC-01.5 反馈及反例|P0|Feedback、app、宿主|V6，预测与交付分离，回放与真实分开，反例复核|[#49](https://github.com/pyz2190/sad/issues/49)|
|DC-01.6 规则回归|P0|Evaluation Engine、受信 Git 工作流|V2、V3，固定预期，边界不生答案，修复需 L2|[#26](https://github.com/pyz2190/sad/issues/26)、[#10 原件](https://github.com/pyz2190/sad/issues/10)|
|DC-02.1 明确失效和单节点替换|P0|Context Policy、DSH|V1、V4，完整请求与原始审计记录同时核对|[#47](https://github.com/pyz2190/sad/issues/47)|
|DC-02.2 压缩、重复失效、非失效负例|P0|DSH surface、降级通知|V1、V5，摘要、用户及其他插件消息不改，通知至多一次|[#47](https://github.com/pyz2190/sad/issues/47)|
|DC-02.3 宿主兼容、接入与卸载|P0|adapters/dsh、codex、claude-code|V1，真实会话、工具链、回放分级|[#50](https://github.com/pyz2190/sad/issues/50)|
|DC-01 / DC-02 性能|P0|短进程、SQLite、历史控制和压测|V7，100 规则冷热及密集候选，150 / 300 ms 门槛不变|[#51](https://github.com/pyz2190/sad/issues/51)|
|共享 HTTP、PostgreSQL、Web、组织成员；复杂摘要、跨宿主深度适配、KV Cache 优化|P1 可选|后续另行评审|不得作为放宽 P0 约束的理由|[#46](https://github.com/pyz2190/sad/issues/46)、[#47](https://github.com/pyz2190/sad/issues/47)|
