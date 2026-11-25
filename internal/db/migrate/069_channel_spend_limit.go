package migrate

import (
	"fmt"

	"github.com/lingyuins/octopus/internal/model"
	"gorm.io/gorm"
)

func init() {
	RegisterAfterAutoMigration(Migration{
		Version: 69,
		Up:      migrateChannelSpendLimit,
	})
}

// 069: channels 表增加消费额度相关列。
//
//   - spend_limit：渠道消费额度（元），0 = 不限制。float64 非指针，默认 0。
//   - spend_limit_auto_disabled_at：达额自动禁用的时间戳（NULL = 未曾达额禁用），
//     用于通知去重与前端展示禁用原因。
//
// AutoMigrate 已包含 Channel，正常会自动加列；本迁移作为显式兜底，幂等（HasColumn 守卫）。
func migrateChannelSpendLimit(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("db is nil")
	}
	if !db.Migrator().HasTable(&model.Channel{}) {
		return nil
	}
	if !db.Migrator().HasColumn(&model.Channel{}, "SpendLimit") {
		if err := db.Migrator().AddColumn(&model.Channel{}, "SpendLimit"); err != nil {
			return fmt.Errorf("add channels.spend_limit: %w", err)
		}
	}
	if !db.Migrator().HasColumn(&model.Channel{}, "SpendLimitAutoDisabledAt") {
		if err := db.Migrator().AddColumn(&model.Channel{}, "SpendLimitAutoDisabledAt"); err != nil {
			return fmt.Errorf("add channels.spend_limit_auto_disabled_at: %w", err)
		}
	}
	return nil
}
