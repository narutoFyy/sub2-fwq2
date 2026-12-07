# Claude Code 分组准入

`claude_code_only` 在 Anthropic 分组入口按 Claude Code 请求特征准入和降噪。账号封禁风险由上游独立判定，请求特征校验无法提供防封保证。

- 正式 Messages 请求须通过 UA、系统提示词相似度、客户端请求头和 `metadata.user_id` 校验。通过后，会话可按分组、API Key 和客户端会话 ID 复用账号绑定。同一 API Key 的已绑定会话若随后未通过正式请求校验，网关返回 403。
- 带 Claude Code UA 的 `count_tokens` 与 `max_tokens=1` 连通性探测可以直接进入各自的辅助请求路径。它们独立选号，不读写正式请求的粘性绑定。旧 Haiku 上下文标记只标注探测来源，兼容层的 Claude Code 识别布尔值不作为分组准入凭证。
- 每个网关进程按滚动 60 秒计数。`count_tokens` 每个 API Key 最多 60 次、每位用户最多 120 次。`max_tokens=1` 每个 API Key 最多 12 次、每位用户最多 30 次。用户限额合计同一用户在该进程内各 Key 和各受限分组的请求。触及任一上限即返回 Claude 格式的 429，并附带 `Retry-After`。进程重启后计数重新开始。
- `gateway.claude_code_policy_bypass` 记录辅助请求的放行与限频结果，并标记仅 UA 识别。字段包含用户、API Key 和分组的数字 ID、可信代理链解析的客户端 IP、路由、原因及 UA 的 SHA-256。审计事件只使用这些元数据。
- 新会话未通过校验时可走配置的降级分组。`/antigravity` 强制平台入口仍执行原分组准入。

升级后，受限分组的首个完整校验请求会在新命名空间建立绑定。旧绑定按原有 TTL 到期。已占用的账号会话槽沿用原会话标识。
