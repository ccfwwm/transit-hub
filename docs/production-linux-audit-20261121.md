# 生产 Linux 安全排查：2026-11-21

检查对象：当前生产机 `codemeaixyz`（206.82.2.46，主机名 ubuntu-24），北京时间约 20:46—21:00。未连接或修改旧生产机。本报告不包含密码、API Key、私钥或会话值。

本次未发现可以确认的木马、恶意定时任务或已知后门复发。没有执行查杀删除、终止业务进程、重启主机或重部署应用。该结论限定于此次实际检查，不能作为主机绝对无恶意代码或历史从未泄露凭据的证明。

## 实际检查与结果

| 检查内容 | 范围与结果 |
| --- | --- |
| 进程、隐藏组件 | 采样 581 个进程；用直接 Linux 系统调用交叉枚举 `/proc` 和重点目录，没有发现普通枚举隐藏的持久进程。瞬时 PID 数量差异来自进程创建和退出。 |
| 正在运行的程序 | 检查 52 组独立可执行文件，未命中本次已知窃密、挖矿、Orion、隧道工具或旧恶意样本哈希；未发现进程被调试附加。 |
| 内存映射与加载器 | 未发现可疑可执行映射、libsysstat 注入或 LD_PRELOAD / LD_AUDIT 恶意注入。PostgreSQL 共享内存、Nginx `/dev/zero (deleted)` 属正常数据映射，未误作木马。containerd 的 LD_LIBRARY_PATH 指向 root 所有且不可由其他用户写入的目录。 |
| 内核与 eBPF | kernel tainted=0，未发现异常 kprobe/uprobe。现有 eBPF 属 systemd / 容器设备与网络限制；另有内核 HID `hid_tail_call`，已查看指令确认是 HID 跳转表，未因名称含 hid 而删除。 |
| 文件枚举 | 枚举 438,718 个普通文件，读取 254,233 个候选文件头，检查 329 个非发行版包 ELF 文件；主要为已部署应用、Node 和 GRUB EFI 文件。未命中已知恶意样本或强特征，未因时限提前停止。 |
| 启动项与定时程序 | 核对 systemd 系统/用户启动项、生成器、cron、用户登录脚本、SSH/PAM、udev、cloud-init 等；23 个 systemd 定时器属于系统维护、证书续期或日志保留。未发现用户 crontab / at 中的恶意任务。 |
| 容器 | 检查 25 个运行容器及 1,019 个脚本；未命中本次已知恶意特征。未发现 privileged 容器或挂载宿主机 Docker socket 的容器。运行层差异对应业务数据、只读启动脚本和 Docker 注入的 init；7 处 init 文件逐一与宿主机 Docker init 哈希一致。 |
| 系统包完整性 | SSH、libc、systemd、PAM、sudo、shell、进程/网络工具等重点包校验未报告变化。全包校验仅报告 cloud-init / Nginx 配置修改，以及未安装桌面程序 Nautilus 的 AppArmor 配置缺失，详见下文。 |
| SSH 登录与授权 | 11 月 17 日起保留日志中未发现密码成功登录；当前禁止 SSH 密码和键盘交互认证。当前 root 公钥与本机保存的运维/部署公钥匹配；CI 部署 root 公钥配置了 restrict 和固定入口命令。相关入口脚本及父目录没有其他用户可写权限。 |
| 网络 | 观察到的应用 TLS 出站连接主要对应已配置上游和自有 API。154.12.46.8 的证书及 DNS 对应苍原算力管理入口；206.82.2.46 为自有站。采样中一条 TransitHub 到 172.67.211.109 的 TLS 连接未能用当前 DNS 精确归属，复查时已不存在；没有据此推定 C2，也未封禁共享 CDN 地址。 |
| 业务验证 | `subcheck.aicodeme.xyz/api/health`、`code.aicodeme.xyz/health`、`image.aicodeme.xyz/health` 均返回 200；25 个容器均 running，最终采样 RestartCount 均为 0，有健康检查的容器均为 healthy。 |

## 定时和常驻程序核对

- 系统定时任务：apt、安全更新、日志轮转、sysstat、文件系统维护、man-db、固件检查等。
- 业务定时任务：Subcheck / Nature / ZeroWall / CompAI 等域名证书续期，以及图片站日志保留脚本。
- 自定义常驻服务：CompAI 门户和隔离运行环境管理器；入口、用户、权限、服务限制与现有部署结构相符。
- 容器防火墙启动项 `migration-container-ingress`：设置 Docker 入站限制，没有下载或执行外部载荷。
- `migration-renew-tls`：核验切流标记及 ACME 路由、续期证书、校验后 reload Nginx，带失败回退。
- `gptimageweb-log-retention`：定位当前生产 API 容器，调用现有清理日志脚本；属于业务维护。
- TransitHub 的上游同步、模型监测、白名单校对和每天 04:00 Key 轮换由应用内部调度，与本会话此前授权实现的功能一致，不是独立木马 cron。

## 没有误删的异常标记

1. 扫描器标出的 14 个启动项/配置关键词命中均无已知恶意特征，主要是系统自带 ExecStartPost、SSH authorized_keys 配置和临时目录引用。
2. `/tmp/trivy/fanal/fanal.db` 出现 systemd-helper 字符串，文件为 Trivy 分析缓存数据库，不是可执行载荷，未删除。
3. 全包校验中的 `/etc/cloud/cloud.cfg`、`/etc/nginx/nginx.conf` 是配置漂移；实际内容和部署用途相符，未发现注入命令。
4. `/etc/apparmor.d/nautilus` 缺失，但 `/usr/bin/nautilus` 不存在。这是低优先级的配置完整性差异，不构成木马证据；本次没有为消除提示而安装桌面组件或重启 AppArmor。
5. 历史日志存在一个目前已不在 authorized_keys 中的公钥指纹从旧服务器地址登录过两次；当前不能用这条历史信息确定操作者。现有授权文件未发现新增未知公钥，本次未恢复该旧公钥。

## 处置与边界

本轮执行了只读调查、哈希核验和健康检查，新增的仅为 root 受限目录中的取证文件。未发现达到隔离或删除依据的恶意程序，因此没有停掉正常证书续期、日志维护、数据库或业务管理服务。

本次是在线排查，文件扫描按类型、目录和大小筛选，排除了数据库数据、容器层存储、Git/缓存及大型归档；并非全盘离线取证，也未对所有业务代码进行完整漏洞审计。进程和网络是时间窗口内的采样，不能排除其他时间运行、没有已知特征的载荷或已被撤销的历史访问。此前账号 2211 的 Key 被外部直接使用，不能仅凭本次阴性检查确定其泄露渠道。

服务器原始报告保存在 `/root/production-audit-20261121/`，目录权限 0700、报告文件 0600。主要文件：`rescan_runtime.json`、`rescan_persistence.json`、`similarity-redacted.json`、`targeted.json`、`container-audit.json`、`followup.json`、`final-check.json`。文件中保留采集时间、样本哈希、检查结果和权限信息，便于后续对比。
