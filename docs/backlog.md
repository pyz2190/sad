# DevContext Backlog

[五天里程碑](https://github.com/pyz2190/sad/milestone/1) · [可认领](https://github.com/pyz2190/sad/issues?q=is%3Aissue%20label%3Abacklog%20is%3Aopen%20label%3Astatus%3Aready%20no%3Aassignee%20sort%3Acreated-asc) · [进行中](https://github.com/pyz2190/sad/issues?q=is%3Aissue%20label%3Abacklog%20is%3Aopen%20label%3Astatus%3Ain-progress) · [已阻塞](https://github.com/pyz2190/sad/issues?q=is%3Aissue%20label%3Abacklog%20is%3Aopen%20label%3Astatus%3Ablocked%20sort%3Acreated-asc) · [已完成](https://github.com/pyz2190/sad/issues?q=is%3Aissue%20label%3Abacklog%20is%3Aclosed%20reason%3Acompleted) · [未完成的 P0](https://github.com/pyz2190/sad/issues?q=is%3Aissue%20label%3Abacklog%20is%3Aopen%20label%3Apriority%3Ap0%20sort%3Acreated-asc)

本轮包含 [24 条用户故事](https://github.com/pyz2190/sad/issues?q=is%3Aissue%20label%3Abacklog%20label%3Astory%20sort%3Acreated-asc)和 2 项工程任务。每项都有独立 Issue，写明使用场景、前置条件、Given / When / Then 验收标准和交付证据。四个分工总单用于认领和交接，里程碑只统计子任务。

## 从自己的分工开始

| 分工总单 | 本轮范围 | 第一项工作 | 实时筛选 |
| --- | --- | --- | --- |
| [1 号 · 核心引擎与协议](https://github.com/pyz2190/sad/issues/1) | [本组 6 项](https://github.com/pyz2190/sad/issues?q=is%3Aissue%20label%3Abacklog%20label%3A1%E5%8F%B7-%E6%A0%B8%E5%BF%83%E4%B8%8E%E5%8D%8F%E8%AE%AE%20sort%3Acreated-asc) | [协议联审](https://github.com/pyz2190/sad/issues/5) | [可认领](https://github.com/pyz2190/sad/issues?q=is%3Aissue%20label%3Abacklog%20is%3Aopen%20label%3A1%E5%8F%B7-%E6%A0%B8%E5%BF%83%E4%B8%8E%E5%8D%8F%E8%AE%AE%20label%3Astatus%3Aready%20no%3Aassignee%20sort%3Acreated-asc) |
| [2 号 · 存储、准入与反馈](https://github.com/pyz2190/sad/issues/2) | [本组 7 项](https://github.com/pyz2190/sad/issues?q=is%3Aissue%20label%3Abacklog%20label%3A2%E5%8F%B7-%E5%AD%98%E5%82%A8%E4%B8%8E%E5%8F%8D%E9%A6%88%20sort%3Acreated-asc) | [受信 Git](https://github.com/pyz2190/sad/issues/6)、[SQLite 并发](https://github.com/pyz2190/sad/issues/7) | [可认领](https://github.com/pyz2190/sad/issues?q=is%3Aissue%20label%3Abacklog%20is%3Aopen%20label%3A2%E5%8F%B7-%E5%AD%98%E5%82%A8%E4%B8%8E%E5%8F%8D%E9%A6%88%20label%3Astatus%3Aready%20no%3Aassignee%20sort%3Acreated-asc) |
| [3 号 · 宿主适配](https://github.com/pyz2190/sad/issues/3) | [本组 5 项](https://github.com/pyz2190/sad/issues?q=is%3Aissue%20label%3Abacklog%20label%3A3%E5%8F%B7-%E5%AE%BF%E4%B8%BB%E9%80%82%E9%85%8D%20sort%3Acreated-asc) | [真实 DSH 探针](https://github.com/pyz2190/sad/issues/8) | [可认领](https://github.com/pyz2190/sad/issues?q=is%3Aissue%20label%3Abacklog%20is%3Aopen%20label%3A3%E5%8F%B7-%E5%AE%BF%E4%B8%BB%E9%80%82%E9%85%8D%20label%3Astatus%3Aready%20no%3Aassignee%20sort%3Acreated-asc) |
| [4 号 · 评测与实验](https://github.com/pyz2190/sad/issues/4) | [本组 8 项](https://github.com/pyz2190/sad/issues?q=is%3Aissue%20label%3Abacklog%20label%3A4%E5%8F%B7-%E8%AF%84%E6%B5%8B%E4%B8%8E%E5%AE%9E%E9%AA%8C%20sort%3Acreated-asc) | [checkout 示例仓](https://github.com/pyz2190/sad/issues/9) | [可认领](https://github.com/pyz2190/sad/issues?q=is%3Aissue%20label%3Abacklog%20is%3Aopen%20label%3A4%E5%8F%B7-%E8%AF%84%E6%B5%8B%E4%B8%8E%E5%AE%9E%E9%AA%8C%20label%3Astatus%3Aready%20no%3Aassignee%20sort%3Acreated-asc) |

1. 先在分工总单认领角色，再选一项 `status:ready` 的子任务。查看 **Blocked by** 和已有 PR，确认没有人正在处理，再把自己设为 Assignee。没有权限时在子任务留言，由维护者指派。
2. 按 [协作约定](../AGENTS.md) 从最新 `main` 开分支。用 Issue 内的独立预期验收。PR 正文用单独一行 `Closes #子任务编号` 关联已完成的子任务，附上版本、复现命令、结果、脱敏证据与未执行项。
3. 交付后检查 **Blocking** 中的后续任务。整组验收完毕再关闭对应分工总单。第 4 天按 [V1～V7](handoff.md#第-4-天交叉复验) 交叉复验，第 5 天按[演示脚本](handoff.md#五分钟演示)排练。

## 开工顺序与状态

例如，支付场景的 [真实 prepare](https://github.com/pyz2190/sad/issues/13) 依赖 [受信 Git](https://github.com/pyz2190/sad/issues/6)、[四类事实归并](https://github.com/pyz2190/sad/issues/11) 和 [现场采集](https://github.com/pyz2190/sad/issues/12)。三项都通过后，1 号才能验收三次切库的输出。3 号在等待期间可用[测试进程](../adapters/fixture-cli.mjs)完成真实 DSH 探针。

- 每项选择一个 `type:*` 和一个 `priority:*`，至少一个 `area:*`。P0 覆盖核心链路和必需验收，P1 为本轮扩展，P2 为兼容性和预留接口。开发日表示计划交付时间，实际开工条件见 GitHub 依赖。
- [状态同步](../.github/workflows/backlog.yml)只管理 `backlog` 子任务的 `status:*` 标签。未分诊的 `status:triage` 由维护者核对范围、优先级和依赖后改为 `status:ready`。有未完成前置时为 `status:blocked`，取消关闭的前置仍算未完成。前置齐备后，无负责人为 `status:ready`，有负责人为 `status:in-progress`。关闭后移除状态标签。
- 外部阻塞加 `hold:external`，在 Issue 写明解除条件。例如 [原型迁移](https://github.com/pyz2190/sad/issues/10) 需拿到授权原件并校验来源后再移除此标签。指派、取消指派、关闭、重开和外部阻塞变更会触发同步。修改依赖后可在 [Actions](https://github.com/pyz2190/sad/actions/workflows/backlog.yml) 手动运行。
- 新需求使用[用户故事模板](https://github.com/pyz2190/sad/issues/new?template=story.yml)，单独确定归属、优先级和里程碑。对已有任务的补充记录在原 Issue。

## 五天交付清单

下表保留计划与验收索引。最新负责人、依赖和进度见[实时 Backlog](https://github.com/pyz2190/sad/issues?q=is%3Aissue%20label%3Abacklog%20sort%3Acreated-asc)。点击任务可查看完整验收条件。

### 第 1 天 · 确认接口与验证环境

| 交付项 | 分工 | 优先级 | 初始前置 | 需求与验收 |
| --- | --- | --- | --- | --- |
| [T-01 · 联审 JSON v1，锁定跨宿主匹配基线](https://github.com/pyz2190/sad/issues/5) | 1 号 | P0 | 可独立开始 | V1 / V4 / V5 |
| [US-01 · 只加载本机授权的 Git 规则版本](https://github.com/pyz2190/sad/issues/6) | 2 号 | P0 | 可独立开始 | EX-03 / V3 / V5 |
| [US-02 · 并发写本地记录时让宿主按时继续](https://github.com/pyz2190/sad/issues/7) | 2 号 | P0 | 可独立开始 | V1 / V6 |
| [US-03 · 在真实 DSH 中验证失败采集和模型可见性](https://github.com/pyz2190/sad/issues/8) | 3 号 | P0 | 可独立开始 | IN-01 / V1 |
| [US-04 · 从干净目录复现 checkout 支付故障](https://github.com/pyz2190/sad/issues/9) | 4 号 | P0 | 可独立开始 | EE-02 / V2 / V7 |
| [US-05 · 核验旧原型并迁移独立匹配预期](https://github.com/pyz2190/sad/issues/10) | 4 号 | P0 | 授权原件 | AP-03 / EE-01 / V4 |

### 第 2 天 · 打通支付故障的端到端流程

| 交付项 | 分工 | 优先级 | 初始前置 | 需求与验收 |
| --- | --- | --- | --- | --- |
| [US-06 · 在工作区变更和乱序事件后保留正确事实](https://github.com/pyz2190/sad/issues/11) | 1 号 | P0 | [#5](https://github.com/pyz2190/sad/issues/5) | CB-01～03 / V4 / V5 |
| [US-07 · 分别采集 CI 故障现场与当前测试环境](https://github.com/pyz2190/sad/issues/12) | 2 号 | P0 | [#5](https://github.com/pyz2190/sad/issues/5)、[#7](https://github.com/pyz2190/sad/issues/7) | CB-01～03 / V4 / V6 |
| [US-08 · 通过本地 prepare 得到有证据的支付建议](https://github.com/pyz2190/sad/issues/13) | 1 号 | P0 | [#6](https://github.com/pyz2190/sad/issues/6)、[#11](https://github.com/pyz2190/sad/issues/11)、[#12](https://github.com/pyz2190/sad/issues/12) | AP-01～03 / CP-01 / V4 / V5 |
| [US-09 · 有新失败证据时才向 DSH 注入建议](https://github.com/pyz2190/sad/issues/14) | 3 号 | P0 | [#8](https://github.com/pyz2190/sad/issues/8)、[#13](https://github.com/pyz2190/sad/issues/13) | IN-01 / CP-02 / V1 / V4 |
| [US-10 · 在 L1 审核中看见条件放宽和正文变化](https://github.com/pyz2190/sad/issues/15) | 4 号 | P0 | [#5](https://github.com/pyz2190/sad/issues/5)、[#9](https://github.com/pyz2190/sad/issues/9) | EE-01 / V2 / V3 |
| [US-11 · 用 L2 隔离复现核验修复主张](https://github.com/pyz2190/sad/issues/16) | 4 号 | P0 | [#9](https://github.com/pyz2190/sad/issues/9) | EE-02 / V2 / V3 |

### 第 3 天 · 补齐功能并封板

| 交付项 | 分工 | 优先级 | 初始前置 | 需求与验收 |
| --- | --- | --- | --- | --- |
| [US-12 · 按模式、预算和证据变化控制提示](https://github.com/pyz2190/sad/issues/17) | 1 号 | P0 | [#11](https://github.com/pyz2190/sad/issues/11) | CP-01～02 / V1 / V4 |
| [US-13 · 主动查询建议时重新核验访问权限](https://github.com/pyz2190/sad/issues/18) | 1 号 | P1 | [#13](https://github.com/pyz2190/sad/issues/13) | CP-03 / V5 |
| [US-14 · 开启语义召回时仍遵守排除条件](https://github.com/pyz2190/sad/issues/19) | 1 号 | P2 | [#13](https://github.com/pyz2190/sad/issues/13) | AP-04 / V4 / V7 |
| [US-15 · 把有证据的纠错整理成可审核草稿](https://github.com/pyz2190/sad/issues/20) | 2 号 | P0 | [#6](https://github.com/pyz2190/sad/issues/6) | IN-02 / EX-01～02 / V2 |
| [US-16 · 明确授权后用脱敏材料辅助起草](https://github.com/pyz2190/sad/issues/21) | 2 号 | P1 | [#20](https://github.com/pyz2190/sad/issues/20) | IN-03 / V2 / V5 |
| [US-17 · 撤销或离线过期后停止交付旧建议](https://github.com/pyz2190/sad/issues/22) | 2 号 | P0 | [#6](https://github.com/pyz2190/sad/issues/6)、[#7](https://github.com/pyz2190/sad/issues/7) | EX-03～04 / V3 / V5 |
| [US-18 · 去重反馈并把误推导出为脱敏反例 C48](https://github.com/pyz2190/sad/issues/23) | 2 号 | P0 | [#7](https://github.com/pyz2190/sad/issues/7)、[#13](https://github.com/pyz2190/sad/issues/13) | FB-01～02 / V6 |
| [US-19 · 通过 Codex Hook 回放同一支付故障](https://github.com/pyz2190/sad/issues/24) | 3 号 | P1 | [#5](https://github.com/pyz2190/sad/issues/5) | AD-02 / V1 / V4 |
| [US-20 · 在 Claude Code 映射中区分失败和权限拒绝](https://github.com/pyz2190/sad/issues/25) | 3 号 | P2 | [#5](https://github.com/pyz2190/sad/issues/5) | AD-03 / V1 / V4 |
| [US-21 · 用受信基准阻止候选绕过规则检查](https://github.com/pyz2190/sad/issues/26) | 4 号 | P0 | [#15](https://github.com/pyz2190/sad/issues/15)、[#16](https://github.com/pyz2190/sad/issues/16) | EE-01～03 / V2 / V3 |

### 第 4 天 · 复验故障与对照实验

| 交付项 | 分工 | 优先级 | 初始前置 | 需求与验收 |
| --- | --- | --- | --- | --- |
| [US-22 · 插件超时、异常退出或遇到诱导文本时继续任务](https://github.com/pyz2190/sad/issues/27) | 3 号 | P0 | [#14](https://github.com/pyz2190/sad/issues/14)、[#17](https://github.com/pyz2190/sad/issues/17) | IN-01 / V1 / V4 / V5 |
| [US-23 · 用配对任务比较四组方案的质量与返工成本](https://github.com/pyz2190/sad/issues/28) | 4 号 | P0 | [#9](https://github.com/pyz2190/sad/issues/9)、[#13](https://github.com/pyz2190/sad/issues/13)、[#17](https://github.com/pyz2190/sad/issues/17) | EV-01 / V7 |
| [US-24 · 量出 100 条规则下的冷启动和热启动开销](https://github.com/pyz2190/sad/issues/29) | 4 号 | P0 | [#13](https://github.com/pyz2190/sad/issues/13)、[#17](https://github.com/pyz2190/sad/issues/17) | EV-02 / V7 |

### 第 5 天 · 归档和答辩

| 交付项 | 分工 | 优先级 | 初始前置 | 需求与验收 |
| --- | --- | --- | --- | --- |
| [T-02 · 归档 V1～V7 证据并完成五分钟演示](https://github.com/pyz2190/sad/issues/30) | 4 号 | P0 | [#20](https://github.com/pyz2190/sad/issues/20)、[#22](https://github.com/pyz2190/sad/issues/22)、[#23](https://github.com/pyz2190/sad/issues/23)、[#26](https://github.com/pyz2190/sad/issues/26)、[#27](https://github.com/pyz2190/sad/issues/27)、[#28](https://github.com/pyz2190/sad/issues/28)、[#29](https://github.com/pyz2190/sad/issues/29) | EV-01～02 / V1～V7 |

[返回开发方案](../README.md#开发方案) · [协议样例](../contracts/v1/) · [交接与验收](handoff.md)
