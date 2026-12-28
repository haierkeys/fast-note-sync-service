// Package dto Defines data transfer objects (request parameters and response structs)
// Package dto 定义数据传输对象（请求参数和响应结构体）
package dto

import (
	"github.com/haierkeys/fast-note-sync-service/pkg/timex"
	"github.com/sergi/go-diff/diffmatchpatch"
)

// NoteUpdateCheckRequest Client request parameters for checking if updates are needed
// 客户端用于检查是否需要更新的请求参数
type NoteUpdateCheckRequest struct {
	Vault       string `json:"vault" form:"vault" binding:"required" example:"MyVault"`       // Vault name // 保险库名称
	Path        string `json:"path" form:"path" binding:"required" example:"ReadMe.md"`       // Note path // 笔记路径
	PathHash    string `json:"pathHash" form:"pathHash" binding:"required" example:"hash123"` // Path hash // 路径哈希
	ContentHash string `json:"contentHash" form:"contentHash" binding:"" example:"chash456"`  // Content hash // 内容哈希
	Ctime       int64  `json:"ctime" form:"ctime" binding:"required" example:"1700000000000"` // Creation timestamp in milliseconds // 创建时间戳（毫秒）
	Mtime       int64  `json:"mtime" form:"mtime" binding:"required" example:"1700000000000"` // Modification timestamp in milliseconds // 修改时间戳（毫秒）
}

// NoteModifyOrCreateRequest Request parameters for creating or modifying a note
// 用于创建或修改笔记的请求参数
type NoteModifyOrCreateRequest struct {
	Vault                string `json:"vault" form:"vault" binding:"required" example:"MyVault"`      // Vault name // 保险库名称
	Path                 string `json:"path" form:"path" binding:"required" example:"ReadMe.md"`      // Note path // 笔记路径
	PathHash             string `json:"pathHash" form:"pathHash" example:"hash123"`                   // Path hash // 路径哈希
	BaseHash             string `json:"baseHash" form:"baseHash" binding:"" example:"bhash789"`       // Base hash for sync // 同步基准哈希
	BaseHashMissing      bool   `json:"baseHashMissing" form:"baseHashMissing" example:"false"`       // Marks if baseHash is unavailable // 标记基准哈希是否缺失
	Content              string `json:"content" form:"content" binding:"" example:"# Hello World"`    // Note content // 笔记内容
	ContentHash          string `json:"contentHash" form:"contentHash" binding:"" example:"chash012"` // Content hash // 内容哈希
	Ctime                int64  `json:"ctime" form:"ctime" example:"1700000000000"`                   // Creation timestamp in milliseconds // 创建时间戳（毫秒）
	Mtime                int64  `json:"mtime" form:"mtime" example:"1700000000000"`                   // Modification timestamp in milliseconds // 修改时间戳（毫秒）
	CreateOnly           bool   `json:"createOnly" form:"createOnly" example:"false"`                 // If true, fail if note already exists // 如果为 true，笔记已存在则失败
	Context              string `json:"context" form:"context" example:"ctx123"`                      // Context // 同步上下文
	IsConflictResolved   bool   `json:"isConflictResolved" form:"isConflictResolved" example:"false"` // Marks if conflict is resolved manually // 标记是否为手动解决冲突
	Revision             *int64 `json:"revision" form:"revision" example:"7"`                         // Expected revision for conditional writes (optional); omit for a legacy unconditional write // 条件写入所需的期望版本号（可选），省略即为旧式无条件写入
	AllowTombstoneRevive bool   `json:"-" form:"-"`                                                   // Internal: allow reviving a soft-deleted note (WebSocket path only) // 内部字段：允许复活软删除笔记（仅 WebSocket 路径）
	// ClientOpID opaque client operation identifier echoed back in matching ACK; optional
	// ClientOpID 客户端操作 ID，在对应 ACK 中原样回显；可选字段
	ClientOpID string `json:"clientOpId,omitempty"`
}

// ContentModifyRequest Request parameters for modifying content only
// 专用于只修改内容的请求参数
type ContentModifyRequest struct {
	Vault       string `json:"vault" form:"vault" binding:"required" example:"MyVault"`              // Vault name // 保险库名称
	Path        string `json:"path" form:"path" binding:"required" example:"ReadMe.md"`              // Note path // 笔记路径
	PathHash    string `json:"pathHash" form:"pathHash" binding:"required" example:"hash123"`        // Path hash // 路径哈希
	Content     string `json:"content" form:"content" binding:"required" example:"Updated content"`  // Note content // 笔记内容
	ContentHash string `json:"contentHash" form:"contentHash" binding:"required" example:"chash456"` // Content hash // 内容哈希
	Ctime       int64  `json:"ctime" form:"ctime" binding:"required" example:"1700000000000"`        // Creation timestamp in milliseconds // 创建时间戳（毫秒）
	Mtime       int64  `json:"mtime" form:"mtime" binding:"required" example:"1700000000000"`        // Modification timestamp in milliseconds // 修改时间戳（毫秒）
}

// NoteDeleteRequest Parameters required for deleting a note
// 删除笔记所需参数
type NoteDeleteRequest struct {
	Vault    string `json:"vault" form:"vault" binding:"required" example:"MyVault"` // Vault name // 保险库名称
	Path     string `json:"path" form:"path" binding:"required" example:"ReadMe.md"` // Note path // 笔记路径
	PathHash string `json:"pathHash" form:"pathHash" example:"hash123"`              // Path hash // 路径哈希
	Context  string `json:"context" form:"context" example:"ctx123"`                 // Context // 同步上下文
	Revision *int64 `json:"revision" form:"revision" example:"7"`                    // Expected revision for conditional writes (optional); omit for a legacy unconditional write // 条件写入所需的期望版本号（可选），省略即为旧式无条件写入
	// ClientOpID opaque client operation identifier echoed back in matching ACK; optional
	// ClientOpID 客户端操作 ID，在对应 ACK 中原样回显；可选字段
	ClientOpID string `json:"clientOpId,omitempty"`
}

// NoteRestoreRequest parameters for restoring a note
// NoteRestoreRequest 恢复笔记请求参数
type NoteRestoreRequest struct {
	Vault    string `json:"vault" form:"vault" binding:"required" example:"MyVault"` // Vault name // 保险库名称
	Path     string `json:"path" form:"path" binding:"required" example:"ReadMe.md"` // Note path // 笔记路径
	PathHash string `json:"pathHash" form:"pathHash" example:"hash123"`              // Path hash // 路径哈希
	Revision *int64 `json:"revision" form:"revision" example:"7"`                    // Expected revision for conditional writes (optional); omit for a legacy unconditional write // 条件写入所需的期望版本号（可选），省略即为旧式无条件写入
}

// NoteRecycleClearRequest clean recycle bin request
// NoteRecycleClearRequest 清理回收站请求
type NoteRecycleClearRequest struct {
	Vault    string `json:"vault" form:"vault" binding:"required" example:"MyVault"` // Vault name // 保险库名称
	Path     string `json:"path" form:"path" example:"path/to/note.md"`              // Note path, empty for all // 笔记路径，为空则清理全部
	PathHash string `json:"pathHash" form:"pathHash" example:"hash123"`              // Path hash // 路径哈希
}

// NotePatchFrontmatterRequest parameters for patching note frontmatter
// NotePatchFrontmatterRequest 修改笔记 Frontmatter 请求参数
type NotePatchFrontmatterRequest struct {
	Vault    string                 `json:"vault" form:"vault" binding:"required" example:"MyVault"`                                               // Vault name // 保险库名称
	Path     string                 `json:"path" form:"path" binding:"required" example:"ReadMe.md"`                                               // Note path // 笔记路径
	PathHash string                 `json:"pathHash" form:"pathHash" example:"hash123"`                                                            // Path hash // 路径哈希
	Updates  map[string]interface{} `json:"updates" form:"updates" swaggertype:"object,array,string" `                                             // Fields to update // 待更新字段
	Remove   []string               `json:"remove" form:"remove" swaggertype:"array,string" swagexample:"[\"item1\",\"item2\"]" example:"old_tag"` // Fields to remove // 待移除字段
	Revision *int64                 `json:"revision" form:"revision" example:"7"`                                                                  // Expected revision for conditional writes (optional); omit for a legacy unconditional write // 条件写入所需的期望版本号（可选），省略即为旧式无条件写入
}

// NoteAppendRequest parameters for appending content to a note
// NoteAppendRequest 追加笔记内容请求参数
type NoteAppendRequest struct {
	Vault    string `json:"vault" form:"vault" binding:"required" example:"MyVault"`              // Vault name // 保险库名称
	Path     string `json:"path" form:"path" binding:"required" example:"ReadMe.md"`              // Note path // 笔记路径
	PathHash string `json:"pathHash" form:"pathHash" example:"hash123"`                           // Path hash // 路径哈希
	Content  string `json:"content" form:"content" binding:"required" example:"Appended content"` // Content to append // 追加内容
	Revision *int64 `json:"revision" form:"revision" example:"7"`                                 // Expected revision for conditional writes (optional); omit for a legacy unconditional write // 条件写入所需的期望版本号（可选），省略即为旧式无条件写入
}

// NotePrependRequest parameters for prepending content to a note
// NotePrependRequest 在笔记头部添加内容请求参数
type NotePrependRequest struct {
	Vault    string `json:"vault" form:"vault" binding:"required" example:"MyVault"`                 // Vault name // 保险库名称
	Path     string `json:"path" form:"path" binding:"required" example:"ReadMe.md"`                 // Note path // 笔记路径
	PathHash string `json:"pathHash" form:"pathHash" example:"hash123"`                              // Path hash // 路径哈希
	Content  string `json:"content" form:"content" binding:"required" example:"Prepended content\n"` // Content to prepend // 头部添加内容
	Revision *int64 `json:"revision" form:"revision" example:"7"`                                    // Expected revision for conditional writes (optional); omit for a legacy unconditional write // 条件写入所需的期望版本号（可选），省略即为旧式无条件写入
}

// NoteReplaceRequest parameters for find/replace in a note
// NoteReplaceRequest 笔记查找替换请求参数
type NoteReplaceRequest struct {
	Vault         string `json:"vault" form:"vault" binding:"required" example:"MyVault"` // Vault name // 保险库名称
	Path          string `json:"path" form:"path" binding:"required" example:"ReadMe.md"` // Note path // 笔记路径
	PathHash      string `json:"pathHash" form:"pathHash" example:"hash123"`              // Path hash // 路径哈希
	Find          string `json:"find" form:"find" binding:"required" example:"old text"`  // String to find // 查找内容
	Replace       string `json:"replace" form:"replace" example:"new text"`               // String to replace with // 替换内容
	Regex         bool   `json:"regex" form:"regex" example:"false"`                      // Use regex // 使用正则
	All           bool   `json:"all" form:"all" example:"true"`                           // Replace all matches // 替换所有
	FailIfNoMatch bool   `json:"failIfNoMatch" form:"failIfNoMatch" example:"true"`       // Fail if no match found // 若无匹配则失败
	Revision      *int64 `json:"revision" form:"revision" example:"7"`                    // Expected revision for conditional writes (optional); omit for a legacy unconditional write // 条件写入所需的期望版本号（可选），省略即为旧式无条件写入
}

// NoteMoveRequest parameters for moving a note
// NoteMoveRequest 移动笔记请求参数
type NoteMoveRequest struct {
	Vault       string `json:"vault" form:"vault" binding:"required" example:"MyVault"`                      // Vault name // 保险库名称
	Path        string `json:"path" form:"path" binding:"required" example:"Source.md"`                      // Current path // 当前路径
	PathHash    string `json:"pathHash" form:"pathHash" example:"src_hash123"`                               // Current path hash // 当前路径哈希
	Destination string `json:"destination" form:"destination" binding:"required" example:"Folder/Source.md"` // Destination path // 目标路径
	Overwrite   bool   `json:"overwrite" form:"overwrite" example:"false"`                                   // Overwrite existing // 覆盖现有
}

// NoteLinkQueryRequest parameters for backlinks/outlinks query
// NoteLinkQueryRequest 反向链接/出链查询请求参数
type NoteLinkQueryRequest struct {
	Vault    string `json:"vault" form:"vault" binding:"required" example:"MyVault"` // Vault name // 保险库名称
	Path     string `json:"path" form:"path" binding:"required" example:"ReadMe.md"` // Note path // 笔记路径
	PathHash string `json:"pathHash" form:"pathHash" example:"hash123"`              // Path hash // 路径哈希
}

// NoteSyncCheckRequest Parameters for checking synchronization of a single record
// NoteSyncCheckRequest 同步检查单条记录的参数
type NoteSyncCheckRequest struct {
	Path        string `json:"path" form:"path" example:"ReadMe.md"`                          // Note path // 笔记路径
	PathHash    string `json:"pathHash" form:"pathHash" binding:"required" example:"hash123"` // Path hash // 路径哈希
	ContentHash string `json:"contentHash" form:"contentHash" binding:"" example:"chash456"`  // Content hash // 内容哈希
	Mtime       int64  `json:"mtime" form:"mtime" binding:"required" example:"1700000000000"` // Modification timestamp in milliseconds // 修改时间戳（毫秒）
	Ctime       int64  `json:"ctime" form:"ctime" example:"1700000000000"`                    // Creation timestamp in milliseconds // 创建时间戳（毫秒）
}

// NoteSyncDelNote parameters for deleting a note during sync
// 同步删除笔记参数
type NoteSyncDelNote struct {
	Path     string `json:"path" form:"path" binding:"required" example:"DeletedNote.md"`   // Note path // 笔记路径
	PathHash string `json:"pathHash" form:"pathHash" binding:"required" example:"dhash789"` // Path hash // 路径哈希
}

// NoteSyncRequest Synchronization request body
// NoteSyncRequest 同步请求主体
type NoteSyncRequest struct {
	Direction    string                 `json:"direction,omitempty" form:"direction" binding:"omitempty,oneof=pull push"` // Empty preserves bidirectional sync.
	Context      string                 `json:"context" form:"context" example:"task123"`                                 // Context // 上下文
	Vault        string                 `json:"vault" form:"vault" binding:"required" example:"MyVault"`                  // Vault name // 保险库名称
	LastTime     int64                  `json:"lastTime" form:"lastTime" example:"1700000000000"`                         // Last sync time in milliseconds // 最后同步时间（毫秒）
	BatchIndex   int                    `json:"batchIndex" form:"batchIndex" example:"0"`                                 // Current batch index (0-based) // 当前批次索引（0 起）
	TotalBatches int                    `json:"totalBatches" form:"totalBatches" example:"1"`                             // Total batch count // 总批次数
	Notes        []NoteSyncCheckRequest `json:"notes" form:"notes"`                                                       // Notes to check // 待检查笔记列表
	DelNotes     []NoteSyncDelNote      `json:"delNotes" form:"delNotes"`                                                 // Notes to delete // 待删除笔记列表
	MissingNotes []NoteSyncDelNote      `json:"missingNotes" form:"missingNotes"`                                         // Missing notes // 缺失笔记列表
}

// ModifyMtimeFilesRequest Request for querying modified files by mtime
// ModifyMtimeFilesRequest 用于按 mtime 查询修改文件
type ModifyMtimeFilesRequest struct {
	Vault string `json:"vault" form:"vault" binding:"required" example:"MyVault"` // Vault name // 保险库名称
	Mtime int64  `json:"mtime" form:"mtime" example:"1700000000000"`              // Threshold modification timestamp in milliseconds // 修改时间戳阈值（毫秒）
}

// NoteGetRequest Request parameters for retrieving a single note
// NoteGetRequest 用于获取单条笔记的请求参数
type NoteGetRequest struct {
	Vault     string `json:"vault" form:"vault" binding:"required" example:"MyVault"` // Vault name // 保险库名称
	Path      string `json:"path" form:"path" binding:"required" example:"ReadMe.md"` // Note path // 笔记路径
	PathHash  string `json:"pathHash" form:"pathHash" example:"hash123"`              // Path hash // 路径哈希
	IsRecycle bool   `json:"isRecycle" form:"isRecycle" example:"false"`              // Is in recycle bin // 是否在回收站
}

// NoteRenameRequest Parameters required for renaming a note
// NoteRenameRequest 重命名笔记所需参数
type NoteRenameRequest struct {
	Vault       string `json:"vault" form:"vault" binding:"required" example:"MyVault"`        // Vault name // 保险库名称
	Path        string `json:"path" form:"path" binding:"required" example:"NewName.md"`       // New path // 新路径
	PathHash    string `json:"pathHash" form:"pathHash" example:"nhash123"`                    // New path hash // 新路径哈希
	OldPath     string `json:"oldPath" form:"oldPath" binding:"required" example:"OldName.md"` // Old path // 旧路径
	OldPathHash string `json:"oldPathHash" form:"oldPathHash" example:"ohash456"`              // Old path hash // 旧路径哈希
	Context     string `json:"context" form:"context" example:"ctx123"`                        // Context // 同步上下文
	Revision    *int64 `json:"revision" form:"revision" example:"7"`                           // Expected revision for conditional writes (optional); omit for a legacy unconditional write // 条件写入所需的期望版本号（可选），省略即为旧式无条件写入
	// ClientOpID opaque client operation identifier echoed back in matching ACK; optional
	// ClientOpID 客户端操作 ID，在对应 ACK 中原样回显；可选字段
	ClientOpID string `json:"clientOpId,omitempty"`
}

// NoteListRequest Pagination parameters for retrieving the note list
// NoteListRequest 获取笔记列表的分页参数
type NoteListRequest struct {
	Vault         string `json:"vault" form:"vault" binding:"required" example:"MyVault"` // Vault name // 保险库名称
	Keyword       string `json:"keyword" form:"keyword" example:"todo"`                   // Search keyword // 搜索关键词
	IsRecycle     bool   `json:"isRecycle" form:"isRecycle" example:"false"`              // Is in recycle bin // 是否在回收站
	SearchMode    string `json:"searchMode" form:"searchMode" example:"content"`          // Search mode (path, content) // 搜索模式（路径、内容）
	SearchContent bool   `json:"searchContent" form:"searchContent" example:"true"`       // Whether to search content // 是否搜索内容
	SortBy        string `json:"sortBy" form:"sortBy" example:"mtime"`                    // Sort by field // 排序字段
	SortOrder     string `json:"sortOrder" form:"sortOrder" example:"desc"`               // Sort order // 排序顺序
	Paths         string `json:"paths" form:"paths" example:"note1.md,note2.md"`          // Comma-separated exact path list for share filter // 逗号分隔的精确路径列表，用于分享筛选
}

// NoteHistoryListRequest Note history list request parameters
// NoteHistoryListRequest 笔记历史列表请求参数
type NoteHistoryListRequest struct {
	Vault     string `json:"vault" form:"vault" binding:"required" example:"MyVault"` // Vault name // 保险库名称
	Path      string `json:"path" form:"path" binding:"required" example:"ReadMe.md"` // Note path // 笔记路径
	PathHash  string `json:"pathHash" form:"pathHash" example:"hash123"`              // Path hash // 路径哈希
	IsRecycle bool   `json:"isRecycle" form:"isRecycle" example:"false"`              // Is in recycle bin // 是否在回收站
}

// NoteHistoryRestoreRequest Request parameters for restoring a historical version
// NoteHistoryRestoreRequest 历史版本恢复请求参数
type NoteHistoryRestoreRequest struct {
	Vault     string `json:"vault" form:"vault" binding:"required" example:"MyVault"`   // Vault name // 保险库名称
	HistoryID int64  `json:"historyId" form:"historyId" binding:"required" example:"1"` // History version ID // 历史版本 ID
}

// ---------------- DTO / Response ----------------

// NoteDTO Note data transfer object
// NoteDTO 笔记数据传输对象
type NoteDTO struct {
	ID               int64      `json:"id" form:"id"`                   // Note ID // 笔记 ID
	Action           string     `json:"-" form:"action"`                // Action // 动作
	Path             string     `json:"path" form:"path"`               // Note path // 笔记路径
	PathHash         string     `json:"pathHash" form:"pathHash"`       // Path hash // 路径哈希
	Content          string     `json:"content" form:"content"`         // Note content // 笔记内容
	ContentHash      string     `json:"contentHash" form:"contentHash"` // Content hash // 内容哈希
	Version          int64      `json:"version" form:"version"`         // Version number // 版本号
	Ctime            int64      `json:"ctime" form:"ctime"`             // Creation timestamp in milliseconds // 创建时间戳（毫秒）
	Mtime            int64      `json:"mtime" form:"mtime"`             // Modification timestamp in milliseconds // 修改时间戳（毫秒）
	Size             int64      `json:"size" form:"size"`               // Note size // 笔记大小
	ClientName       string     `json:"clientName"`                     // Client name // 客户端名称
	ClientType       string     `json:"clientType"`                     // Client type // 客户端类型
	ClientVersion    string     `json:"clientVersion"`                  // Client version // 客户端版本
	UpdatedTimestamp int64      `json:"lastTime"`                       // Record update timestamp // 记录更新时间戳
	CommitRevision   string     `json:"-"`                              // Authoritative canonical revision token // 权威规范版本号
	UpdatedAt        timex.Time `json:"updatedAt"`                      // Updated at time // 更新时间
	CreatedAt        timex.Time `json:"createdAt"`                      // Created at time // 创建时间
	Revision         int64      `json:"revision" form:"revision"`       // Concurrency revision for conditional writes // 条件写入使用的版本号
	Unchanged        bool       `json:"-" form:"-"`                     // Set by Delete when record was missing or already deleted (no write happened) // 由 Delete 设置：记录不存在或已是删除状态，本次未写库
}

// NoteNoContentDTO Note DTO without content
// NoteNoContentDTO 不包含内容的笔记 DTO
type NoteNoContentDTO struct {
	ID               int64      `json:"id" form:"id"`                     // Note ID // 笔记 ID
	Action           string     `json:"-" form:"action"`                  // Action // 动作
	Path             string     `json:"path" form:"path"`                 // Note path // 笔记路径
	PathHash         string     `json:"pathHash" form:"pathHash"`         // Path hash // 路径哈希
	Version          int64      `json:"version" form:"version"`           // Version number // 版本号
	Ctime            int64      `json:"ctime" form:"ctime"`               // Creation timestamp in milliseconds // 创建时间戳（毫秒）
	Mtime            int64      `json:"mtime" form:"mtime"`               // Modification timestamp in milliseconds // 修改时间戳（毫秒）
	Size             int64      `json:"size" form:"size"`                 // Note size // 笔记大小
	ClientName       string     `json:"clientName"`                       // Client name // 客户端名称
	ClientType       string     `json:"clientType"`                       // Client type // 客户端类型
	ClientVersion    string     `json:"clientVersion"`                    // Client version // 客户端版本
	UpdatedTimestamp int64      `json:"lastTime" form:"updatedTimestamp"` // Record update timestamp // 记录更新时间戳
	CommitRevision   string     `json:"-"`                                // Authoritative canonical revision token // 权威规范版本号
	UpdatedAt        timex.Time `json:"updatedAt"`                        // Updated at time // 更新时间
	CreatedAt        timex.Time `json:"createdAt"`                        // Created at time // 创建时间
	Revision         int64      `json:"revision" form:"revision"`         // Concurrency revision for conditional writes // 条件写入使用的版本号
}

// NoteConflictData is the payload returned with a rejected conditional write (codes 452/453).
// It describes the note exactly as it is stored now, so a client can reconcile without an
// extra round trip. No field of the rejected request was applied.
// NoteConflictData 是条件写入被拒绝时（452/453）返回的数据，描述笔记当前的真实状态，便于
// 客户端直接比对；被拒绝的请求没有写入任何字段。
type NoteConflictData struct {
	Path        string `json:"path"`        // Note path // 笔记路径
	Revision    int64  `json:"revision"`    // Current revision to retry with // 当前版本号（重试时使用）
	ContentHash string `json:"contentHash"` // Current content hash // 当前内容哈希
	Mtime       int64  `json:"mtime"`       // Current modification timestamp // 当前修改时间戳
	Deleted     bool   `json:"deleted"`     // True when the note is in the recycle bin // 笔记是否在回收站
	Content     string `json:"content"`     // Current content; omitted (empty) when Deleted is true // 当前内容；Deleted 为 true 时为空
}

// NoteReplaceResponse response for replace operation
// NoteReplaceResponse 替换操作响应
type NoteReplaceResponse struct {
	MatchCount int      `json:"matchCount"` // Number of matches found // 匹配数量
	Note       *NoteDTO `json:"note"`       // Updated note data // 更新后的笔记数据
}

// NoteLinkItem represents a link in backlinks/outlinks response
// NoteLinkItem 代表反向链接/出链响应中的链接项
type NoteLinkItem struct {
	Path     string `json:"path"`               // Target path // 目标路径
	LinkText string `json:"linkText,omitempty"` // Raw link text (optional) // 原始链接文本（可选）
	Context  string `json:"context,omitempty"`  // Text context around link // 链接文本上下文
	IsEmbed  bool   `json:"isEmbed"`            // Is it an embed (![[...]]) // 是否为嵌入
}

// NoteWithFileLinksResponse Note response structure with file links
// NoteWithFileLinksResponse 带有文件链接的笔记响应结构体
type NoteWithFileLinksResponse struct {
	ID               int64             `json:"-"`           // Note ID // 笔记 ID
	Path             string            `json:"path"`        // Note path // 笔记路径
	PathHash         string            `json:"pathHash"`    // Path hash // 路径哈希
	Content          string            `json:"content"`     // Note content // 笔记内容
	ContentHash      string            `json:"contentHash"` // Content hash // 内容哈希
	FileLinks        map[string]string `json:"fileLinks"`   // Map of file link to actual path // 文件链接到实际路径的映射
	Version          int64             `json:"version"`     // Version number // 版本号
	Revision         int64             `json:"revision"`    // Concurrency revision for conditional writes // 条件写入使用的版本号
	Ctime            int64             `json:"ctime"`       // Creation timestamp // 创建时间戳
	Mtime            int64             `json:"mtime"`       // Modification timestamp // 修改时间戳
	UpdatedTimestamp int64             `json:"lastTime"`    // Record update timestamp // 记录更新时间戳
	UpdatedAt        interface{}       `json:"updatedAt"`   // Updated at time // 更新时间
	CreatedAt        interface{}       `json:"createdAt"`   // Created at time // 创建时间
}

// NoteHistoryDTO Note history data transfer object
// NoteHistoryDTO 笔记历史数据传输对象
type NoteHistoryDTO struct {
	ID            int64                 `json:"id" form:"id"`                       // History entry ID // 历史项 ID
	NoteID        int64                 `json:"noteId" form:"noteId"`               // Associated note ID // 笔记 ID
	VaultID       int64                 `json:"vaultId" form:"vaultId"`             // Associated vault ID // 保险库 ID
	Path          string                `json:"path" form:"path"`                   // Note path at that time // 当时的笔记路径
	Diffs         []diffmatchpatch.Diff `json:"diffs" swaggertype:"array,object"`   // Text differences // 文本差异内容
	Content       string                `json:"content" form:"content"`             // Full historical content // 完整历史内容
	ContentHash   string                `json:"contentHash" form:"contentHash"`     // Content hash // 内容哈希
	ClientName    string                `json:"clientName" form:"clientName"`       // Client that made changes // 产生变更的客户端
	ClientType    string                `json:"clientType" form:"clientType"`       // Client type // 客户端类型
	ClientVersion string                `json:"clientVersion" form:"clientVersion"` // Client version // 客户端版本
	Version       int64                 `json:"version" form:"version"`             // Historical version number // 历史版本号
	CreatedAt     timex.Time            `json:"createdAt" form:"createdAt"`         // Creation time of this version // 此版本的创建时间
}

// NoteHistoryNoContentDTO Note history DTO without content
// NoteHistoryNoContentDTO 不包含内容的笔记历史 DTO
type NoteHistoryNoContentDTO struct {
	ID            int64      `json:"id" form:"id"`                       // History entry ID // 历史项 ID
	NoteID        int64      `json:"noteId" form:"noteId"`               // Associated note ID // 笔记 ID
	VaultID       int64      `json:"vaultId" form:"vaultId"`             // Associated vault ID // 保险库 ID
	Path          string     `json:"path" form:"path"`                   // Note path at that time // 当时的笔记路径
	ClientName    string     `json:"clientName" form:"clientName"`       // Client that made changes // 产生变更的客户端
	ClientType    string     `json:"clientType" form:"clientType"`       // Client type // 客户端类型
	ClientVersion string     `json:"clientVersion" form:"clientVersion"` // Client version // 客户端版本
	Version       int64      `json:"version" form:"version"`             // Historical version number // 历史版本号
	CreatedAt     timex.Time `json:"createdAt" form:"createdAt"`         // Creation time of this version // 此版本的创建时间
}
