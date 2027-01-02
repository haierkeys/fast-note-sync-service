package model

// SyncOutbox is a transactional change hint, never a copy of user content.
type SyncOutbox struct {
	ID           int64  `gorm:"primaryKey;autoIncrement"`
	VaultID      int64  `gorm:"not null;index"`
	OperationKey string `gorm:"size:64;not null;uniqueIndex"`
	Kind         string `gorm:"size:16;not null"`
	Stamp        int64  `gorm:"not null"`
}

func (SyncOutbox) TableName() string { return "sync_outbox" }
