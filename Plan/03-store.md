# 03 · 存储 Store 详细设计规范

> 状态：定稿 · 包：`internal/store/`（modernc.org/sqlite，WAL，CGO_ENABLED=0）

## 1. 职责

- Thread/Item/审批/用量/记忆/设备/blob 元数据的唯一持久化。
- 提供 seq 分配、重放游标、FTS 检索、迁移、崩溃恢复、GC。

## 2. 目录与 DSN

```
$NEKOMATA_HOME/data/nekomata.db
$NEKOMATA_HOME/data/nekomata.db-wal / -shm
$NEKOMATA_HOME/data/blobs/ab/cd/<sha256>  # 内容寻址，前两级目录
```
- DSN：`file:<path>?cache=shared&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)`。
- 连接池：1 写连接（`maxOpen=1` 独立）+ 读池（`maxOpen=8`）。写一律经 `store.Write(ctx, fn)` 串行化 + group commit（同 Turn 批量）。

## 3. 完整 DDL（以此为准，迁移脚本逐版追加）

```sql
PRAGMA user_version = 3; -- 当前版本，迁移只进不退（001→v1 基线，002→v2 turns/blob updated_at，003→v3 anchor_after+索引，见 §6）

CREATE TABLE projects(
  id TEXT PRIMARY KEY, name TEXT NOT NULL, root_path TEXT NOT NULL,
  executor_id TEXT NOT NULL DEFAULT 'local',
  memory_mode TEXT NOT NULL DEFAULT 'inherit',
  created_at INTEGER NOT NULL
);
CREATE TABLE threads(
  id TEXT PRIMARY KEY, project_id TEXT NOT NULL REFERENCES projects(id),
  title TEXT NOT NULL DEFAULT 'untitled',
  parent_thread_id TEXT, fork_at_seq INTEGER,
  profile JSON NOT NULL DEFAULT '{}', overrides JSON NOT NULL DEFAULT '{}',
  memory_mode TEXT NOT NULL DEFAULT 'inherit' CHECK(memory_mode IN ('inherit','on','off')),
  last_seq INTEGER NOT NULL DEFAULT 0,
  archived INTEGER NOT NULL DEFAULT 0 CHECK(archived IN (0,1,2)), -- 0 active,1 archived,2 tombstone(见 §7)
  created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
);
CREATE TABLE turns(
  id TEXT PRIMARY KEY, thread_id TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
  seq_start INTEGER, seq_end INTEGER, status TEXT NOT NULL CHECK(status IN ('running','completed','failed','cancelled','interrupted')),
  step INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, ended_at INTEGER
);
CREATE INDEX idx_turns_thread ON turns(thread_id);
CREATE TABLE items(
  id TEXT PRIMARY KEY, thread_id TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
  seq INTEGER NOT NULL CHECK(seq>0), turn_id TEXT REFERENCES turns(id),
  kind TEXT NOT NULL, origin TEXT NOT NULL, model_role TEXT,
  vis INTEGER NOT NULL, status TEXT NOT NULL CHECK(status IN ('in_progress','completed','failed','cancelled','interrupted')),
  superseded_by TEXT REFERENCES items(id),
  anchor_seq INTEGER, anchor_after INTEGER NOT NULL DEFAULT 0 CHECK(anchor_after IN (0,1)), -- 仅 compaction，与 02 AnchorSeq/After 对齐
  payload JSON NOT NULL, provider_data JSON,
  created_at INTEGER NOT NULL,
  UNIQUE(thread_id, seq)
); -- (thread_id,seq) 隐式索引，不另建冗余索引
CREATE INDEX idx_items_status ON items(status);
CREATE INDEX idx_items_turn ON items(turn_id);
CREATE INDEX idx_items_superseded ON items(superseded_by);
CREATE INDEX idx_items_callid ON items(json_extract(payload,'$.call_id'));
CREATE TABLE approvals(
  id TEXT PRIMARY KEY, thread_id TEXT REFERENCES threads(id) ON DELETE CASCADE, item_id TEXT REFERENCES items(id),
  tool TEXT NOT NULL, kind TEXT NOT NULL DEFAULT 'tool' CHECK(kind IN ('tool','pair','trust')),
  request JSON NOT NULL,
  status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','approved','denied','expired')), -- pending|approved|denied|expired
  response JSON, created_at INTEGER NOT NULL, resolved_at INTEGER,
  winner_device TEXT
);
CREATE INDEX idx_approvals_thread_status ON approvals(thread_id, status);
CREATE TABLE elicitations(
  id TEXT PRIMARY KEY, thread_id TEXT REFERENCES threads(id) ON DELETE CASCADE,
  schema_json JSON NOT NULL, prompt TEXT, status TEXT NOT NULL DEFAULT 'pending',
  response JSON, created_at INTEGER NOT NULL, resolved_at INTEGER
);
CREATE TABLE usage(
  id TEXT PRIMARY KEY, thread_id TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE, turn_id TEXT REFERENCES turns(id) ON DELETE SET NULL,
  provider TEXT NOT NULL, model TEXT NOT NULL,
  in_tok INTEGER NOT NULL DEFAULT 0, out_tok INTEGER NOT NULL DEFAULT 0,
  cache_read INTEGER NOT NULL DEFAULT 0, cache_write INTEGER NOT NULL DEFAULT 0,
  reasoning_tok INTEGER NOT NULL DEFAULT 0,
  cost_micro INTEGER NOT NULL DEFAULT 0, latency_ms INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL
);
CREATE INDEX idx_usage_thread ON usage(thread_id, created_at);
CREATE TABLE devices(
  id TEXT PRIMARY KEY, name TEXT NOT NULL, pubkey BLOB NOT NULL UNIQUE, -- id=base64url(pubkey)指纹（见 00 §3.1），pubkey 唯一防重登记
  scopes JSON NOT NULL, created_at INTEGER NOT NULL,
  last_seen INTEGER NOT NULL, revoked INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE blobs(
  sha256 TEXT PRIMARY KEY, size INTEGER NOT NULL, mime TEXT,
  refcount INTEGER NOT NULL DEFAULT 0 CHECK(refcount>=0), created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
); -- updated_at=末次 BlobRef 时间，GC 用（见 §7）；`AppendItem(payload 含 blob)` 与 `BlobRef(+1)` 同一事务
CREATE TABLE memories(
  id TEXT PRIMARY KEY, scope TEXT NOT NULL CHECK(scope IN ('global','project','session')), scope_id TEXT CHECK((scope='global' AND scope_id IS NULL) OR (scope!='global' AND scope_id IS NOT NULL)),
  kind TEXT NOT NULL, content TEXT NOT NULL, tags JSON NOT NULL DEFAULT '[]',
  source JSON NOT NULL DEFAULT '{}', status TEXT NOT NULL DEFAULT 'active',
  supersedes TEXT, pinned INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL,
  last_used_at INTEGER, use_count INTEGER NOT NULL DEFAULT 0,
  embedding BLOB
);
-- FTS5（外部内容表同步 via trigger）
CREATE VIRTUAL TABLE items_fts USING fts5(thread_id, seq, kind, text, tokenize='trigram');
CREATE VIRTUAL TABLE memories_fts USING fts5(scope, scope_id, content, tokenize='trigram');
CREATE TABLE trust(
  project_id TEXT NOT NULL PRIMARY KEY,
  fingerprint TEXT NOT NULL,
  decided_by TEXT NOT NULL, -- device_id
  decided_at INTEGER NOT NULL
); -- Workspace Trust 确认记录（见 04 §5），指纹变更需重确认
```

FTS 同步触发器：`items` INSERT/UPDATE 时若 `vis&8!=0`（MEMORY 位；SEARCH 位 `vis&4` 仅供 UI 搜索，见 02）且 `kind IN ('user_message','steering','assistant_message','tool_result','compaction','memory_injection')` 则按 kind→text 抽取（user/steering:text, compaction:summary, memory_injection:text, tool_result:text）入 `items_fts`；DELETE 级联删；`status='in_progress'` 不索引。`memories_fts` 仅同步 `status IN ('active','inbox')`。

## 4. 接口（Go）

```go
type Store interface {
  // project/thread
  CreateProject(ctx, Project) error
  CreateThread(ctx, Thread) error
  GetThread(ctx, id string) (Thread, error)
  ListThreads(ctx, Filter) ([]Thread, string, error) // cursor 分页
  UpdateThread(ctx, id string, mut func(*Thread) error) error // 乐观：更新 updated_at
  // AllocSeq 已删除（P0 修复）：禁止调用方自行分配 seq；seq 仅由 AppendItem/AppendItems 在事务内 `last_seq+1` 原子分配（见 02 §3.1）
  AppendItem(ctx, Item) (Item, error) // 分配 seq，唯一冲突返回 ErrConflict
  MarkSuperseded(ctx, threadID string, from, to int64, compactionID string) error
  RevertCompaction(ctx, compactionID string) ([]ItemSeed, error) // 清空 superseded_by + 标 reverted，返 notice 种子由 agent 落库（禁止 store 直写 Item）
  ListItems(ctx, threadID string, afterSeq int64, limit int) ([]Item, error)
  SearchItems(ctx, query string, projectID *string, limit int) ([]Hit, error)
  // approvals/usage/devices/blobs/memories ... 各 CRUD + 原子 CAS
  CASApproval(ctx, id string, fromStatus string, toStatus string, resp any) (bool, error)
  AddUsage(ctx, UsageRow) error
  BlobRef(ctx, sha256 string, delta int) error
  RunMigrations(ctx) error
  Checkpoint(ctx) error // WAL checkpoint
}
```

- `AppendItem` 内部（提交时分配，不预占）：`BEGIN IMMEDIATE; SELECT last_seq; INSERT(seq=last_seq+1); UPDATE threads.last_seq; COMMIT`。调用方不得自行分配 seq。`BlobRef` 与含 blob 引用的 `AppendItem` 同事务（+1/-1 防负，`CHECK(refcount>=0)`）。`MarkSuperseded` 跳过 `pinned`。
- 批量：`AppendItems(ctx, []Item)` 同一事务。

## 5. 崩溃恢复（启动必跑）

```sql
UPDATE items SET status='interrupted' WHERE status='in_progress';
-- 对每个 tool_call 无对应 tool_result 的：补 synthetic tool_result{ok:false, error:'interrupted'}
```
- 恢复函数 `RecoverInterrupted(ctx) ([]ItemSeed, error)`，返回需落库的 `notice/tool_result` 种子（`{text}`），由 agent 落库（store 不直接建 Item，遵守 00 依赖规则）。`RevertCompaction` 语义：`BEGIN; UPDATE items SET superseded_by=NULL WHERE superseded_by=:id; UPDATE items SET reverted=1 WHERE id=:id（compaction payload.reverted，终态唯一可变字段，见 02 §4）; COMMIT` 并返回 `notice` 种子（由 agent 落库，禁止 store 直接建 Item，与 `RecoverInterrupted` 同模式，遵守 00 依赖规则）。

## 6. 迁移

- `migrations/001_init.sql ... 00N_*.sql` 内嵌（go:embed），`PRAGMA user_version` 逐版执行，每版一事务。
- 迁移前自动备份：`BLOCK 写 → Checkpoint(TRUNCATE) → 关闭读池 → 文件级 copy+sha256 校验 → data/backup/pre-migrate-<ver>-<ts>.db`（保留最近 5 份）；失败恢复备份并返回 `ErrCorrupt`。SQLite DDL 部分不可回滚，每版一事务，失败即停。
- 每个历史版本保留 `testdata/sample-v<N>.db` 做迁移 golden。

## 7. 删除与 GC

- Thread 删除 = `archived=2(tombstone)` + 延迟 30 天物理删（后台 job，store 启动扫 + `deleted_at` 以 `updated_at` 计）。
- blob GC：`refcount=0 AND updated_at < now-7d` 且无 `in_progress` 引用 → 删文件 + 行（GC 归属 store 后台 goroutine/启动扫，`backup/` 豁免）。`BlobRef` 由 item 附件/归档逻辑调用。

## 8. 性能与约束

- 单 Thread 10k Item 下 `ListItems(afterSeq)` p99 < 50ms（SSD，基线待冻结，冻结前不卡 CI，见 15 §1/17 §6）；`ProjectForModel` 所需全量加载分页 2000 条/批。
- FTS 查询 `LIMIT 50` p99 < 100ms（基线待冻结，冻结前不卡 CI，见 15 §1/17 §6）。
- 并发：多 Thread actor 并发写由单写连接串行化，禁止长事务（>500ms 记 warn）。

## 9. 错误

- `ErrNotFound, ErrConflict(seq 冲突), ErrLocked(busy), ErrCorrupt`。`ErrConflict` 映射 NMP `conflict`，其余 `internal`。






