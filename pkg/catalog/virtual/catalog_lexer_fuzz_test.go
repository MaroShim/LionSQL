package virtual

import "testing"

func FuzzVirtualCatalogLexer(f *testing.F) {
	seeds := []string{
		"",
		"SELECT * FROM pg_catalog.pg_tables WHERE schemaname = 'public'",
		"SELECT t.name, c.name FROM sys.tables t JOIN sys.columns c ON t.object_id = c.object_id",
		"SELECT * FROM INFORMATION_SCHEMA.COLUMNS WHERE TABLE_NAME = 'users'",
		"SELECT typname FROM pg_type t WHERE t.oid = 23",
		"SELECT /* unterminated 'comment FROM sys.objects",
		"SELECT 'sys.tables' FROM real_table",
		"SELECT * FROM [sys].[dm_os_host_info]",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, sql string) {
		if len(sql) > 2048 {
			return
		}
		info := inspectCatalogSQL(sql)
		if info != nil {
			_ = info.HasTable("pg_tables", "tables")
			_ = info.HasFromTable("columns")
			_ = info.HasIdent("object_id")
		}
		_ = hasCatalogCandidate(sql)
		_ = IsVirtualCatalogJoinQuery(sql)
	})
}
