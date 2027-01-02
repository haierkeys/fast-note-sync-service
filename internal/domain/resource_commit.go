package domain

import (
	"context"
	"errors"
)

var ErrUploadRequired = errors.New("attachment body required")

// ResourceCommit carries server-validated identifiers. TempPath is server-owned only.
type ResourceCommit struct {
	OldPath                                                                        string
	VaultID, Ctime, Mtime, Size                                                    int64
	OpID, Path, PathHash, Expected, TargetExpected, Content, ContentHash, TempPath string
}

type CommittedResource struct {
	Ctime, Mtime, Size              int64
	ContentHash                     string
	ID, LastTime                    int64
	Revision                        string
	Replay, Created, ContentChanged bool
}

type StructureRepository interface {
	CommitResourceStructure(context.Context, int64, ResourceCommit) (CommittedResource, error)
}

type ResourceCommitRepository interface {
	CommitResource(context.Context, int64, ResourceCommit) (CommittedResource, error)
}
