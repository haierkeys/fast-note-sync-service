package domain

import "context"

// A non-empty old path moves the source to an absent destination (or explicitly acknowledged
// tombstone via targetExpected="deleted:<ts>"). An empty old path retires the current path.
type NoteStructureRepository interface {
	CommitStructure(ctx context.Context, uid int64, opID, expected, oldPath, targetExpected string, target Note) (source, result *Note, replay bool, err error)
}
