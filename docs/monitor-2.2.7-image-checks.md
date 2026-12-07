# 2.2.7 图片检测与 New API 状态覆盖

- `gpt-image-*` 自动采用图片生成协议，Gemini 的 image / nano-banana 模型自动采用原生 `generateContent`，支持独立修改协议。
- 支持图片二进制、标准 base64、嵌套 data，以及 Gemini inlineData / inline_data。有效图片须通过解码校验；无图片、明确拒绝和网络失败结束为本次检测失败。
- 请求关联 ID 不再冒充图片任务 ID；已受理的图片任务使用图片查询路径并保持原协议、地址和任务 ID。
- 无查询 ID 的旧失败请求和超时图片任务不再无限阻塞新检测；仍在执行或有任务 ID 的正常生成继续查询，不重复提交。
- 图片 HTTP 等待延长至 8 分钟。相同 origin 的规范化重定向保留认证，跨 origin 仍移除认证。
- 新版 New API 的 recent_model 查询覆盖完整价格模型目录，解析独立的 recent_success_series 字典，不再只导入默认热门模型。
- 明确 HTTP 拒绝保留脱敏错误原因。手动检查的配置/权限错误显示检测失败，保持不作为模型故障自动停用的规则。

验证覆盖 GPT Image 后缀、Gemini 原生协议、缺少图片、安全拒绝、异常响应、旧任务清理、异步原任务恢复、默认汇总遗漏模型的补采，以及隔离 PostgreSQL 迁移的幂等和范围。
