// Package dto Defines data transfer objects (request parameters and response structs)
// Package dto 定义数据传输对象（请求参数和响应结构体）
package dto

import "github.com/haierkeys/fast-note-sync-service/pkg/timex"

// SettingUpdateCheckRequest Client request parameters for checking setting updates
// 客户端检查更新请求参数
type SettingUpdateCheckRequest struct {
	Vault       string `json:"vault" form:"vault" binding:"required" example:"MyVault"`       // Vault name // 保险库名称
	Path        string `json:"path" form:"path" binding:"required" example:"User/Theme"`      // Setting path // 配置路径
	PathHash    string `json:"pathHash" form:"pathHash" binding:"required" example:"hash123"` // Path hash // 路径哈希
	ContentHash string `json:"contentHash" form:"contentHash" example:"chash456"`             // Content hash // 内容哈希
	Ctime       int64  `json:"ctime" form:"ctime" binding:"required" example:"1700000000"`    // Creation timestamp // 创建时间戳
	Mtime       int64  `json:"mtime" form:"mtime" binding:"required" example:"1700000000"`    // Modification timestamp // 修改时间戳
}

// SettingModifyOrCreateRequest Request parameters for creating or modifying settings
// 修改或创建配置参数
type SettingModifyOrCreateRequest struct {
	Vault       string `json:"vault" form:"vault" binding:"required" example:"MyVault"`  // Vault name // 保险库名称
	Path        string `json:"path" form:"path" binding:"required" example:"User/Theme"` // Setting path // 配置路径
	PathHash    string `json:"pathHash" form:"pathHash" example:"hash123"`               // Path hash // 路径哈希
	Content     string `json:"content" form:"content" example:"dark"`                    // Setting content // 配置内容
	ContentHash string `json:"contentHash" form:"contentHash" example:"chash456"`        // Content hash // 内容哈希
	Ctime       int64  `json:"ctime" form:"ctime" example:"1700000000"`                  // Creation timestamp // 创建时间戳
	Mtime       int64  `json:"mtime" form:"mtime" example:"1700000000"`                  // Modification timestamp // 修改时间戳
	Context     string `json:"context" form:"context" example:"ctx123"`                  // Context // 同步上下文
	// ClientOpID opaque client operation identifier echoed back in matching ACK; optional
	// ClientOpID 客户端操作 ID，在对应 ACK 中原样回显；可选字段
	ClientOpID string `json:"clientOpId,omitempty"`
}

// SettingDeleteRequest Parameters for deleting settings
// 删除配置参数
type SettingDeleteRequest struct {
	Vault    string `json:"vault" form:"vault" binding:"required" example:"MyVault"`  // Vault name // 保险库名称
	Path     string `json:"path" form:"path" binding:"required" example:"User/Theme"` // Setting path // 配置路径
	PathHash string `json:"pathHash" form:"pathHash" example:"hash123"`               // Path hash // 路径哈希
	Context  string `json:"context" form:"context" example:"ctx123"`                  // Context // 同步上下文
	// ClientOpID opaque client operation identifier echoed back in matching ACK; optional
	// ClientOpID 客户端操作 ID，在对应 ACK 中原样回显；可选字段
	ClientOpID string `json:"clientOpId,omitempty"`
}

// SettingClearRequest Parameters for clearing settings
// 清除配置参数
type SettingClearRequest struct {
	Vault string `json:"vault" form:"vault" binding:"required" example:"MyVault"` // Vault name // 保险库名称
}

// SettingListRequest Parameters for listing settings
// 获取配置列表参数
type SettingListRequest struct {
	Vault   string `json:"vault" form:"vault" binding:"required" example:"MyVault"` // Vault name // 保险库名称
	Keyword string `json:"keyword" form:"keyword" example:"User/"`                  // Keyword // 关键词
}

// SettingRenameRequest Parameters for renaming settings
// 重命名配置参数
type SettingRenameRequest struct {
	Vault       string `json:"vault" form:"vault" binding:"required" example:"MyVault"`      // Vault name // 保险库名称
	OldPath     string `json:"oldPath" form:"oldPath" binding:"required" example:"Old/Path"` // Old path // 旧路径
	OldPathHash string `json:"oldPathHash" form:"oldPathHash" example:"oldhash123"`          // Old path hash // 旧路径哈希
	NewPath     string `json:"newPath" form:"newPath" binding:"required" example:"New/Path"` // New path // 新路径
	NewPathHash string `json:"newPathHash" form:"newPathHash" example:"newhash456"`          // New path hash // 新路径哈希
}

// SettingGetRequest Parameters for retrieving a single setting
// 获取单条配置参数
type SettingGetRequest struct {
	Vault    string `json:"vault" form:"vault" binding:"required" example:"MyVault"` // Vault name // 保险库名称
	Path     string `json:"path" form:"path" example:"User/Theme"`                   // Setting path // 配置路径
	PathHash string `json:"pathHash" form:"pathHash" example:"hash123"`              // Path hash // 路径哈希
}

// SettingSyncCheckRequest Parameters for checking synchronization of a single setting
// 单条同步检查参数
type SettingSyncCheckRequest struct {
	Path        string `json:"path" form:"path" example:"User/Theme"`                         // Setting path // 配置路径
	PathHash    string `json:"pathHash" form:"pathHash" binding:"required" example:"hash123"` // Path hash // 路径哈希
	ContentHash string `json:"contentHash" form:"contentHash" example:"chash456"`             // Content hash // 内容哈希
	Mtime       int64  `json:"mtime" form:"mtime" binding:"required" example:"1700000000"`    // Modification timestamp // 修改时间戳
}

// SettingSyncDelSetting Parameters for deleting sets during sync
// 同步删除配置参数
type SettingSyncDelSetting struct {
	Path     string `json:"path" form:"path" binding:"required" example:"DeletedSetting"`   // Setting path // 配置路径
	PathHash string `json:"pathHash" form:"pathHash" binding:"required" example:"dhash789"` // Path hash // 路径哈希
}

// SettingSyncRequest Synchronization request parameters
// 同步请求参数
type SettingSyncRequest struct {
	Context         string                    `json:"context" form:"context" example:"task123"`                // Context // 上下文
	Vault           string                    `json:"vault" form:"vault" binding:"required" example:"MyVault"` // Vault name // 保险库名称
	LastTime        int64                     `json:"lastTime" form:"lastTime" example:"1700000000"`           // Last sync time // 最后同步时间
	Cover           bool                      `json:"cover" form:"cover" example:"false"`                      // Whether to cover existing // 是否覆盖现有配置
	BatchIndex      int                       `json:"batchIndex" form:"batchIndex" example:"0"`                // Current batch index (0-based) // 当前批次索引（0 起）
	TotalBatches    int                       `json:"totalBatches" form:"totalBatches" example:"1"`            // Total batch count // 总批次数
	Settings        []SettingSyncCheckRequest `json:"settings" form:"settings"`                                // Settings to check // 待检查配置列表
	DelSettings     []SettingSyncDelSetting   `json:"delSettings" form:"delSettings"`                          // Settings to delete // 待删除配置列表
	MissingSettings []SettingSyncDelSetting   `json:"missingSettings" form:"missingSettings"`                  // Missing settings // 缺失配置列表
}

// ---------------- DTO / Response ----------------

// SettingDTO Setting data transfer object
// SettingDTO 配置数据传输对象
type SettingDTO struct {
	Revision         string     `json:"revision,omitempty"`
	ID               int64      `json:"id" form:"id"`                     // Setting ID // 配置 ID
	Action           string     `json:"-" form:"action"`                  // Action // 动作
	Path             string     `json:"path" form:"path"`                 // Setting path // 配置路径
	PathHash         string     `json:"pathHash" form:"pathHash"`         // Path hash // 路径哈希值
	Content          string     `json:"content" form:"content"`           // Setting content // 配置内容
	ContentHash      string     `json:"contentHash" form:"contentHash"`   // Content hash // 内容哈希
	Ctime            int64      `json:"ctime" form:"ctime"`               // Creation timestamp // 创建时间戳
	Mtime            int64      `json:"mtime" form:"mtime"`               // Modification timestamp // 修改时间戳
	UpdatedTimestamp int64      `json:"lastTime" form:"updatedTimestamp"` // Record update timestamp // 记录更新时间戳
	UpdatedAt        timex.Time `json:"updatedAt"`                        // Updated at time // 更新时间
	CreatedAt        timex.Time `json:"createdAt"`                        // Created at time // 创建时间
	Unchanged        bool       `json:"-" form:"-"`                       // Set by Delete when record was missing or already deleted (no write happened) // 由 Delete 设置：记录不存在或已是删除状态，本次未写库
}
