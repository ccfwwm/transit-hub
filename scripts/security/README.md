# 本次安全事件的上游 Key 轮换工具

`rotate_upstream_keys.py` 是本次事件使用的一次性运维脚本，已经在监控服务器执行。它不增加定时任务，不需要重新构建 TransitHub。代码中的数据库容器、证据目录和目标站点为本次现场配置；其他环境需先核对后再使用。

流程为：创建上游新 Key → 替换 sub2api 原账号的 `credentials.api_key` → 同步已有监控绑定 → 从 sub2api 数据库独立核验 → 撤销上游旧 Key。它不删除 sub2api 账号、不提交分组变更；更新时保留现有非敏感凭证配置，并检查账号策略。

在监控服务器运行（需要 root 及现有合法上游会话）：

```sh
python3 /root/incident-response-20261115-usvc/emergency-20261116/rotate_upstream_keys.py
python3 /root/incident-response-20261115-usvc/emergency-20261116/rotate_upstream_keys.py --replace
# 必须先完成独立目标数据库验证并生成 target-verification.json
python3 /root/incident-response-20261115-usvc/emergency-20261116/rotate_upstream_keys.py --revoke
```

无参数只检查接口与映射。`--replace` 和 `--revoke` 会改变生产凭证，不应为查看进度而重跑。已有 `rotation-*.json` 检查点阻止重复创建；若停在 `created` 等中间状态，需要按检查点核对并恢复，不能删除检查点后盲目重试。403、404、429、找不到旧 Key、有限配额/有效期等情况应人工处理。

远端目录应保持 `0700`，检查点为 `0600`。检查点含完整新旧 Key，仅留在远端受限证据目录，不应提交、下载到公开报告或直接打印。脚本摘要使用指纹和 ID，拒绝 HTTP 重定向。此次临时管理 API Key 文件在操作结束后已删除；原管理员凭证仍需另行轮换。

本次独立验证与补充匹配脚本保留于 `sub2api/output/security-20261115/`，操作结果见其中的 `EMERGENCY_REMEDIATION_RESULT_ZH.md`。再次使用需刷新目标快照、认证会话和验证凭据，不能沿用本次验证回执。

2026-11-16 复查补充：mdkj 的实际登录及调用地址为 `https://mdkj.lol`，`https://vip.mdkj.lol` 实测返回 Cloudflare 403。监控站点、会话及 8 个原 sub2api 账号的 BaseURL 已按用户要求纠正，分组等策略保留；其中 6 个完成 Key 轮换，2 个因原上游分组不可用未重建。连同云飞、紫云各 2 个，累计完成 82 个账号，剩余 40 个。部分站点的模型列表存在分组权限拒绝或空列表，凭证轮换成功不等于收费调用已验证。新对照表为 `UPSTREAM_KEY_ROTATION_COMPARISON_RECHECK_20261116.csv`，旧文件保留。

安全行为验证：

```sh
python -m unittest discover -s scripts/security -p test_rotate_upstream_keys.py -v
```
