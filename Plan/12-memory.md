# 12 · 记忆系统详细设计规范

> 状态：定稿（M3）· 包：`internal/memory/`

## 1. 目标

原子事实 + 检索 + 原文可回查；三层 scope 物理隔离；一切可见可改可删；默认保守（global 默认 review）。

## 2. 三层 Scope 与开关矩阵

| scope | 内容 | 写入时机 | 读取 |
|---|---|---|---|
| session | 本 Thread 决定/未完成/约定 | 每次压缩（同调用产出）+ Thread 结束 | 压缩后重注入；归档后可检索 |
| project | 架构决定/约定/坑 | 压缩候选/结束抽取/显式记住 | 该项目新 Thread 首 Turn |
| global | 偏好/跨项目事实 | 候选（严门槛）/显式 | 所有 Thread 首 Turn |

开关（优先级冻结）：`memory.enabled(总) → scopes{session,project,global}{read, write_mode} → projects.memory_mode → threads.memory_mode → Thread 无痕`；`inherit` 链真值表；`write_mode=off` 蕴含 `write=false`（`config/schema` 校验互斥）。任一关闭则该路径静默跳过 + UI 开关态同步。`write_mode` 键 `memory.scopes.{session,project,global}.write_mode`（`global` 默认 `review`）。

隔离：查询必带 `scope+scope_id`；`scope='global'→scope_id IS NULL`（`CHECK` 见 03），project A 读不到 B（SQL WHERE 强制 + 隔离负测：A 读 B 必空，见 17）。

## 3. 数据模型（DDL 见 03，补充语义）

- `kind: fact|preference|decision|todo|reference`；`status: active|inbox|archived|superseded`。
- `source={thread_id, seq_range, origin:compact|explicit|import}` 溯源；`pinned` 豁免衰减；`embedding` 可空（P1 可无向量）。
- Markdown 投影：每 scope 一份 `MEMORY.md`（导出/手改/导入往返，导入走同样整合管线）。

## 4. 读路径（注入）

- 首 Turn 构建 `memory_injection{pinned + topK}`：FTS（+可选向量余弦，`embedding BLOB` 可空 P1 只用 FTS）按首条用户消息检索，预算 ≤1.5k tokens（`estimateTokens` 同 05 §3），pinned 常驻；`SearchItems(projectID)` 必填（nil 拒绝，防漏过滤器越权）。
- 落 Item（回放确定）；UI 折叠卡「用了 N 条记忆」可展开溯源。
- 非首 Turn 不重注（保缓存）；压缩后重渲染一次。
- 深度回忆工具：
  - `memory_search(query, scopes[], limit)` → FTS(+向量) 混合，分数归一到 [0,1] 后加权：`score=fts_norm*0.7+recency*0.2+freq*0.1`（`recency=exp(-Δt/30d)`, `freq=log1p(use)/log1p(max)`；禁止 BM25 原值/时间戳/计数直接加权）。
  - `thread_search(query)` → `items_fts` 跨 Thread 原文检索（权限内）。

## 5. 写路径

1. 候选：压缩产出 `memory_candidates`（零成本）· 结束轻抽取（可选便宜模型）· 用户“记住…”→`memory_write` tool · UI 手工。
2. 整合（纯 Go + 可选模型）：与既有条目相似度（`norm=NFKC+lower+去标点` 后 `lev/max_len<0.2→合并`；FTS 命中 top1 且矛盾词典命中→人工 review，P0 禁止自动 supersede）→ 重复合并/矛盾 `supersedes`/归类校正。
3. 入库 `write_mode: auto(active)|review(inbox)|off`（session 候选直接 active，project/global 走 write_mode；`global` 默认 review；压缩 L2 `memory_candidates[].scope` 含 `session|project|global`，见 05 §5.4）。
4. 过滤：secret 扫描（密钥/Token/私钥模式）+ `memory_write` Hook；命中拒绝入库 + notice。

`memory_write{scope, kind, content, tags?}` / `memory_{list,search,update,delete,pin}` NMP：读需 chat，批量导出/清空需 admin。

## 6. 衰减与整理

- 评分（归一后）：`s = rel_norm*0.5 + recency*0.3 + freq_norm*0.2`；`archived_after_days + min_use_count` 可配阈值，长期未用 → `archived`（可检索不注入，`memories_fts` 仅 `active/inbox`，见 03）；pinned 豁免；物理删除仅用户显式。
- 离线整理（P2）：空闲/充电批量去重，需用户开启。

## 7. UI 与远程

- 记忆页：按 scope 浏览/搜索/编辑/固定/删除/导出；收件箱审核；Thread 内开关 + “本次用到的记忆”。
- 记忆在 Core 端；手机连 PC 看到同一份；跨 Core 同步 P1 不做（导出/导入 JSONL+blob 包）。

## 8. 测试

- 隔离（A 读不到 B）；开关矩阵组合；去重/合并/superseded；预算；secret 过滤；衰减归档；recall@k 固定语料；压缩→候选→入库 e2e。
