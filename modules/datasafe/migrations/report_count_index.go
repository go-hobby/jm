package migrations

import (
	"fmt"

	"gorm.io/gorm"
)

type ssCountTimeGroupKey struct {
	Key       string
	CreatedAt int64
}

type ssCountTimeGroup struct {
	ID    int64
	Value int64
}

func ensureReportCountUniqueIndex(db *gorm.DB) error {
	if err := deduplicateSSCountTime(db); err != nil {
		return err
	}
	if db.Migrator().HasIndex(&ssCountTime{}, "uniq_ss_count_time_key_created") {
		return nil
	}
	if err := db.Migrator().CreateIndex(&ssCountTime{}, "uniq_ss_count_time_key_created"); err != nil {
		return fmt.Errorf("create ss_count_time unique index: %w", err)
	}
	return nil
}

func deduplicateSSCountTime(db *gorm.DB) error {
	var rows []ssCountTime
	if err := db.Order("id").Find(&rows).Error; err != nil {
		return fmt.Errorf("load ss_count_time rows: %w", err)
	}
	groups := make(map[ssCountTimeGroupKey]ssCountTimeGroup, len(rows))
	deleteIDs := make([]int64, 0)
	for _, row := range rows {
		key := ssCountTimeGroupKey{Key: row.Key, CreatedAt: row.CreatedUnix}
		group, exists := groups[key]
		if !exists {
			groups[key] = ssCountTimeGroup{ID: row.ID, Value: row.Value}
			continue
		}
		group.Value += row.Value
		groups[key] = group
		deleteIDs = append(deleteIDs, row.ID)
	}
	for _, group := range groups {
		if err := db.Model(&ssCountTime{}).Where("id = ?", group.ID).Update("value", group.Value).Error; err != nil {
			return fmt.Errorf("merge ss_count_time row %d: %w", group.ID, err)
		}
	}
	if len(deleteIDs) > 0 {
		if err := db.Where("id IN ?", deleteIDs).Delete(&ssCountTime{}).Error; err != nil {
			return fmt.Errorf("delete duplicate ss_count_time rows: %w", err)
		}
	}
	return nil
}
