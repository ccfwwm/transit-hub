# 外部接口核验记录

核验日期：2026-11-20。本文仅记录已读取的源代码与只读生产接口；第三方返回结果可能随版本、权限和配置变化。

| 结论 | 核验来源 | 判定 |
|---|---|---|
| 原版提供经营分析、用户活跃、大户等功能；并发同步可逐站反馈 | deviseo/transit-hub `016f14e0fd2c1404133f832aca93930ba8fe585d`：README_CN.md、upstream/service.go | VALID |
| sub2api V1 公开登录用户监控列表和模型状态，带时间线；额外模型可能缺少独立时间 | Wei-Shaw/sub2api `2af3f1e15c98c893a89255a037f551046883b8c0`：routes/user.go、channel_monitor_user_handler.go | VALID |
| sub2api V2 是按分组/模型的调用健康统计，受权限和功能开关控制 | 同提交：channel_monitor_v2_handler.go、frontend/src/api/channelMonitorV2.ts | VALID |
| New API Uptime Kuma 返回的名称可能是服务器或基础设施，并非模型 | QuantumNous/new-api `3a407cc9b064fe79a4ffac4146b2690c465dc929`：controller/uptime_kuma.go；现有站点只读返回结果 | VALID |
| New API 渠道测试是主动调用；渠道状态、test_time/response_time 不能证明所有配置模型可用 | 同提交：router/channel-router.go、controller/channel-test.go、model/channel.go | VALID |
| sub2api Key 使用 ip_whitelist，New API Token 使用 allow_ips，New API 更新需保留其他字段 | sub2api api_key_handler.go；New API model/token.go、controller/token.go | VALID |
| 公开 sub2api 有异步图片和视频路径；本机生产魔改版另有音频、通用任务、按幂等键恢复接口 | 公开 routes/gateway.go；用户生产修订 `4bfa7cdfd427b78aa0a267768914c58868c5fdc9` 的 routes/gateway.go、media_handler.go、media_capabilities_handler.go | VALID |
| apikl 有 32 个监控项、dklapi 有 2 个；自有站 V2 可读 | 使用现有生产会话的只读请求；候选部署再次确认 | VALID（时间点结果） |

参考链接：

- https://github.com/deviseo/transit-hub/tree/016f14e0fd2c1404133f832aca93930ba8fe585d
- https://github.com/Wei-Shaw/sub2api/tree/2af3f1e15c98c893a89255a037f551046883b8c0
- https://github.com/QuantumNous/new-api/tree/3a407cc9b064fe79a4ffac4146b2690c465dc929

本期没有整体合并原版，也没有升级用户的 sub2api 或 New API 服务。
