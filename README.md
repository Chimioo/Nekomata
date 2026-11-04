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
| `--noise xx\|ik [--noise-key FILE]` | TCP 承载上叠加 Noise E2E（ik 需 32 字节静态密钥文件；缺省临时生成并打印公钥；中继出站同策略加密） |
| `--noise xx\|ik [--noise-key FILE]` | TCP 承载上叠加 Noise E2E（ik 需稳定的 32B 静态密钥文件：raw/base64/hex；缺省则每 boot 生成临时密钥并打印公钥；UI/网关侧对接中） |

Flutter UI：

```bash
cd nekomata
flutter pub get
flutter run            # 在 UI 里填写 Core host/port，可选 WebSocket
```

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
