# 上游监控接口适配 2.2.4

本次读取实际生产上游列表，共 23 个（含 x.ailzd.com）。只读接口调查、真实响应对照与解析测试；没有发起生成调用，主动检测保持关闭。

新接入：

- New API `/api/perf-metrics/summary?hours=24`、`/api/perf-metrics?model=...&hours=24`：逐模型及逐分组成功率、延迟、吞吐、小时序列。有限并发 4，详情缓存 5 分钟，详情补全预算 8 秒，汇总不会等待全部慢请求。绿 ≥90%、黄 ≥70%、红 <70%，与已核实页面一致；调用统计保持参考作用。
- New API `/api/channel-monitors`：检查 enabled/ready，展开 routes，读取 available/degraded/unavailable、压缩时间桶和 pace。媒体按精确型号映射，文本保留线路参考，不把线路复制成全部模型正常。
- New API `/api/user/channel-monitor/status`：读取服务组件、当日时间线和可用率。精确匹配分组，或者确有同名模型时按模型映射。
- sub2api `/api/v1/marketplace/models`：读取号池 availability/recent_results，保留最近 60 次真实请求以及 TTFT/降级/未知结果。只形成号池参考，不给目录下所有模型复制状态。

显示修复：上游确实只检测一个模型时，窗口只显示一个。Key 可调用目录不再充当检测结果列表。已有标准 V1/V2/Kuma、手动映射、主动单模型开关保留。

调查结果：

| 上游 | 已核实入口与结果 |
|---|---|
| img.yunfei.best | 模型性能汇总 65 个，详情有分组独立统计和小时序列 |
| direct-api.cangyuansuanli.cn | 47 类服务、176 条路由；性能汇总 36 个模型 |
| x.ailzd.com | 模型广场号池请求历史，25 个号池当前有记录 |
| us.prorisehub.com | 模型性能汇总 104 个，Kuma 27 项 |
| qiuqiutoken.net | 模型性能汇总 77 个，Kuma 18 项 |
| unikeyx.com | 模型性能汇总 19 个，Kuma 4 项 |
| ai.zyyun.xyz | 模型性能汇总约 102 个 |
| foxrouter.org | 模型性能汇总 76 个 |
| shumai.online | 模型性能汇总约 11 个 |
| abaiapi.xyz | 模型性能汇总 17 个 |
| api.jinkundong.store | 模型性能汇总 37 个 |
| www.v6k.top | 模型性能汇总 26 个 |
| suanliai.top | 模型性能汇总约 163 个 |
| www.pomoai.ai | 用户状态接口返回 96 个服务组件 |
| apikl.ai | V1 32 项；GPT-Pro【主推】列表和详情均只有 gpt-6.1-sol 一个检测模型 |
| sub.anzhiyu.com | V1 12 项 |
| dklapi.com | V1 2 项 |
| ai.glorycode.best | V2 调用统计约 313 项 |
| mdkj.lol | V2 调用统计约 349 项 |
| sub2.congmingai.com | V2 调用统计 100 项 |
| vip.gptstore.club | V1 空结果，V2 403，模型广场接口 404 |
| ai-pixel.online | V1 空结果，V2/模型广场接口 404 |
| direct-vapi.chuangxiangai.asia | V1/V2 403，模型广场接口 404 |

数量是查询时的报告数量，调用统计会随时间窗口变化；不同入口不能直接相加作为模型数。没有读到可靠结果的上游保持未知，不主动付费兜底。

测试：后端全量测试；隔离 PostgreSQL 回归；增加针对新协议的精确分组差异、模型/线路隔离、时间线解压、enabled/ready、无时间信息、百分比色阶、只读方法及特殊字符模型编码测试。前端类型检查与生产构建通过。

发布：生产 subcheck.aicodeme.xyz，版本 2.2.4。构建、源码、回滚备份位于服务器 /opt/transit-hub/releases/20261120-status-protocols。
