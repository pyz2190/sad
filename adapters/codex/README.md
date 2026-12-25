# Codex PostToolUse

基于 [Codex Hooks](https://developers.openai.com/codex/hooks/) 的 Bash 事件实现。对照本机 CLI 0.135.0，覆盖事件回放和实际 Hook 子进程。尚未向真实 Codex 会话注册插件或验证模型可见性。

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
