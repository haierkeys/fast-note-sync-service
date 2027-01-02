package dto

// FolderSyncEndMessage defines the folder sync end message structure
// FolderSyncEndMessage 定义文件夹同步结束的消息结构
type FolderSyncEndMessage struct {
	LastTime        int64 `json:"lastTime" example:"1700000000"` // Current sync update time // 本次同步更新时间
	NeedModifyCount int64 `json:"needModifyCount" example:"3"`   // Number of folders needing modification // 需要修改的文件夹数量
	NeedDeleteCount int64 `json:"needDeleteCount" example:"0"`   // Number of folders needing deletion // 需要删除的文件夹数量
}

// FolderSyncRenameMessage message structure for folder rename during sync
// FolderSyncRenameMessage 同步过程中文件夹重命名的消息结构
type FolderSyncRenameMessage struct {
	Path             string `json:"path" form:"path" binding:"required" example:"NewFolder"` // New path // 新路径
	PathHash         string `json:"pathHash" form:"pathHash" example:"nfhash123"`            // New path hash // 新路径哈希
	Ctime            int64  `json:"ctime" form:"ctime" example:"1700000000"`                 // Creation timestamp // 创建时间戳
	Mtime            int64  `json:"mtime" form:"mtime" example:"1700000000"`                 // Modification timestamp // 修改时间戳
	OldPath          string `json:"oldPath" form:"oldPath" example:"OldFolder"`              // Old path // 旧路径
	OldPathHash      string `json:"oldPathHash" form:"oldPathHash" example:"ofhash456"`      // Old path hash // 旧路径哈希
	UpdatedTimestamp int64  `json:"lastTime" form:"updatedTimestamp" example:"1700000000"`   // Record update timestamp // 记录更新时间戳
	Revision         string `json:"revision,omitempty"`                                      // Authoritative canonical revision token // 权威规范版本号
}

// FolderSyncDeleteMessage message structure for folder deletion during sync
// FolderSyncDeleteMessage 同步期间文件夹删除的消息结构
type FolderSyncDeleteMessage struct {
	Path             string `json:"path" form:"path" example:"DeletedFolder"`              // Folder path // 文件夹路径
	PathHash         string `json:"pathHash" form:"pathHash" example:"dfhash789"`          // Path hash // 路径哈希值
	Ctime            int64  `json:"ctime" form:"ctime" example:"1700000000"`               // Creation timestamp // 创建时间戳
	Mtime            int64  `json:"mtime" form:"mtime" example:"1700000000"`               // Modification timestamp // 修改时间戳
	UpdatedTimestamp int64  `json:"lastTime" form:"updatedTimestamp" example:"1700000000"` // Record update timestamp // 记录更新时间戳
}

// FolderSyncModifyMessage message content for folder modification or creation during sync
// FolderSyncModifyMessage 同步期间文件夹修改或创建的消息内容
type FolderSyncModifyMessage struct {
	Path             string `json:"path" form:"path" example:"Projects"`                   // Folder path // 文件夹路径
	PathHash         string `json:"pathHash" form:"pathHash" example:"fhash123"`           // Path hash // 路径哈希值
	Ctime            int64  `json:"ctime" form:"ctime" example:"1700000000"`               // Creation timestamp // 创建时间戳
	Mtime            int64  `json:"mtime" form:"mtime" example:"1700000000"`               // Modification timestamp // 修改时间戳
	UpdatedTimestamp int64  `json:"lastTime" form:"updatedTimestamp" example:"1700000000"` // Record update timestamp // 记录更新时间戳
	Revision         string `json:"revision,omitempty"`                                    // Authoritative canonical revision token // 权威规范版本号
}

// FolderModifyAckMessage folder modify operation ACK
// FolderModifyAckMessage 文件夹修改操作 ACK
type FolderModifyAckMessage struct {
	LastTime int64  `json:"lastTime"` // Server write timestamp // 服务端写入时间戳
	Path     string `json:"path"`     // Folder path // 文件夹路径
	PathHash string `json:"pathHash"` // Path hash // 路径哈希值
	// ClientOpID opaque client operation identifier echoed back in matching ACK; optional
	// ClientOpID 客户端操作 ID，在对应 ACK 中原样回显；可选字段
	ClientOpID string `json:"clientOpId,omitempty"`
	Revision   string `json:"revision,omitempty"`
}

// FolderRenameAckMessage folder rename operation ACK
// FolderRenameAckMessage 文件夹重命名操作 ACK
type FolderRenameAckMessage struct {
	LastTime int64  `json:"lastTime"` // Server write timestamp // 服务端写入时间戳
	Path     string `json:"path"`     // New folder path // 文件夹新路径
	PathHash string `json:"pathHash"` // Path hash // 路径哈希值
	// ClientOpID opaque client operation identifier echoed back in matching ACK; optional
	// ClientOpID 客户端操作 ID，在对应 ACK 中原样回显；可选字段
	ClientOpID string `json:"clientOpId,omitempty"`
	Revision   string `json:"revision,omitempty"`
}

// FolderDeleteAckMessage folder delete operation ACK
// FolderDeleteAckMessage 文件夹删除操作 ACK
type FolderDeleteAckMessage struct {
	LastTime int64  `json:"lastTime"` // Server write timestamp // 服务端写入时间戳
	Path     string `json:"path"`     // Folder path // 文件夹路径
	PathHash string `json:"pathHash"` // Path hash // 路径哈希值
	// ClientOpID opaque client operation identifier echoed back in matching ACK; optional
	// ClientOpID 客户端操作 ID，在对应 ACK 中原样回显；可选字段
	ClientOpID string `json:"clientOpId,omitempty"`
	Revision   string `json:"revision,omitempty"`
}
