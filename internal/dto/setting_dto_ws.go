package dto

// SettingSyncModifyMessage message content for setting modification or creation during sync
// 同步期间配置修改或创建的消息内容
type SettingSyncModifyMessage struct {
	Vault            string `json:"vault" form:"vault" example:"MyVault"`                  // Vault name // 保险库名称
	Path             string `json:"path" form:"path" example:"User/Theme"`                 // Setting path // 配置路径
	PathHash         string `json:"pathHash" form:"pathHash" example:"shash123"`           // Path hash // 路径哈希值
	Content          string `json:"content" form:"content" example:"dark"`                 // Setting content // 配置内容
	ContentHash      string `json:"contentHash" form:"contentHash" example:"chash456"`     // Content hash // 内容哈希
	Ctime            int64  `json:"ctime" form:"ctime" example:"1700000000"`               // Creation timestamp // 创建时间戳
	Mtime            int64  `json:"mtime" form:"mtime" example:"1700000000"`               // Modification timestamp // 修改时间戳
	UpdatedTimestamp int64  `json:"lastTime" form:"updatedTimestamp" example:"1700000000"` // Record update timestamp // 记录更新时间戳
	Revision         string `json:"revision,omitempty"`                                    // Authoritative canonical revision token // 权威规范版本号
}

// SettingSyncEndMessage defines the setting sync end message structure
// SettingSyncEndMessage 定义配置同步结束的消息结构
type SettingSyncEndMessage struct {
	LastTime           int64 `json:"lastTime" form:"lastTime" example:"1700000000"`            // Last sync time // 最后同步时间
	NeedUploadCount    int64 `json:"needUploadCount" form:"needUploadCount" example:"3"`       // Number of settings needing upload // 需要上传的数量
	NeedModifyCount    int64 `json:"needModifyCount" form:"needModifyCount" example:"1"`       // Number of settings needing modification // 需要修改的数量
	NeedSyncMtimeCount int64 `json:"needSyncMtimeCount" form:"needSyncMtimeCount" example:"1"` // Number of settings needing mtime sync // 需要同步修改时间的数量
	NeedDeleteCount    int64 `json:"needDeleteCount" form:"needDeleteCount" example:"0"`       // Number of settings needing deletion // 需要删除的数量
}

// SettingSyncNeedUploadMessage defines the message structure informing client that setting upload is needed during sync
// SettingSyncNeedUploadMessage 同步期间服务端通知客户端需要上传配置的消息结构
type SettingSyncNeedUploadMessage struct {
	Path string `json:"path" form:"path" example:"User/Theme"` // Setting path // 配置路径
}

// SettingSyncMtimeMessage defines the message structure for setting modification time sync during sync
// SettingSyncMtimeMessage 同步期间配置元数据更新消息结构
type SettingSyncMtimeMessage struct {
	Path             string `json:"path" form:"path" example:"User/Theme"`                 // Setting path // 配置路径
	Ctime            int64  `json:"ctime" form:"ctime" example:"1700000000"`               // Creation timestamp // 创建时间戳
	Mtime            int64  `json:"mtime" form:"mtime" example:"1700000000"`               // Modification timestamp // 修改时间戳
	UpdatedTimestamp int64  `json:"lastTime" form:"updatedTimestamp" example:"1700000000"` // Record update timestamp // 记录更新时间戳
	Revision         string `json:"revision,omitempty"`                                    // Authoritative canonical revision token // 权威规范版本号
}

// SettingSyncDeleteMessage defines the message structure for setting deletion during sync
// SettingSyncDeleteMessage 同步期间配置删除的消息结构
type SettingSyncDeleteMessage struct {
	Path             string `json:"path" form:"path" example:"DeletedSetting"`             // Setting path // 配置路径
	PathHash         string `json:"pathHash" form:"pathHash" example:"shash789"`           // Path hash // 路径哈希值
	Ctime            int64  `json:"ctime" form:"ctime" example:"1700000000"`               // Creation timestamp // 创建时间戳
	Mtime            int64  `json:"mtime" form:"mtime" example:"1700000000"`               // Modification timestamp // 修改时间戳
	UpdatedTimestamp int64  `json:"lastTime" form:"updatedTimestamp" example:"1700000000"` // Record update timestamp // 记录更新时间戳
	Revision         string `json:"revision,omitempty"`                                    // Authoritative canonical revision token // 权威规范版本号
}

// SettingModifyAckMessage setting modify operation ACK
// SettingModifyAckMessage 配置修改操作 ACK
type SettingModifyAckMessage struct {
	LastTime int64  `json:"lastTime"` // Server write timestamp // 服务端写入时间戳
	Path     string `json:"path"`     // Setting path // 配置路径
	PathHash string `json:"pathHash"` // Path hash // 路径哈希值
	// ClientOpID opaque client operation identifier echoed back in matching ACK; optional
	// ClientOpID 客户端操作 ID，在对应 ACK 中原样回显；可选字段
	ClientOpID string `json:"clientOpId,omitempty"`
	Revision   string `json:"revision,omitempty"`
}

// SettingDeleteAckMessage setting delete operation ACK
// SettingDeleteAckMessage 配置删除操作 ACK
type SettingDeleteAckMessage struct {
	LastTime int64  `json:"lastTime"` // Server write timestamp // 服务端写入时间戳
	Path     string `json:"path"`     // Setting path // 配置路径
	PathHash string `json:"pathHash"` // Path hash // 路径哈希值
	// ClientOpID opaque client operation identifier echoed back in matching ACK; optional
	// ClientOpID 客户端操作 ID，在对应 ACK 中原样回显；可选字段
	ClientOpID string `json:"clientOpId,omitempty"`
	Revision   string `json:"revision,omitempty"`
}
