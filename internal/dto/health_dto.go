package dto

// HealthIntegrityEventDTO intentionally excludes server error text, PID and storage paths.
// 公开接口不包含内部错误、进程号或本地路径。
type HealthIntegrityEventDTO struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	Severity  string `json:"severity"`
	CreatedAt string `json:"createdAt"`
	Message   string `json:"message"`
}

// HealthIntegrityDTO reports restart history separately from live readiness.
// 运行历史独立于当前数据库可用性。
type HealthIntegrityDTO struct {
	Status              string                    `json:"status"`
	Available           bool                      `json:"available"`
	RunningSince        string                    `json:"runningSince,omitempty"`
	LastCleanShutdownAt string                    `json:"lastCleanShutdownAt,omitempty"`
	Events              []HealthIntegrityEventDTO `json:"events"`
}
