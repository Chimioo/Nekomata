# 17 · 测试策略与模块完成定义（DoD）

> 状态：定稿 · 包：`internal/testkit/` + 各包 `*_test.go`

## 1. 分层（与架构 §16 一致，细化门槛）

单元 → 属性/golden → 契约(cassette) → 场景(脚本 Agent) → 协议一致性 → 混沌/fuzz → e2e(真二进制) → 评测(nightly)。

## 2. testkit 基础设施（必须先实现）

| 组件 | 行为 |
|---|---|
| FakeProvider | 脚本化 text/reasoning/tool_call/usage/error；可在任意字节断流；可注入 latency |
| FakeExecutor | 内存 FS + 脚本化进程（超时/大输出/信号/退出码） |
| FakeClock/IDGen | 确定性时间/ID，golden 稳定 |
| Cassette | HTTP 录放，录制脱敏 |
| FaultTransport | 包任意传输：断线/延迟/乱序/重复帧 |
| MCP 夹具 | 内存传输 server + stdio 夹具二进制 |
| Hook 夹具 | 各退出码/超时/畸形 JSON 脚本 |

## 3. 按模块关键用例（合入前必过）

- 投影/压缩：属性（tool 配对紧随/无覆盖/角色交替（tool 对边界不合并）/幂等）+ golden（压缩前/后/二次/撤销/Fragment/reasoning 剥离/UI 折叠/未知 kind/防伪/anchor 交错）。
- store：历史样本逐版迁移（001..003）、`kill -9` 恢复（含孤儿 tool_call 合成+`RecoverInterrupted` 种子）、并发写、seq 无空洞（提交时分配）、FTS（含 `vis&8`+kind 白名单+`in_progress` 不索引）、blob GC（refcount+7d）、`turns` FK/级联。
- Agent：纯文本/多工具并行/失败继续/流中+工具中断/steer 时机/审批挂起恢复/max_steps/阈值+溢出/中途换模型/Sub(P2)。
- Provider：cassette 分片/半截 args/畸形/429+Retry-After/overflow/5xx 回退；body_merge/ops 叠加/null 删/受保护拒绝/header 模板/compat；live 冒烟（手动）。
- 工具/沙箱/权限：逃逸矩阵（含新文件父目录/`~/.ssh`/`:` ADS）；edit 冲突；大输出 blob；超时杀组（`effectiveTimeout` 优先级）；Landlock 逃逸（CI 内核≥5.13）；三能力按降级矩阵一致（修正“完全一致”）；`deny>ask>allow`+`always_allow` 不覆盖 deny；Trust 重确认；`yolo/unattended` 定时器。
- Hook/MCP/Skill：见各文档 §测试。
- 记忆：隔离负测（A 读 B 必空，`scope_id IS NULL` 特判）/开关真值表组合/去重阈值（lev<0.2）/superseded 人工 review/预算 1.5k/secret 过滤/衰减阈值/recall@k 固定语料/压缩→候选→入库 e2e。
- Gateway/传输：配对重放/过期/FP 不符/撤销即断/scope 越权矩阵/限流+帧上限。
- 配置：合并语义表驱动；非法定位；密钥不落明文；热加载。

## 4. 协议一致性套件（M2 起进 CI）

同脚本场景跑 `inproc/UDS/WS/WS+Relay/+FaultTransport`：`thread/read` canonical sha256 一致（非 wire 字节）；任意断点 `attach{after_seq}` 分页+`caught_up` 无丢无重；审批双 respond 并发/重放帧只执行一次（先答先得+`approval/resolved`）；慢客户端 delta 合并 `total_bytes` 守恒；旧 UI 降级渲染。

## 5. 混沌/长稳/fuzz/e2e/评测

- 随机断线 1000 次（断言通过准则：attach 零丢零重）、kill、磁盘满、时钟回拨；10k Item 加载/投影/压缩基线（`ListItems p99<50ms/FTS LIMIT50 p99<100ms`，见 03 §8；基线待冻结，冻结前不卡 CI，见 15 §1）；fuzz(JSON-RPC/body merge-patch/路径/SKILL frontmatter/Hook 输出/SSE，畸形不得 panic）。
- e2e：真 Core+mock Provider，`nekomata exec` 比产物；Android 冒烟（启动→UDS→一轮→杀→恢复）。
- 评测 nightly：压缩问答埋点、记忆召回、工具成功率、成本/延迟基线（不阻塞合入）。

## 6. CI 门槛与 DoD

- 矩阵：linux amd64/arm64(QEMU)、macOS、Windows、Android 模拟器；全量 `-race`。
- 覆盖率：domain/ctxeng ≥85%，其余 ≥70%（`api/*` 生成代码不计入）；golden 变更需人工 review；schema 无 diff；基准回归>10% 报警（仅基线冻结后进 CI，见 15 §1）；`govulncheck`+依赖锁定。
- 模块 DoD：接口+Fake 实现·表驱动单测·≥1 场景测试·错误路径·文档片段（含配置项）·一致性/隔离/安全用例（如适用）。



