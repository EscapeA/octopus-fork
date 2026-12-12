package migrate

import (
	"fmt"

	"github.com/lingyuins/octopus/internal/model"
	"gorm.io/gorm"
)

func init() {
	RegisterAfterAutoMigration(Migration{
		Version: 70,
		Up:      migrateModelCallLimits,
	})
}

// 070: 模型调用限额所需的列。
//
//   - group_items.auto_disabled_by_limit_at / auto_disabled_limit_id：标记「这一行是被
//     限额任务禁用的」，窗口重置后据此自动恢复；用户手动启用/禁用会清空标记。
//   - model_call_limits 表本身由 AutoMigrate 建（新表，无需数据回填）。
//
// 幂等：HasColumn 守卫，重复执行安全；存量行新列为 NULL/0，语义是「未被限额禁用」。
func migrateModelCallLimits(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("db is nil")
	}
	if !db.Migrator().HasTable(&model.GroupItem{}) {
		return nil
	}
	columns := []string{"AutoDisabledByLimitAt", "AutoDisabledLimitID"}
	for _, col := range columns {
		if db.Migrator().HasColumn(&model.GroupItem{}, col) {
			continue
		}
		if err := db.Migrator().AddColumn(&model.GroupItem{}, col); err != nil {
			return fmt.Errorf("add group_items.%s: %w", col, err)
		}
	}
	return nil
}
