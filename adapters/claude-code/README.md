# Claude Code 事件映射

参考 [Claude Code Hooks](https://code.claude.com/docs/en/hooks)，对照本机 CLI 2.1.205。已测试脱敏事件、实际 Hook 子进程和[隔离实机会话](../dsh/README.md#codex-和-claude-code-实机会话)。通过临时配置注册 PostToolUseFailure，Bash 读取不存在的样例文件后，下一次模型请求中出现 payment.retry。未改个人配置，未调用在线模型。

先按 [共用构建步骤](../dsh/README.md) 准备构建和外部配置。[注册示例](hooks.example.json) 只订阅 Bash 的 PostToolUseFailure。使用前将 node、脚本和配置改成受信绝对路径。

```sh
node /opt/devcontext/adapters/claude-code/hook.mjs /var/local/devcontext/adapter.json < event.json
```

[事件集](events.json) 的每个对象单独传入，并将 cwd 设为配置中的绝对工作目录。在 `adapters/dsh` 运行 `npm test` 可自动回放。

| 事件 | 处理方式 |
| --- | --- |
| PostToolUseFailure，is_interrupt 为 false，error 命中标记 | 调用本地 prepare，仅将通过校验的响应放入 additionalContext |
| PostToolUse | 已执行成功，不构造失败 |
| PermissionDenied、取消、未授权 | 忽略，不修改权限 |
| 缺少失败信息、会话、cwd 或中断标识 | 保守跳过 |

仅支持能明确标识上述字段的版本。不会从模型描述、工具输入或错误正文推断数据库和验证结果。相同会话 ID 在不同宿主得到不同的 task。没有证据时不会记录模型可见。
