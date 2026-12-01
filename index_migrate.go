package weave

import (
	"database/sql"
	"fmt"
)

// 增量索引需要的列。DDL 只有 CREATE TABLE IF NOT EXISTS，老库不会因为 DDL 变长
// 就自动多出列，所以这里按 PRAGMA table_info 补一次，判断已存在就跳过，重复执行安全。
// 刻意不碰 user_version：另一套迁移也在用它，两处各管各的列，合并时再谈统一。
var indexColumns = []struct{ table, column, decl string }{
	{"sessions", "events_fp", "TEXT"},
}

// migrateIndexAdditions 给 sessions 补 events_fp 等增量索引用的列。
func migrateIndexAdditions(db *sql.DB) error {
	for _, c := range indexColumns {
		ok, err := hasColumn(db, c.table, c.column)
		if err != nil {
			return err
		}
		if ok {
			continue
		}
		if _, err := db.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", c.table, c.column, c.decl)); err != nil {
			return err
		}
	}
	return nil
}

// hasColumn 查 PRAGMA table_info 判断列是否存在。
func hasColumn(db *sql.DB, table, column string) (bool, error) {
	rows, err := db.Query("SELECT name FROM pragma_table_info(?)", table)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}
