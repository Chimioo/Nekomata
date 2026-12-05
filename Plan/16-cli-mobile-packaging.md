# 16 · 二进制 / CLI / 移动端打包详细设计规范

> 状态：定稿 · 入口：`cmd/nekomata/`，`mobile/` 占位

## 1. 单一二进制与子命令

```
nekomata serve [--uds PATH] [--listen ADDR] [--tls] [--relay URL]   # Core+Gateway
nekomata chat [--endpoint NAME]                                      # TUI 客户端（NMP over UDS/WS）
nekomata exec --project DIR --message "..." [--profile P]            # 无头一次执行（CI/脚本）
nekomata pair [--expires 5m]                                         # 生成配对码/QR
nekomata relay [--listen ADDR]                                       # 中继模式
nekomata sandbox-exec -- <cmd...>                                    # 内部 re-exec（Linux Landlock 用）
nekomata doctor [--fix]                                              # 自检
nekomata export --thread ID --out FILE [--with-blobs]               # JSONL+blob 包
nekomata import --in FILE                                            # 导入为新 Thread
```

- 全部 `CGO_ENABLED=0`（含 Landlock/sqlite 验证，modernc 无 CGO）；goreleaser 交叉：linux amd64/arm64、darwin amd64/arm64、windows amd64、android arm64；签名 cosign + 可复现构建。
- `sandbox-exec` 为内部入口，用户直接调用提示“请经 serve 使用”。

## 2. TUI（chat）最小集

- 线程列表/切换、流式气泡、工具卡片折叠、审批快捷键（y/n/e）、`/compact /model /memory /doctor` 斜杠、断线自动 attach。
- TUI 只说 NMP，不直调 Core 包（与 Flutter 同权，保证一致性）。

## 3. Android 进程方案（默认 A）落地清单

- 构建：`GOOS=android GOARCH=arm64` 可执行 → `libnekomata.so` → jniLibs/`arm64-v8a/`；前台 Service（常驻通知）拉起（冻结：启动原语为 `context.getApplicationInfo().nativeLibraryDir/libnekomata.so` 经 `Runtime.exec()` 拉起，需 `extractNativeLibs=true`，M5 真机 spike 验证 Android 10+ exec 放行 + SELinux；loopback 127.0.0.1:随机端口+一次性 token 经 Intent 传递，TLS 可免；抽象 socket 仅备选并注明 SELinux/多用户影响；Keystore 由 UI 代管，见 04 §4，Core 不直调 Java Keystore）。
- UI 侧：Transport(UDS/WS)+NMP 编解码；启动握手 UI→Core 推送 DNS/CA/timezone（NMP `system/config` 字段，内嵌 x509roots/tzdata/DoH 兜底）。工具调用 `idempotencyKey+journal`，重启后 `in_progress→interrupted` 默认不再自动重放，需用户确认（防 shell/edit 半执行重放）。
- 生命周期：Service onDestroy 优雅停 actor（落库 in_progress→interrupted 由下次启动恢复）；杀进程→重启恢复→attach 继续 golden。
- 存储：私有 filesDir；SAF 共享文件经 blob 通道，不直碰。
- 权限：前台服务+电池白名单引导；root su 通道默认关。

## 4. 发布与版本

- NMP 协议版与二进制版解耦（`Hello{protocol_min/max}` 协商，见 01 §3.1；`system/info{bin_ver, protocol_ver, min_compatible, capabilities}`）；schema CI diff（more-than-additive 即 fail）；签名发布（cosign）；旧 UI+新 Core 未知 kind/event 忽略+折叠（见 01 §11）。

## 5. 自包含分发（默认）与 headless Core

- 默认产物是 **Core + UI 一体包**：`scripts/build-app.sh [windows|linux|macos|android]`。桌面端把 Core 作为 UI 子进程启动（随机 loopback 端口 + per-boot token + `--exit-on-stdin-close`，UI 退出/崩溃由 stdin EOF 收尾）；Android 端由 `CoreService` exec `jniLibs/libnekomata.so`，`MainActivity` 经 `app.nekomata/core` MethodChannel 回传 host/port/token，UI 自动连接。
- 桌面 Core 以 Flutter asset 形式随包分发（`nekomata/assets/core/<os>/`，构建脚本 stage，不入库），启动时解压到 `~/.nekomata/runtime/core/` 并按长度分版本（可用 `NEKOMATA_SUPPORT_DIR` 改成便携目录）；也可用 `NEKOMATA_CORE_BIN` 指定外部 Core 供开发调试。
- **headless Core**（无 UI）只由 `scripts/build.sh` 显式交叉编译，用于服务端/CLI；`scripts/build-android.sh` 只 stage Android Core ELF，不单独构成可分发应用。
- iOS/web 不能拉起随包可执行文件，保持远程 Core 模式；启动页在无内置 Core 或启动失败时提供“连接远程 Core”入口。
- 端口/令牌不落 argv：token 走环境变量，端口经 readiness 行/服务回传；远程模式保留原有 Noise/TLS/WS 能力。

