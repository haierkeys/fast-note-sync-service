package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/google/uuid"
)

// UpgradeProgress is safe to expose to administrators. Paths and download URLs stay private.
// 管理员可见的升级快照，不包含服务器路径或下载地址。
type UpgradeProgress struct {
	ID          string `json:"id"`
	Phase       string `json:"phase"`
	Version     string `json:"version"`
	Downloaded  int64  `json:"downloaded"`
	Total       int64  `json:"total"`
	Cancellable bool   `json:"cancellable"`
	Message     string `json:"message,omitempty"`
}

// UpgradeTracker serializes cancellation and handoff to the process supervisor.
// 每个应用实例共享一个升级任务，取消与交给进程管理器互斥。
type UpgradeTracker struct {
	mu     sync.Mutex
	state  UpgradeProgress
	cancel context.CancelFunc
	binary string
}

func (u *UpgradeTracker) snapshotLocked() UpgradeProgress {
	if u.state.Phase == "" {
		return UpgradeProgress{Phase: "idle", Version: strings.TrimPrefix(Version, "v")}
	}
	return u.state
}

func (u *UpgradeTracker) Snapshot() UpgradeProgress {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.snapshotLocked()
}

// ClearTerminal clears a finished failed/cancelled state back to idle.
// 在确认当前已是最新版本后清理历史失败/取消快照，避免轮询覆写状态。
func (u *UpgradeTracker) ClearTerminal() {
	u.mu.Lock()
	defer u.mu.Unlock()
	if !u.state.Cancellable && u.state.Phase != "restarting" {
		u.state = UpgradeProgress{}
	}
}

func (u *UpgradeTracker) Start(version string, cancel context.CancelFunc) (UpgradeProgress, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.state.Cancellable || u.state.Phase == "restarting" {
		return u.state, false
	}
	u.state = UpgradeProgress{ID: uuid.NewString(), Version: version, Phase: "preparing", Cancellable: true}
	u.cancel = cancel
	return u.state, true
}

func (u *UpgradeTracker) Cancel(id string) (UpgradeProgress, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if id == "" || id != u.state.ID || !u.state.Cancellable {
		return u.snapshotLocked(), false
	}
	u.state.Phase, u.state.Cancellable = "cancelled", false
	u.cancel()
	u.cancel = nil
	return u.state, true
}

// Ignore late writes from an earlier download after cancellation and retry.
// 取消后允许重新发起，忽略旧任务迟到的更新。
func (u *UpgradeTracker) Download(id string, downloaded, total int64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.state.ID == id && u.state.Cancellable {
		u.state.Phase = "downloading"
		u.state.Downloaded, u.state.Total = downloaded, max(total, 0)
	}
}

func (u *UpgradeTracker) Extract(id string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.state.ID == id && u.state.Cancellable {
		u.state.Phase = "extracting"
	}
}

func (u *UpgradeTracker) Fail(id, message string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.state.ID == id && u.state.Cancellable {
		u.state.Phase, u.state.Message, u.state.Cancellable = "failed", message, false
		u.cancel = nil
	}
}

// Once handed off, the supervisor owns the temporary binary and cancellation must fail.
// 一旦移交，临时文件归进程管理器所有，不能再取消。
func (u *UpgradeTracker) Handoff(id, binary string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.state.ID != id || !u.state.Cancellable || u.state.Phase != "extracting" {
		return false
	}
	u.state.Phase, u.state.Cancellable = "restarting", false
	u.cancel, u.binary = nil, binary
	return true
}

// ReplacementFailed runs when the old process stays online after a failed replacement.
// 替换失败且旧进程仍在线时，清理本次升级目录并允许重试。
func (u *UpgradeTracker) ReplacementFailed(binary string) {
	u.mu.Lock()
	if u.state.Phase != "restarting" || u.binary != binary {
		u.mu.Unlock()
		return
	}
	u.state.Phase, u.state.Message, u.binary = "failed", "Could not replace the server executable", ""
	id := u.state.ID
	u.mu.Unlock()
	if dir := filepath.Dir(binary); filepath.Base(dir) == id {
		_ = os.RemoveAll(dir)
	}
}
