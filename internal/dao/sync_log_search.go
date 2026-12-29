package dao

import (
	"strings"

	"gorm.io/gorm"
)

// escapeSyncLogLike escapes LIKE wildcards using '!' as the escape character.
// escapeSyncLogLike 使用 '!' 作为转义符转义 LIKE 通配符。
func escapeSyncLogLike(value string) string {
	value = strings.ReplaceAll(value, "!", "!!")
	value = strings.ReplaceAll(value, "%", "!%")
	value = strings.ReplaceAll(value, "_", "!_")
	return value
}

// Keep the OR clauses grouped so the owner and vault filters apply to every field.
// 将所有关键词条件置于同一组，保证每个字段都受用户和笔记库范围约束。
func filterSyncLogKeyword(query *gorm.DB, keyword string) *gorm.DB {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return query
	}
	pattern := "%" + escapeSyncLogLike(strings.ToLower(keyword)) + "%"
	fields := []string{"path", "changed_fields", "action", "type", "client_name", "client_type", "client_version", "message"}
	clauses := make([]string, 0, len(fields))
	args := make([]any, 0, len(fields))
	for _, field := range fields {
		clauses = append(clauses, "LOWER("+field+") LIKE ? ESCAPE '!'")
		args = append(args, pattern)
	}
	return query.Where("("+strings.Join(clauses, " OR ")+")", args...)
}
