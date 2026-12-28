// Package domain 定义领域模型和接口
package domain

import (
	"context"
	"errors"
	"time"
)

// ErrNoteRevisionConflict is returned by the repository when a conditional write lost the
// compare-and-swap: the stored revision no longer matches the one the caller read. Nothing
// was written for that call.
// ErrNoteRevisionConflict 由仓储层在条件写入的 CAS 失败时返回：库中版本号已不是调用方读取时
// 的版本号，该次调用没有写入任何数据。
var ErrNoteRevisionConflict = errors.New("note revision conflict")

// NoteAction 定义笔记操作类型
type NoteAction string

const (
	NoteActionCreate NoteAction = "create"
	NoteActionModify NoteAction = "modify"
	NoteActionDelete NoteAction = "delete"
)

// Note 笔记领域模型
type Note struct {
	ID                      int64
	VaultID                 int64
	Action                  NoteAction
	Rename                  int64
	FID                     int64
	Path                    string
	PathHash                string
	Content                 string
	ContentHash             string
	ContentLastSnapshot     string
	ContentLastSnapshotHash string
	Version                 int64
	// Rev is the optimistic-concurrency revision of this note row. It is a pure
	// mutation counter: it advances by exactly one on every mutation (content write,
	// rename, soft delete, restore) and is never reused. It is intentionally separate
	// from Version, which the note-history subsystem overwrites with its own counter.
	// Rev 是乐观并发控制的版本号，每次变更（写内容、重命名、软删除、恢复）原子加一，
	// 与 Version 无关（Version 会被历史记录子系统改写）。
	Rev              int64
	Revision         string // Canonical WebSocket commit token, independent of REST Rev.
	ClientName       string
	ClientType       string
	ClientVersion    string
	Size             int64
	Ctime            int64
	Mtime            int64
	UpdatedTimestamp int64
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// SearchHit is one full-text/path search result carrying the note row plus
// the raw matched text so the caller can build a context snippet.
// SearchHit 是一条全文/路径搜索结果，带笔记原始行与匹配文本，便于上层构造上下文片段。
type SearchHit struct {
	Note      *Note
	MatchText string
	// Snippet is a short window of the note body around the first match, so a
	// caller can show context without shipping the whole note.
	// Snippet 是正文中第一处命中附近的短窗口，便于调用方展示上下文而无需返回整篇正文。
	Snippet string
}

// CountSizeResult 统计结果
type CountSizeResult struct {
	Count int64
	Size  int64
}

// IsDeleted 判断笔记是否已删除
func (n *Note) IsDeleted() bool {
	return n.Action == NoteActionDelete
}

// IsCreated 判断笔记是否为新建
func (n *Note) IsCreated() bool {
	return n.Action == NoteActionCreate
}

// IsModified 判断笔记是否已修改
func (n *Note) IsModified() bool {
	return n.Action == NoteActionModify
}

// NoteRepository 笔记仓储接口
type NoteRepository interface {
	// GetByID 根据ID获取笔记
	GetByID(ctx context.Context, id, uid int64) (*Note, error)

	// GetByPathHash 根据路径哈希获取笔记（排除已删除）
	GetByPathHash(ctx context.Context, pathHash string, vaultID, uid int64) (*Note, error)

	// GetByPathHashIncludeRecycle 根据路径哈希获取笔记（可选包含回收站）
	GetByPathHashIncludeRecycle(ctx context.Context, pathHash string, vaultID, uid int64, isRecycle bool) (*Note, error)

	// GetAllByPathHash 根据路径哈希获取笔记（包含所有状态）
	GetAllByPathHash(ctx context.Context, pathHash string, vaultID, uid int64) (*Note, error)

	// ListByPathHash 根据路径哈希获取笔记列表（处理重复记录）
	ListByPathHash(ctx context.Context, pathHash string, vaultID, uid int64) ([]*Note, error)

	// ListByPathHashesMeta 单次查询批量获取一组路径哈希对应的笔记元数据（不读正文，含所有状态）
	// 用于批量存在性预检查，避免逐条查询的 N+1
	ListByPathHashesMeta(ctx context.Context, pathHashes []string, vaultID, uid int64) (map[string]*Note, error)

	// GetByPath 根据路径获取笔记
	GetByPath(ctx context.Context, path string, vaultID, uid int64) (*Note, error)

	// Create 创建笔记
	Create(ctx context.Context, note *Note, uid int64) (*Note, error)

	// Update 更新笔记
	//
	// expectedRev, when supplied, makes the write conditional: the update only applies if
	// the stored rev still equals expectedRev, in which case rev advances by one. A stale
	// expectedRev returns ErrNoteRevisionConflict and writes nothing.
	// expectedRev 可选：传入时该写入变为条件写入，仅当库中 rev 仍等于 expectedRev 时才应用，
	// 并把 rev 加一；版本已过期时返回 ErrNoteRevisionConflict 且不写入任何内容。
	Update(ctx context.Context, note *Note, uid int64, expectedRev ...int64) (*Note, error)

	// UpdateDelete 更新笔记为删除状态
	//
	// expectedRev, when supplied, makes the soft delete / restore conditional on the stored
	// rev (see Update). Used by delete and restore so a stale client cannot remove or revive
	// a note that moved on.
	// expectedRev 可选：使软删除/恢复成为条件写入（同 Update）。删除与恢复用它防止过期客户端
	// 删除或复活已被他人修改的笔记。
	UpdateDelete(ctx context.Context, note *Note, uid int64, expectedRev ...int64) error

	// UpdateMtime 更新笔记修改时间
	UpdateMtime(ctx context.Context, mtime int64, id, uid int64) error

	// UpdateActionMtime 更新笔记类型并修改时间
	UpdateActionMtime(ctx context.Context, action NoteAction, mtime int64, id, uid int64) error

	// UpdateFID 仅更新笔记的文件夹关联 ID，不更新 updated_timestamp
	// 用于 SyncResourceFID 内部整理，避免污染增量同步时间戳
	// Only updates the folder ID (FID), does not update updated_timestamp
	// Used by SyncResourceFID to avoid polluting incremental sync timestamps
	UpdateFID(ctx context.Context, id, fid, uid int64) error

	// UpdateSnapshot 更新笔记快照
	UpdateSnapshot(ctx context.Context, snapshot, snapshotHash string, version, id, uid int64) error

	// Delete 物理删除笔记
	Delete(ctx context.Context, id, vaultID, uid int64) error

	// DeletePhysicalByTime 根据时间物理删除已标记删除的笔记
	DeletePhysicalByTime(ctx context.Context, timestamp, uid int64) error

	// DeletePhysicalByTimeAll 根据时间物理删除所有用户的已标记删除的笔记
	DeletePhysicalByTimeAll(ctx context.Context, timestamp int64) error

	// List 分页获取笔记列表
	// searchMode: path(默认), content, regex
	// sortBy: mtime(默认), ctime, path
	// sortOrder: desc(默认), asc
	// paths: 逗号分隔的精确路径列表，非空时忽略 keyword 做 IN 查询
	List(ctx context.Context, vaultID int64, page, pageSize int, uid int64, keyword string, isRecycle bool, searchMode string, searchContent bool, sortBy string, sortOrder string, paths []string) ([]*Note, error)

	// ListCount 获取笔记数量
	// searchMode: path(默认), content, regex
	ListCount(ctx context.Context, vaultID, uid int64, keyword string, isRecycle bool, searchMode string, searchContent bool, paths []string) (int64, error)

	// ListByUpdatedTimestamp 根据更新时间戳获取笔记列表
	ListByUpdatedTimestamp(ctx context.Context, timestamp, vaultID, uid int64) ([]*Note, error)

	// ListByUpdatedTimestampPage 根据更新时间戳分页获取笔记列表
	ListByUpdatedTimestampPage(ctx context.Context, timestamp, vaultID, uid int64, offset, limit int) ([]*Note, error)

	// ListByUpdatedTimestampMeta 根据更新时间戳获取笔记元数据列表（不读取正文/快照文件）
	// 用于同步下发的差量比对路径，避免对未变更笔记做无谓的磁盘 IO
	ListByUpdatedTimestampMeta(ctx context.Context, timestamp, vaultID, uid int64) ([]*Note, error)

	// ListByUpdatedTimestampPageMeta 是 ListByUpdatedTimestampMeta 的分页变体
	ListByUpdatedTimestampPageMeta(ctx context.Context, timestamp, vaultID, uid int64, offset, limit int) ([]*Note, error)

	// ListContentUnchanged 获取内容未变更的笔记列表
	ListContentUnchanged(ctx context.Context, uid int64) ([]*Note, error)

	// CountSizeSum 获取笔记数量和大小总和
	CountSizeSum(ctx context.Context, vaultID, uid int64) (*CountSizeResult, error)

	// ListByFID 根据文件夹ID获取笔记列表
	ListByFID(ctx context.Context, fid, vaultID, uid int64, page, pageSize int, sortBy, sortOrder string) ([]*Note, error)

	// ListByFIDCount 根据文件夹ID获取笔记数量
	ListByFIDCount(ctx context.Context, fid, vaultID, uid int64) (int64, error)

	// ListByFIDs 根据多个文件夹ID获取笔记列表（处理重复文件夹记录）
	ListByFIDs(ctx context.Context, fids []int64, vaultID, uid int64, page, pageSize int, sortBy, sortOrder string) ([]*Note, error)

	// ListByFIDsCount 根据多个文件夹ID获取笔记数量
	ListByFIDsCount(ctx context.Context, fids []int64, vaultID, uid int64) (int64, error)

	// CountByFIDs 按文件夹 ID 分组统计笔记数量，一次查询取回所有传入 fid 的计数
	CountByFIDs(ctx context.Context, fids []int64, vaultID, uid int64) (map[int64]int64, error)

	// ListByIDs 根据ID列表获取笔记列表
	ListByIDs(ctx context.Context, ids []int64, uid int64) ([]*Note, error)

	// SearchHits runs a full-text (Bleve) or path (LIKE) search and returns hits
	// in rank order, each carrying the note row and the raw matched text.
	// searchMode: "content" -> Bleve full text, anything else -> path LIKE.
	// SearchHits 执行全文(Bleve)或路径(LIKE)搜索，按相关度顺序返回命中项，
	// 每项带笔记行与匹配到的原文。searchMode: "content" 走全文，其余走路径模糊匹配。
	SearchHits(ctx context.Context, vaultID int64, uid int64, keyword string, searchMode string, isRecycle bool, sortBy string, sortOrder string, limit, offset int) ([]*SearchHit, int, error)

	// ListMetaByVault returns every live note in a vault WITHOUT loading its body.
	// Used by vault-wide analyses (broken links, orphans) that only need paths/hashes.
	// ListMetaByVault 返回库内全部存活笔记，但不加载正文。
	// 供只依赖路径/哈希的全库分析（失效链接、孤儿笔记）使用。
	ListMetaByVault(ctx context.Context, vaultID, uid int64) ([]*Note, error)

	// ListByPathPrefix 根据路径前缀获取笔记列表
	ListByPathPrefix(ctx context.Context, pathPrefix string, vaultID, uid int64) ([]*Note, error)
	// ListByPathPrefixMeta fetches metadata only for structural checks.
	ListByPathPrefixMeta(ctx context.Context, pathPrefix string, vaultID, uid int64) ([]*Note, error)

	// RecycleClear 清理回收站
	RecycleClear(ctx context.Context, path, pathHash string, vaultID, uid int64) error

	// DeleteByVaultID 物理删除仓库下的所有笔记
	DeleteByVaultID(ctx context.Context, vaultID, uid int64) error

	// RebuildVaultIndex 从数据库和物理文件内容重建指定仓库的索引
	// RebuildVaultIndex rebuilds index from database and file contents for a specific vault
	RebuildVaultIndex(ctx context.Context, uid, vaultID int64) error
}
