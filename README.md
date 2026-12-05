# Nekomata

Nekomata = 一个 Go 写的 **Core（大脑）** + 任意数量的 **UI（脸）**，中间只隔 NMP
（JSON-RPC 2.0 + 事件流）。Core 可跑在本机、远端或手机上；UI 可以是 Flutter、TUI 或 CLI。

- 设计依据：`Plan/00~17`（唯一实现依据）；实时架构：`ARCHITECTURE.md`。
- 零 CGO：SQLite 使用 `modernc.org/sqlite`，可交叉编译 Android/arm64。
- 默认安全：只监听 loopback、默认审批、路径守卫、工作区 Trust、密钥只写不读。

## 快速开始

```bash
# 构建
go build ./cmd/nekomata

# 配置一个 Provider（或先不配置，使用内置 fake provider 验证链路）
mkdir -p ~/.nekomata
cat > ~/.nekomata/config.toml <<'EOF'
[providers.deepseek]
api_type = "openai-chat"
base_url = "https://api.deepseek.com/v1"
[providers.deepseek.auth]
secret_ref = "secret://deepseek"
header = "Authorization"
scheme = "Bearer"
[profiles.default]
provider = "deepseek"
model = "deepseek-chat"
EOF
mkdir -p ~/.nekomata/secrets
printf '%s' "$DEEPSEEK_API_KEY" > ~/.nekomata/secrets/deepseek

# 启动 Core（TCP + NMP）
./nekomata serve --project . --listen 127.0.0.1:7788

# 无头执行一次
./nekomata exec --project . --message "列出仓库结构并说明关键包"

# TUI 客户端（只经 NMP）
./nekomata chat --endpoint 127.0.0.1:7788

# WebSocket 传输 / Relay / 自检
./nekomata serve --project . --ws --listen 127.0.0.1:7788
./nekomata relay --listen 127.0.0.1:7799
./nekomata doctor
```

传输方式：

| 参数 | 说明 |
|---|---|
| `--listen host:port` | 行定界 JSON-RPC over TCP（默认 127.0.0.1:7788） |
| `--ws` | WebSocket（`ws://host:port/nmp`，可配 `--tls --cert --key`） |
| `--uds PATH` | Unix domain socket（Windows 回退 loopback TCP） |
| `--stdio` | stdin/stdout（子进程/嵌入） |
| `--noise xx\|ik [--noise-key FILE]` | Noise E2E（TCP/WS 均可；ik 需稳定的 32B 静态密钥文件：raw/base64/hex；缺省则每 boot 生成临时密钥并打印公钥；中继出站同策略加密；TCP 行定界、WS 消息导向，与 Flutter 双闭环已验证） |

自包含应用（Core + UI，推荐分发形态）：

```bash
./scripts/build-app.sh            # 当前桌面平台；产物在 dist/
./scripts/build-app.sh windows    # Windows 安装目录（nekomata.exe + 内置 core）
./scripts/build-app.sh android    # 自带 libnekomata.so 的 release APK
```

启动后 UI 会自动拉起应用自带的 Core：桌面端把 Core 作为子进程运行在随机
loopback 端口，数据沿用 CLI 的 `~/.nekomata`（可用 `NEKOMATA_SUPPORT_DIR`
切到便携/私有目录）。新的工作区默认处于只读保护，聊天页会出现“信任此工作区”
审批卡；允许后恢复 `permissions.mode`，拒绝或忽略则保持只读。
Android 端由前台 `CoreService`
exec `nativeLibraryDir/libnekomata.so`。UI 与 Core 之间仍只走 NMP，用户无需
填写 host/port；仍可从启动失败页或“连接远程 Core”进入手动模式。

仅 Core（headless，无 UI）：

```bash
./scripts/build.sh                # 交叉编译各平台 CLI/Core，产物在 dist/
```

聊天默认保持安静（参考 pi agent）：工具调用折叠为一行摘要，工具输入/输出与
Hook 内部事件不显示。点击工具行单独展开，或用 `Ctrl+O` /右上角菜单一次性展开。

开发 UI：

```bash
./scripts/build-app.sh            # 先构建并 stage 当前平台的 core
cd nekomata && flutter run        # 使用内置 core 自动连接
```

若不想打包 core，可设置 `NEKOMATA_CORE_BIN=/path/to/nekomata` 后运行；否则
启动页会提示缺少内置 Core，并可切换到远程连接模式。iOS/web 受平台限制不能
拉起随包可执行文件，始终保持远程 Core 模式。

## 工作区（opencode worktree 机制）

```bash
nekomata workspace list --project .
nekomata workspace create --project . login --branch feat/login
nekomata workspace add --project . --path ../docs --name docs
nekomata thread move --project . --thread <thread-id> --workspace login
nekomata workspace remove --project . login [--force]
```

每个工作区是独立目录（git 仓库用 `git worktree`，否则 `mkdir`）；`workspace add`
可把任意已存在目录登记为工作区（只登记，不移动/删除文件，移除时也只移除记录）。
`thread` 的 `project_id` 即工作区 ID；`thread/move` 下一 Turn 生效，工具与 `fs/*`
按工作区隔离，未信任工作区仅该工作区只读。Flutter 侧边栏可添加现有目录、创建/
删除/搬移工作区。

新线程标题默认为占位符（`New thread`/`untitled`）。首轮对话完成后 Core 会用当前
默认模型自动生成一个短标题并通过 `thread/updated` 实时推送；侧边栏会话菜单里的
“AI 生成标题”可随时强制重算（`thread/autotitle`）。用户手动命名的标题不会被自动
覆盖。

## 验证

```bash
export GOMODCACHE=$PWD/.gomodcache GOCACHE=$PWD/.gocache GOPATH=$PWD/.gopath
go test ./...
go vet ./...
go generate ./api          # 更新 api/schema.json
(cd nekomata && flutter analyze && flutter test)
```

离线/无第三方构建可用 `-tags nosqlite`（纯内存后端）。

## 许可与安全

- 默认只监听 loopback；远程监听必须 TLS + 设备配对（`nekomata pair`）。
- 未信任工作区自动降级为只读，且不加载项目级 Hook/MCP/Skill。
- 密钥写入后不会出现在 `config/read`、日志、检查器与审计中。
