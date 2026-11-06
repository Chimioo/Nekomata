# 14 · Gateway / Transport / Executor / Relay 详细设计规范

> 状态：定稿（M2 网关骨架，M4 远程，M5 手机，M6 Relay，M7 远执行）· 包：`internal/gateway/`, `internal/transport/`, `internal/exec/`

## 1. Gateway 组成

- 监听器：`inproc(内存管道) | uds | stdio | loopback TCP | TCP+TLS(WS)`，可多开，默认仅本机。配置 `server{listen, uds_path, tls{cert,key}, relay{url, id}}`。
- 认证：本机靠传输身份（文件权限/进程关系）；远程靠设备密钥挑战-应答（Ed25519 sign nonce）。
- 授权 scope：`observe | chat | admin | exec-proxy`（完整矩阵以 01 §4 为准，本节引用不另立；`observe: thread/list|read|search|attach|detach, config/read|schema, system/info|doctor|usage, executor/list, skill/list|read, hook/list, mcp/list|status`；`chat` +turn/approval/fs/blob/memory读写；`admin` +config写/provider/mcp/hook/skill/device/批量；`exec-proxy` 仅 `executor/*`）。越权 → `scope` 错误 + 审计。`device/pair` 与 `mcp/oauthCallback` 为 none 豁免（单次码+速率限制，见 01）。
- 审计：每调用记 `{device, method, threadId?, ok, latency}`；admin 必记详情；认证失败退避 + 限流（令牌桶 60/min/IP + 帧 16MB 上限 + 连接数 32）。

### scope 矩阵（节选，完整进 golden）
- observe 可：thread/list|read|search|attach, config/read|schema, system/info, executor/list。
- chat 另可：turn/*, approval/respond, fs/*, blob/*, memory 读写（非批量）, skill/read。
- admin 另可：config/write(global/project), provider/*, mcp/*(写), hook/test, skill/enable, device/*, memory 批量清空。
- exec-proxy 另可：`executor/*` 子集（见 §5）。

## 2. 配对流程（精确步骤）

1. Core `nekomata pair`（或 UI“添加设备”）生成 `{core_id, certFP, noise_pub(X25519), addrs[], relay?, one_time_secret(32B), expires:5min, singleUse}` + QR（`noise_pub` 供内层 Noise IK 使用；若缺失则降级 Noise XX 多一 RTT；禁止复用 ed25519 不经转换直接当 X25519 用，见 §4）。
2. 新设备扫码→连接→`device/pair{code:one_time_secret, device_id, name, pubkey}`（与 01 §4 同字段）。
3. Core 在 `devices` 登记 + **需 Core 侧或已有 admin 设备确认**（`approval/request{kind:pair, thread_id nullable}` 或 `device/confirm`，`scope=admin` 先于广播校验；`elicit` 持久化 `elicitations` 表，见 01/03）。
4. 后续：`authenticate{deviceId, nonce, sig}`；TLS 自签 + 指纹钉扎（首次已得 FP，不符拒绝）。
5. 一次码重放/过期/FP 不符一律拒绝 + 审计；`device/revoke` 立即断开 + 拉黑。

## 3. Transport 接口（UI 只依赖此）

```go
type Transport interface {
  SendFrame(payload []byte) error // 单 NMP 帧语义
  RecvFrame() ([]byte, error)
  Close() error
  Kind() string // inproc|uds|stdio|ws|relay
} // 同帧同语义（stdio/UDS 行定界+max_frame+UTF8，WS TextMessage）；一致性为 canonical JSON sha256 一致，非 wire 字节一致（见 01 §10/17）。
```

- inproc：内存 chan（Embedded/测试）；uds：文件 socket（Sidecar）；stdio：子进程管道；ws：`coder/websocket` + TLS；relay：出站 WS 到中继（见 §4）。
- 背压/心跳/重放由 NMP 层 `gateway/session_queue` 实现（`control 64 + data 256`，control 永不丢，见 01 §7），transport 只做收发 + `CloseNotify`。

## 4. 发现与 Relay

| 方式 | 说明 |
|---|---|
| mDNS `_nekomata._tcp` | 同 Wi-Fi 发现（grandcat/zeroconf） |
| 手动 host:port / QR | 通用 |
| Tailscale/WG/CF Tunnel | 当普通地址用，零开发 |
| 自建 Relay `nekomata relay` | Core 与 UI 皆出站连 Relay，按 `core_id` 转不透明帧；E2E Noise IK 优先（需 QR 预置 noise_pub）/XX 兜底（flynn/noise），Relay 只见密文；基本无状态，可选极短离线缓冲做唤醒 |

## 5. Executor 抽象

```go
type Executor interface {
  ID() string
  Platform() PlatformInfo // os|arch|shell|hasRG|hasGit|...
  FS() FileSystem         // stat/read/write/list/glob/watch（受 WorkspaceSession 约束）
  Start(ctx, spec ExecSpec) (Process, error) // 流式 stdout/stderr/信号/可选tty(P3)
}
```

- `LocalExecutor`：本机（沙箱由 sandbox 包施加）。
- `RemoteExecutor`：冻结为 A-minimal：`executor/run{command,cwd,env,timeout_ms}→{stdout,stderr,exit_code}`（`exec-proxy` 独占，admin 蕴含；服务端 opt-in，超时→124）+ `executor/list` 取平台；文件一律复用 `fs/*+blob/*`，禁止双轨并存（全集 stat/read/write/list/start/kill/watch 不再建）。`executor/list` 返回 `{id, platform:{os,arch,shell,sandbox,tools}}` 进 schema；`Project executor_id` 经 `config/write{scope:project}` 绑定，禁 `turn/start.overrides` 直改）。
- Project 绑 `executor_id`：同大脑可在 A 项目操作 PC、B 项目操作手机。
- 能力差异由 `Platform()` 声明，tool/ctxeng 据此降级并在 `environment_context` 如实告诉模型。
- 场景 E 边界：手机端默认仅应用沙箱文件+shell；root su 需显式开启+逐次审批；无障碍 UI 自动化属手机端能力扩展（P3 后）。

## 6. 文件/附件路径原则

- UI 选本地文件→`blob/put` 分块→`user_message` 引用；工作区选择器永远浏览 Executor FS（`fs/list`），非 UI 本机。
- 大输出/查看 diff 经 blob 按需 `blob/get`（缩略图/分页）。

## 7. 断线/后台/带宽（实现清单）

- 重连指数退避 + 网络切换立即重连 + `afterSeq`；手机 Core 前台 Service+常驻通知+电池白名单引导；后台杀→重开 attach 补齐；关键事件经 notification→Hook 推送（P3）。
- 带宽：delta 合并、permessage-deflate 可选、大 blob 按需拉。

## 8. 手机嵌入（定案：默认方案 A）

- A 独立进程：交叉编译 `arm64` 可执行作 `libnekomata.so` 放 jniLibs，前台 Service 拉起，UDS/loopback WS 连接。崩溃隔离、可 re-exec 沙箱、无需 gomobile。
- B gomobile AAR 仅作 inproc 可选实现。同帧同语义。
- Android 坑位清单实现：自建 net.Resolver（UI 传 DNS/备用 DoH）· 内嵌根证书+x509roots/fallback+自定义 CA 导入 · 内嵌 tzdata · Landlock 探测 · CGO-free（modernc sqlite）· 私有目录存储+SAF 经 blob 通道。

## 9. 数据归属

- P1：Thread 只属一 Core，无多主同步；多 Endpoint 仅并排展示；跨 Core 迁移走导出/导入（JSONL+blob 包）。


