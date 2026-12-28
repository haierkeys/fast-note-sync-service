package service

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"go.uber.org/zap"
)

const (
	healthEventLimit = 32
	healthStateLimit = 256 << 10
)

// HealthService records advisory restart history for one server per data directory.
// 每个数据目录由单个服务实例维护运行标记和有限的历史记录。
type HealthService interface {
	Start() error
	MarkCleanShutdown() error
	RecordDatabaseError()
	Snapshot() *dto.HealthIntegrityDTO
}

type healthRunMarker struct {
	StartedAt time.Time `json:"startedAt"`
}

type healthEvent struct {
	ID        string    `json:"id"`
	Type      string    `json:"type"`
	CreatedAt time.Time `json:"createdAt"`
}

type healthState struct {
	Running             *healthRunMarker `json:"running,omitempty"`
	Events              []healthEvent    `json:"events,omitempty"`
	LastSeenAt          time.Time        `json:"lastSeenAt,omitzero"`
	LastCleanShutdownAt time.Time        `json:"lastCleanShutdownAt,omitzero"`
}

type healthService struct {
	mu        sync.RWMutex
	dir       string
	logger    *zap.Logger
	state     healthState
	started   bool
	available bool
}

func NewHealthService(dir string, logger *zap.Logger) HealthService {
	if logger == nil {
		logger = zap.NewNop()
	}
	return &healthService{dir: dir, logger: logger}
}

// Only fixed event descriptions are exposed by the public health endpoint.
// 公开接口只返回固定文案，不回显状态文件中的自由文本。
var healthMessages = map[string]string{
	"unclean_shutdown":     "Service exited without a clean shutdown",
	"clock_rollback":       "System clock moved backwards since the previous run",
	"health_state_corrupt": "Integrity history could not be read",
	"database_error":       "Database health check failed",
}

func (state *healthState) add(kind string, now time.Time) {
	state.Events = append(state.Events, healthEvent{ID: uuid.NewString(), Type: kind, CreatedAt: now})
	if n := len(state.Events); n > healthEventLimit {
		state.Events = state.Events[n-healthEventLimit:]
	}
	state.LastSeenAt = now
}

func (s *healthService) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started {
		return nil
	}
	s.available = false
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	var state healthState
	now := time.Now().UTC()
	file, err := os.Open(filepath.Join(s.dir, "state.json"))
	if err == nil {
		raw, readErr := io.ReadAll(io.LimitReader(file, healthStateLimit+1))
		_ = file.Close()
		if readErr != nil {
			return readErr
		}
		if len(raw) > healthStateLimit || json.Unmarshal(raw, &state) != nil || state.LastSeenAt.IsZero() {
			state = healthState{}
			state.add("health_state_corrupt", now)
			s.logger.Warn("Integrity history is unreadable, restarting the event history")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// Normalize earlier versions' event IDs which could contain the process ID.
	// 旧版本事件编号可能含进程号，首次读取时转换为不透明编号。
	if n := len(state.Events); n > healthEventLimit {
		state.Events = state.Events[n-healthEventLimit:]
	}
	for i := range state.Events {
		if uuid.Validate(state.Events[i].ID) != nil {
			state.Events[i].ID = uuid.NewString()
		}
	}

	if now.Add(5 * time.Minute).Before(state.LastSeenAt) {
		state.add("clock_rollback", now)
		s.logger.Warn("System clock moved backwards since the previous run")
	}
	if state.Running != nil {
		state.add("unclean_shutdown", now)
		s.logger.Warn("Previous service run did not shut down cleanly")
	}
	state.Running = &healthRunMarker{StartedAt: now}
	state.LastSeenAt = now
	if err := s.write(&state); err != nil {
		return err
	}
	s.state = state
	s.started = true
	s.available = true
	return nil
}

func (s *healthService) MarkCleanShutdown() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.started {
		return nil
	}
	next := s.state
	next.Running = nil
	next.LastSeenAt = time.Now().UTC()
	next.LastCleanShutdownAt = next.LastSeenAt
	if err := s.write(&next); err != nil {
		s.available = false
		return err
	}
	s.state = next
	s.started = false
	s.available = true
	return nil
}

func (s *healthService) RecordDatabaseError() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.started {
		return
	}
	now := time.Now().UTC()
	for _, event := range s.state.Events {
		if age := now.Sub(event.CreatedAt); event.Type == "database_error" && age >= 0 && age < 10*time.Minute {
			return
		}
	}
	s.state.add("database_error", now)
	err := s.write(&s.state)
	s.available = err == nil
	if err != nil {
		s.logger.Warn("Could not persist health event", zap.Error(err))
	}
}

func (s *healthService) Snapshot() *dto.HealthIntegrityDTO {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := &dto.HealthIntegrityDTO{
		Status: "healthy", Available: s.available,
		Events: make([]dto.HealthIntegrityEventDTO, 0, len(s.state.Events)),
	}
	if s.state.Running != nil {
		result.RunningSince = s.state.Running.StartedAt.Format(time.RFC3339)
	}
	if !s.state.LastCleanShutdownAt.IsZero() {
		result.LastCleanShutdownAt = s.state.LastCleanShutdownAt.Format(time.RFC3339)
	}
	for i := len(s.state.Events) - 1; i >= 0; i-- {
		event := s.state.Events[i]
		message, ok := healthMessages[event.Type]
		if !ok || event.CreatedAt.IsZero() {
			continue
		}
		severity := "warning"
		if event.Type == "database_error" {
			severity = "error"
		}
		result.Events = append(result.Events, dto.HealthIntegrityEventDTO{
			ID: event.ID, Type: event.Type, CreatedAt: event.CreatedAt.Format(time.RFC3339),
			Severity: severity, Message: message,
		})
	}
	if !result.Available {
		result.Status = "unknown"
	} else if len(result.Events) > 0 {
		result.Status = "risk"
	}
	return result
}

// Replace atomically from a private temporary file on the same volume.
// 在同目录写入私有临时文件，落盘后原子替换。
func (s *healthService) write(state *healthState) error {
	f, err := os.CreateTemp(s.dir, "state-*.tmp")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if err := json.NewEncoder(f).Encode(state); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(name, filepath.Join(s.dir, "state.json"))
}
