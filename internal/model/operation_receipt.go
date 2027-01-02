package model

// OperationReceipt stores a committed ACK in the resource's own database.
// No client content or raw operation IDs are stored.
type OperationReceipt struct {
	Kind         string `gorm:"size:16"`
	OperationKey string `gorm:"primaryKey;size:64"`
	Fingerprint  string `gorm:"size:64;not null"`
	VaultID      int64  `gorm:"index;not null"`
	ResourceID   int64  `gorm:"not null"`
	Version      int64  `gorm:"not null"`
	LastTime     int64  `gorm:"not null"`
	Revision     string `gorm:"size:80"`
	CreatedAt    int64  `gorm:"index"`
}

func (OperationReceipt) TableName() string { return "operation_receipt" }
