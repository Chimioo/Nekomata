# 15 · 可观测性与安全详细设计规范

> 状态：定稿 · 包：`internal/obs/`，横切所有模块

## 1. 可观测性

### 日志（slog）
- 字段必带：`thread_id/turn_id/step/tool_call_id/device_id`（有则带）；等级 `debug/info/warn/error`。
- 默认脱敏（统一 `obs.Redact` 唯一实现，与 08 §5 同规则）：头名大小写不敏感 + `key/token/secret/passwd/auth` 子串 + PEM 块 + 高熵 token 正则 + 已知 secret 值 Aho；覆盖 `headers/query/url/body/hook stdout/stderr`；外部输入截断 2k。新增冻结正则 golden 语料 + 误杀白名单；审计为追加 JSONL（见下），Item 仅索引。
- 输出：stderr(JSON)+轮转文件（`logs/nekomata-*.log`，10MB×5）；手机端写私有目录。

### 请求检查器
- 存脱敏快照（见 08 §5），UI“查看原始请求”；统一键 `privacy.{retain_requests,ttl_days,inspect_enabled}`（修正 04/08 三异名）。
- 崩溃信息只存本地，不上传。

### usage 记账
- 每次模型调用一行（含缓存/推理/cost）；Turn 汇总 `turn_stats`；`system/usage{threadId?, range}` 分页查。

### doctor
- `nekomata doctor` 检查（每项阈值+退出码 0 ok/1 warn/2 fail + `--fix` 幂等语义）：沙箱能力、DNS/CA、Provider 连通（超时 10s）、MCP 状态、磁盘（<1GB warn,<100MB fail）、时间偏差（>5s warn,>30s fail）、目录可写；输出可复制报告（自动脱敏）。

### 指标/追踪
- 可选 OTel/Prometheus（默认关）；事件吞吐/延迟直方图；性能目标为信息性基线（未定先标 P2，测量：空 Thread/桌面 SSD，冷启<300ms/空闲<60MB/单 Thread 5k evt/s 待验证），回归>10% 报警仅基线冻结后进 CI。

## 2. 威胁模型与缓解（实现清单）

| 威胁 | 缓解（必须实现） |
|---|---|
| 远程 Core=RCE 入口 | 默认 loopback；远程需显式开+TLS+钉扎+设备密钥+最小 scope+审计+限流 |
| 配对码截获 | 一次性+5min+Core 侧确认 |
| 恶意项目配置 | Workspace Trust；远程改需 admin |
| 提示注入 | 外部包装为数据+转义；高危默认 ask；沙箱默认禁网 |
| 密钥泄露 | secret://+只写+脱敏+记忆写入扫描+Hook stdout 强制 Redact（OAuth token 扫描不可关，见 11） |
| 恶意 Skill | 脚本只经 shell，受审批+沙箱 |
| 供应链 | 锁定+govulncheck+复现构建+签名（cosign+SLSA，CI schema more-than-additive 即 fail；未知事件忽略+warn，最低 N-1 minor 前向兼容，见 16） |
| Relay 被攻陷 | E2E Noise，Relay 密钥不可见 |
| 手机丢失 | revoke+Keystore 存私钥+可选 Thread 静态加密(P2) |

## 3. 密钥与隐私

- `secret://` 全链路不落地明文；日志/检查器/导出统一脱敏器 `obs.Redact`。
- 记忆写入前 secret 扫描 + Hook；导出包默认不含密钥与 revoked 设备私钥。
