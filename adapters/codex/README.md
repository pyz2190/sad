# Codex PostToolUse

基于 [Codex Hooks](https://developers.openai.com/codex/hooks/) 的 Bash 事件实现。Windows 上已使用独立安装的 Codex CLI 0.135.0 临时注册并检查完整模型请求。[复现与脱敏记录](../dsh/README.md#codex-和-claude-code-实机会话)。

**版本限制**　这个安装版本直接运行失败的 PowerShell 读取命令后，下一次请求未出现建议。再读取带有故障标记的 CI 摘要，后续请求才出现 payment.retry。实际 Hook 的 tool_response 可以只有字符串。无法从它证明退出码，授权、故障身份和当前事实仍要由 CLI 核验。下面的非零退出样例证明事件映射行为，不能保证宿主会发出该事件。

先按 [共用构建步骤](../dsh/README.md) 编译 `dist/hook.js`。把 [示例配置](../dsh/config.example.json) 复制到受信目录并修改路径。使用 [示例注册片段](hooks.example.json) 时将 node、脚本和配置替换成受信绝对路径。仅注册 PostToolUse。

```sh
node /opt/devcontext/adapters/codex/hook.mjs /var/local/devcontext/adapter.json < event.json
```

[脱敏事件](events.json) 中的每个对象是一次标准输入。回放时补上与配置 root 一致的绝对 cwd。运行 `npm test` 会逐条回放，真实 CLI 模式还会通过 stdin 调用上述入口。

| 输入 | 结果 |
| --- | --- |
| Bash 非零退出并命中标记 | 请求 prepare，故障标记本身不能证明 CI 身份 |
| 只有字符串输出 | 命中标记时仅作线索，明确的零退出跳过 |
| 缺少会话、裁剪后丢失标记、其他工具、路径不同 | 输出空对象 |
| 未配置 failureRef | 省略 failure_ref，真实 CLI 无法核验时静默 |
| 过期、错代次、非零 CLI 退出、错误响应 | 输出空对象 |

请求只包含 v1 查找键，task 由宿主名和会话 ID 散列得到。回包只能产生 `hookSpecificOutput.additionalContext`。没有自动审批、阻止执行或模型曝光回执。
