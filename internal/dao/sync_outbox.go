package dao

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/haierkeys/fast-note-sync-service/internal/model"
	"gorm.io/gorm"
)

func enqueueSyncEvent(tx *gorm.DB, receipt *model.OperationReceipt, kind string) error {
	switch kind {
	case "note", "setting", "folder", "file":
	default:
		return fmt.Errorf("invalid sync outbox kind %q", kind)
	}
	return tx.Create(&model.SyncOutbox{VaultID: receipt.VaultID, OperationKey: receipt.OperationKey, Kind: kind, Stamp: receipt.LastTime}).Error
}

// SQLite isolates resource classes in separate files. Other engines map all
// four repository keys to the same user schema. Do not create unused files.
func (d *Dao) visitSyncStores(uid int64, visit func(key string, db *gorm.DB) error) error {
	suffix := strconv.FormatInt(uid, 10)
	cfg := d.resolveConfig("user_" + suffix)
	prefixes := []string{"user_"}
	if cfg.Type == "sqlite" {
		prefixes = append(prefixes, "user_file_", "user_setting_", "user_folder_")
	}
	for _, prefix := range prefixes {
		key := prefix + suffix
		db := d.cachedDB(key)
		if db == nil {
			if cfg.Type == "sqlite" {
				ext := filepath.Ext(cfg.Path)
				if _, err := os.Stat(cfg.Path[:len(cfg.Path)-len(ext)] + "_" + key + ext); err != nil {
					if os.IsNotExist(err) {
						continue
					}
					return err
				}
			}
			db = d.ResolveDB(key)
		}
		if db == nil {
			return fmt.Errorf("cannot open sync database %s", key)
		}
		// HasTable returns false on database errors too. A lock timeout must
		// withhold SyncHead rather than appear to be an unused legacy store.
		var query string
		switch cfg.Type {
		case "sqlite":
			query = "SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?"
		case "postgres":
			query = "SELECT count(*) FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = ?"
		case "mysql":
			query = "SELECT count(*) FROM information_schema.tables WHERE table_schema = database() AND table_name = ?"
		default:
			return fmt.Errorf("unsupported sync database %s", cfg.Type)
		}
		var found int64
		if err := d.withRetryCtx(context.Background(), func() error {
			return db.Raw(query, model.SyncOutbox{}.TableName()).Scan(&found).Error
		}); err != nil {
			return err
		}
		if found == 0 {
			continue
		}
		if err := visit(key, db); err != nil {
			return err
		}
	}
	return nil
}

// RecoverSyncOutbox locates pending vaults at startup without depending on
// an open websocket or on the vault list endpoint's page size.
func (d *Dao) RecoverSyncOutbox(flush func(int64, string) error) error {
	ctx := context.Background()
	users, err := NewUserRepository(d).GetAllUIDs(ctx)
	if err != nil {
		return err
	}
	var failures error
	for _, uid := range users {
		vaults := map[int64]struct{}{}
		err := d.visitSyncStores(uid, func(_ string, db *gorm.DB) error {
			var ids []int64
			if err := db.Model(&model.SyncOutbox{}).Distinct("vault_id").Pluck("vault_id", &ids).Error; err != nil {
				return err
			}
			for _, id := range ids {
				vaults[id] = struct{}{}
			}
			return nil
		})
		failures = errors.Join(failures, err)
		for id := range vaults {
			v, err := NewVaultRepository(d).GetByID(ctx, id, uid)
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue
			}
			if err == nil {
				err = flush(uid, v.Name)
			}
			failures = errors.Join(failures, err)
		}
	}
	return failures
}

// DrainSyncOutbox runs under the journal's per-vault lock. Delete only after
// a durable publish. A failed delete is retried before any subsequent publish.
func (d *Dao) DrainSyncOutbox(uid int64, vault string, publish func(kind, key string, stamp int64) error) error {
	ctx := context.Background()
	v, err := NewVaultRepository(d).GetByName(ctx, vault, uid)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	} // First watch may precede vault creation.
	if err != nil {
		return err
	}
	if v.Name != vault {
		return fmt.Errorf("non-canonical vault name")
	}
	return d.visitSyncStores(uid, func(key string, db *gorm.DB) error {
		for {
			var rows []model.SyncOutbox
			if err := d.withRetryCtx(ctx, func() error {
				rows = nil
				return db.Where("vault_id = ?", v.ID).Order("id").Limit(128).Find(&rows).Error
			}); err != nil {
				return err
			}
			for _, row := range rows {
				if err := publish(row.Kind, row.OperationKey, row.Stamp); err != nil {
					return err
				}
				toDelete := row
				if err := d.executeWriteByKeyWithRetry(ctx, uid, key, func(wdb *gorm.DB) error {
					return wdb.Delete(&toDelete).Error
				}); err != nil {
					return err
				}
			}
			if len(rows) < 128 {
				return nil
			}
		}
	})
}
