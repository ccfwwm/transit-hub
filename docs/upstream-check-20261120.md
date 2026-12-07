# 2026-11-20 全上游检测结果

检测范围：22 个上游的只读状态接口、79 条已绑定渠道的现有模型配置；另外对 3 个未绑定站点发起临时 Key 预检。采用真实模型调用或精确有效的上游结果复用。余额不足仍遵循原有阈值，人工停用不因检测改变。

79 条绑定本轮结果：正常 48，明确失败 4，待确认 16，余额不足跳过 11。后台任务完成 79/79 表示检查处理结束，不代表模型全部正常。

| 上游 | 正常 | 失败 | 待确认 | 余额跳过 | 上游报告项 | 备注 |
|---|---:|---:|---:|---:|---:|---|
| https://us.prorisehub.com | 0 | 0 | 0 | 5 | 27 |  |
| https://sub.anzhiyu.com | 7 | 0 | 1 | 0 | 12 |  |
| https://qiuqiutoken.net | 0 | 0 | 0 | 0 | 18 | 未绑定：gpt-6.1-sol 预检通过，临时 Key 已删除 |
| https://shumai.online | 0 | 0 | 2 | 0 | 0 |  |
| https://unikeyx.com | 0 | 0 | 0 | 0 | 4 | 未绑定：gpt-6.1-sol 预检通过，临时 Key 已删除 |
| https://img.yunfei.best | 1 | 2 | 5 | 0 | 0 |  |
| https://sub2.congmingai.com | 3 | 0 | 0 | 0 | 100 |  |
| https://ai-pixel.online | 0 | 0 | 0 | 2 | 0 |  |
| https://api.jinkundong.store | 3 | 0 | 0 | 0 | 0 |  |
| https://ai.zyyun.xyz | 0 | 0 | 0 | 0 | 0 | 未绑定：Key 管理接口 401，无法预检 |
| https://mdkj.lol | 5 | 1 | 2 | 0 | 348 |  |
| https://www.pomoai.ai | 2 | 0 | 1 | 0 | 0 |  |
| https://abaiapi.xyz | 2 | 0 | 0 | 0 | 0 |  |
| https://apikl.ai | 12 | 1 | 1 | 0 | 32 | GPT-Codex 官 Key 上游报告失败；图片预检 HTTP 403 |
| https://dklapi.com | 0 | 0 | 0 | 4 | 2 |  |
| https://vip.gptstore.club | 3 | 0 | 1 | 0 | 0 |  |
| https://www.v6k.top | 1 | 0 | 0 | 0 | 0 |  |
| https://ai.glorycode.best | 3 | 0 | 0 | 0 | 315 |  |
| https://suanliai.top | 0 | 0 | 1 | 0 | 0 |  |
| https://foxrouter.org | 0 | 0 | 1 | 0 | 0 |  |
| https://direct-vapi.chuangxiangai.asia | 6 | 0 | 0 | 0 | 0 |  |
| https://direct-api.cangyuansuanli.cn | 0 | 0 | 1 | 0 | 0 |  |

上游报告项包含基础设施和渠道参考，不能全部等同于模型可用。V2 隐藏计数仍展示为参考；没有公开模型状态不等于模型故障。

## 需要处理的具体问题

- apikl.ai：12 条绑定正常；GPT-Codex（官 Key）配置的 gpt-6.1-sol 命中上游故障报告；GPT-Image-2 生图请求 HTTP 403。
- img.yunfei.best：部分图片专用分组配置为文本 gpt-5.6-sol，返回无可用渠道；一个绑定 Key 返回 401。视频／音频组目前继承图片检测配置，受理结果未知，不能据此判定视频／音频模型损坏。
- mdkj.lol：两个绑定报告 Key 所属分组已删除；一个 GPT-Pro 分组返回 502。
- sub.anzhiyu.com：一条官 Key 绑定报告专属分组不再允许当前用户使用。
- www.pomoai.ai：一个绑定 Key 返回 401。
- direct-api.cangyuansuanli.cn：图片模型走文本检测接口，被上游以 400 拒绝，需要改为图片检测配置。
- shumai.online、部分 img.yunfei.best 图片任务：提交受理不明确或此前已超时，继续保留原任务，不盲目重发。
- foxrouter.org、suanliai.top：图片请求 HTTP 403。
- ai.zyyun.xyz：网页基础信息可同步，但 Key 管理接口返回 401；尚未取得可用 Key 进行真实模型调用。

## 本轮修正与验证

- 各模型状态条保留上游时间线、成功率、延迟；吞吐缺失显示未提供。
- 已绑定分组回填和保存验证通过，保存测试保留原来的两项绑定不变。
- 异步等待仅消费原生成中的模型，不因规则停检卡住，也不重复执行已经完成的文本调用。
- 临时预检 Key 改为 20 字符短名称，兼容限制较严的 New API；未知创建结果仍先查询，旧任务保留原名称恢复。
- PostgreSQL 真实集成回归、Go 测试、静态检查及前端类型检查／构建通过；生产浏览器验证状态同步、各组状态条、详情和保存分组。
