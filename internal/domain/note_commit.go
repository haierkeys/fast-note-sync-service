package domain

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

const (
	// ConflictInlineContentLimit caps note/setting content inlined into a PreconditionError
	// snapshot. Larger texts set ContentOmitted=true so clients fetch via RePush/REST.
	ConflictInlineContentLimit = 256 * 1024
)

var (
	ErrOperationReused = errors.New("operation ID reused with a different payload")
	ErrPrecondition    = errors.New("note revision changed")
)

// PreconditionError wraps ErrPrecondition with authoritative server state so clients
// never have to guess why a conditional commit or structural command was rejected.
type PreconditionError struct {
	Cause          string `json:"cause"`
	Kind           string `json:"kind"`
	Path           string `json:"path"`
	PathHash       string `json:"pathHash,omitempty"`
	Exists         bool   `json:"exists"`
	Deleted        bool   `json:"deleted"`
	Revision       string `json:"revision,omitempty"`
	LastTime       int64  `json:"lastTime,omitempty"`
	Mtime          int64  `json:"mtime,omitempty"`
	Ctime          int64  `json:"ctime,omitempty"`
	Size           int64  `json:"size,omitempty"`
	ContentHash    string `json:"contentHash,omitempty"`
	Content        string `json:"content,omitempty"`
	ContentOmitted bool   `json:"contentOmitted,omitempty"`
}

func (e *PreconditionError) Error() string {
	if e == nil || e.Cause == "" {
		return ErrPrecondition.Error()
	}
	return ErrPrecondition.Error() + ": " + e.Cause
}

func (e *PreconditionError) Unwrap() error {
	return ErrPrecondition
}

// ResourceHead describes the authoritative current state and canonical revision of a single path.
type ResourceHead struct {
	ByteHash    string `json:"byteHash,omitempty"`
	Path        string `json:"path"`
	PathHash    string `json:"pathHash"`
	Exists      bool   `json:"exists"`
	Deleted     bool   `json:"deleted"`
	Revision    string `json:"revision"`
	LastTime    int64  `json:"lastTime,omitempty"`
	Mtime       int64  `json:"mtime,omitempty"`
	Ctime       int64  `json:"ctime,omitempty"`
	Size        int64  `json:"size,omitempty"`
	ContentHash string `json:"contentHash,omitempty"`
}

type NoteCommitRepository interface {
	CommitNote(ctx context.Context, uid int64, opID, expected string, note Note) (result *Note, replay bool, err error)
}

// TombstoneRevision encodes the canonical revision token of a soft-deleted resource row.
func TombstoneRevision(updatedTimestamp int64) string {
	return fmt.Sprintf("deleted:%d", updatedTimestamp)
}

// ParseTombstoneRevision parses a "deleted:<positive-int64>" revision token.
func ParseTombstoneRevision(rev string) (int64, bool) {
	raw, ok := strings.CutPrefix(rev, "deleted:")
	if !ok || raw == "" {
		return 0, false
	}
	ts, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || ts <= 0 || strconv.FormatInt(ts, 10) != raw {
		return 0, false
	}
	return ts, true
}

// ReadNoteRevision binds a write to the last state actually observed by a client.
// The server timestamp distinguishes a revert from the original revision.
func ReadNoteRevision(updated, mtime int64, content io.Reader) (string, error) {
	h := sha256.New()
	fmt.Fprintf(h, "%d:%d:", updated, mtime)
	if _, err := io.Copy(h, content); err != nil {
		return "", err
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}
