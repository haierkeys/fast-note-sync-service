package dao

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/model"
	"github.com/haierkeys/fast-note-sync-service/pkg/timex"
	"gorm.io/gorm"
)

// Length-prefix every variable field. Context and transport may change on retry.
func operationReceipt(uid, vaultID int64, opID, action string, ctime, mtime int64, fields ...string) model.OperationReceipt {
	key := sha256.Sum256([]byte(fmt.Sprintf("%d:%d:%s", uid, vaultID, opID)))
	h := sha256.New()
	fmt.Fprintf(h, "%s:%d:%d:", action, ctime, mtime)
	for _, s := range fields {
		fmt.Fprintf(h, "%d:", len(s))
		for len(s) > 0 {
			size := min(len(s), 32<<10)
			_, _ = io.WriteString(h, s[:size])
			s = s[size:]
		}
	}
	return model.OperationReceipt{
		Kind:         strings.ToLower(strings.Split(action, "Commit")[0]),
		OperationKey: fmt.Sprintf("%x", key),
		Fingerprint:  fmt.Sprintf("%x", h.Sum(nil)),
		VaultID:      vaultID,
	}
}

// Lazily migrate only databases that receive strict commands. Avoid modifying
// a legacy database just because the next binary was started.
func (d *Dao) ensureReceiptSchema(key string, db *gorm.DB) error {
	cfg := d.resolveConfig(key)
	var scope string
	if cfg.Type == "sqlite" {
		scope = d.resolveWriteQueueKey(key, cfg)
	} else if schemaName, ok := d.extractUserSchema(key); ok {
		scope = cfg.Type + ":" + schemaName
	} else {
		scope = cfg.Type + ":" + key
	}
	cacheKey := scope + "#operation_receipt_v2"
	type migration struct {
		once sync.Once
		err  error
	}
	entry, _ := d.onceKeys.LoadOrStore(cacheKey, &migration{})
	m := entry.(*migration)
	m.once.Do(func() {
		if cfg.AutoMigrate == nil || *cfg.AutoMigrate {
			m.err = d.withRetryCtx(context.Background(), func() error {
				return db.AutoMigrate(&model.OperationReceipt{}, &model.SyncOutbox{})
			})
		}
	})
	if m.err != nil {
		d.onceKeys.CompareAndDelete(cacheKey, m)
	}
	return m.err
}

func (d *Dao) commitOperation(db *gorm.DB, key string, receipt *model.OperationReceipt, write func(*gorm.DB, *resourceWrite) error) (bool, error) {
	if err := d.ensureReceiptSchema(key, db); err != nil {
		return false, err
	}
	// In SQLite the children of a folder span physical databases. Exclude
	// other strict writes during an empty-folder check, even with queues off.
	guard, _ := d.onceKeys.LoadOrStore("strict-tree:"+key[strings.LastIndexByte(key, '_')+1:], new(sync.RWMutex))
	lock := guard.(*sync.RWMutex)
	if receipt.Kind == "folder" {
		lock.Lock()
		defer lock.Unlock()
	} else {
		lock.RLock()
		defer lock.RUnlock()
	}
	replay := false
	err := d.writeRecoverableResource(db, key, receipt.OperationKey, func(tx *gorm.DB, w *resourceWrite) error {
		var prior model.OperationReceipt
		lookup := tx.Where("operation_key = ?", receipt.OperationKey).Limit(1).Find(&prior)
		if lookup.Error != nil {
			return lookup.Error
		}
		if lookup.RowsAffected != 0 {
			if prior.Fingerprint != receipt.Fingerprint {
				return domain.ErrOperationReused
			}
			*receipt = prior
			replay = true
			return nil
		}
		if err := write(tx, w); err != nil {
			return err
		}
		if receipt.CreatedAt == 0 {
			receipt.CreatedAt = timex.Now().UnixMilli()
		}
		if err := tx.Create(receipt).Error; err != nil {
			return err
		}
		return enqueueSyncEvent(tx, receipt, receipt.Kind)
	})
	return replay, err
}

// PruneExpiredReceipts removes committed operation receipts older than olderThanMilli
// that are no longer referenced by sync_outbox, bounding receipt table growth safely.
func (d *Dao) PruneExpiredReceipts(ctx context.Context, uid int64, olderThanMilli int64) (int64, error) {
	if olderThanMilli <= 0 {
		return 0, nil
	}
	var total int64
	err := d.visitSyncStores(uid, func(key string, _ *gorm.DB) error {
		var deleted int64
		if err := d.executeWriteByKeyWithRetry(ctx, uid, key, func(db *gorm.DB) error {
			res := db.WithContext(ctx).
				Where("created_at > 0 AND created_at < ? AND operation_key NOT IN (SELECT operation_key FROM sync_outbox)", olderThanMilli).
				Delete(&model.OperationReceipt{})
			if res.Error != nil {
				return res.Error
			}
			deleted = res.RowsAffected
			return nil
		}); err != nil {
			return err
		}
		total += deleted
		return nil
	})
	return total, err
}
