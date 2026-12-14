package virtual

import "testing"

func TestContainsFold(t *testing.T) {
	tests := []struct {
		s      string
		substr string
		want   bool
	}{
		{"SELECT * FROM sys.columns", "sys.", true},
		{"SELECT * FROM SYS.COLUMNS", "sys.", true},
		{"SELECT * FROM Sys.Columns", "sys.", true},
		{"select * from pg_class", "pg_", true},
		{"SELECT * FROM PG_CLASS", "pg_", true},
		{"SELECT * FROM information_schema.tables", "information_schema.", true},
		{"SELECT * FROM INFORMATION_SCHEMA.TABLES", "information_schema.", true},
		{"SELECT * FROM users WHERE id = 1", "sys.", false},
		{"SELECT * FROM users WHERE id = 1", "pg_", false},
		{"SELECT * FROM users WHERE id = 1", "information_schema.", false},
		{"", "sys.", false},
		{"sys", "sys.", false},
		{"sys.", "sys.", true},
	}

	for _, tt := range tests {
		got := containsFold(tt.s, tt.substr)
		if got != tt.want {
			t.Errorf("containsFold(%q, %q) = %v; want %v", tt.s, tt.substr, got, tt.want)
		}
	}
}

func TestContainsEq_WhitespacePermutations(t *testing.T) {
	cases := []struct {
		name string
		s    string
		left string
		right string
		want bool
	}{
		{"both sides single space", "SELECT * FROM SYS.OBJECTS WHERE O.TYPE = 'TR'", "O.TYPE", "'TR'", true},
		{"no spaces", "SELECT * FROM SYS.OBJECTS WHERE O.TYPE='TR'", "O.TYPE", "'TR'", true},
		{"left space only", "SELECT * FROM SYS.OBJECTS WHERE O.TYPE ='TR'", "O.TYPE", "'TR'", true},
		{"right space only", "SELECT * FROM SYS.OBJECTS WHERE O.TYPE= 'TR'", "O.TYPE", "'TR'", true},
		{"multiple spaces", "SELECT * FROM SYS.OBJECTS WHERE O.TYPE   =   'TR'", "O.TYPE", "'TR'", true},
		{"tabs and newlines", "SELECT * FROM SYS.OBJECTS WHERE O.TYPE\t=\n'TR'", "O.TYPE", "'TR'", true},
		{"is primary key variations 1", "SELECT * FROM SYS.INDEXES WHERE IS_PRIMARY_KEY=1", "IS_PRIMARY_KEY", "1", true},
		{"is primary key variations 2", "SELECT * FROM SYS.INDEXES WHERE IS_PRIMARY_KEY =1", "IS_PRIMARY_KEY", "1", true},
		{"is primary key variations 3", "SELECT * FROM SYS.INDEXES WHERE IS_PRIMARY_KEY= 1", "IS_PRIMARY_KEY", "1", true},
		{"is primary key variations 4", "SELECT * FROM SYS.INDEXES WHERE IS_PRIMARY_KEY = 1", "IS_PRIMARY_KEY", "1", true},
		{"contype variations", "WHERE CONTYPE='F'", "CONTYPE", "'F'", true},
		{"contype variations space", "WHERE CONTYPE = 'F'", "CONTYPE", "'F'", true},
		{"type V variations", "WHERE TYPE='V'", "TYPE", "'V'", true},
		{"type V right space only", "WHERE TYPE= 'V'", "TYPE", "'V'", true},
		{"mismatched right value", "WHERE O.TYPE = 'U'", "O.TYPE", "'TR'", false},
		{"word boundary guard - prefix", "WHERE SOME_TYPE = 'TR'", "TYPE", "'TR'", false},
		{"multiple occurrences second matches", "WHERE O.TYPE = 'U' AND O.TYPE = 'TR'", "O.TYPE", "'TR'", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := inspectCatalogSQL("SELECT * FROM sys.objects " + tc.s).HasEq(tc.left, tc.right)
			if got != tc.want {
				t.Errorf("HasEq(%q, %q, %q) = %v; want %v", tc.s, tc.left, tc.right, got, tc.want)
			}
		})
	}
}

func TestIsVirtualCatalogJoinQuery_LexerImmunity(t *testing.T) {
	tests := []struct {
		name string
		sql  string
		want bool
	}{
		{
			name: "string literal sys.columns ignored",
			sql:  "SELECT 'SELECT * FROM sys.columns JOIN sys.types' AS msg",
			want: false,
		},
		{
			name: "string literal pg_class ignored",
			sql:  "SELECT * FROM users WHERE note = 'pg_class JOIN pg_namespace'",
			want: false,
		},
		{
			name: "block comment ignored",
			sql:  "SELECT /* FROM sys.columns JOIN sys.types */ 1",
			want: false,
		},
		{
			name: "line comment ignored",
			sql:  "SELECT 1 -- FROM pg_class JOIN pg_namespace",
			want: false,
		},
		{
			name: "bracketed sys.columns with join",
			sql:  "SELECT * FROM   [sys].[columns] c JOIN [sys].[types] t ON c.system_type_id = t.system_type_id",
			want: true,
		},
		{
			name: "double-quoted pg_catalog.pg_class with pg_namespace",
			sql:  `SELECT * FROM "pg_catalog"."pg_class" c JOIN "pg_catalog"."pg_namespace" n ON c.relnamespace = n.oid`,
			want: true,
		},
		{
			name: "multi-space sys.columns with sys.types",
			sql:  "SELECT c.name FROM   sys.columns   c   JOIN   sys.types   t ON c.user_type_id = t.user_type_id",
			want: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsVirtualCatalogJoinQuery(tc.sql); got != tc.want {
				t.Errorf("IsVirtualCatalogJoinQuery(%q) = %v; want %v", tc.sql, got, tc.want)
			}
		})
	}
}

func TestInspectCatalogSQL_RuleRoutingImmunity(t *testing.T) {
	// String literal containing TYPE = 'TR' must NOT trigger MSSQL_Triggers rule.
	info := inspectCatalogSQL("SELECT name FROM sys.objects WHERE definition = 'TYPE = ''TR'''")
	if info.HasEq("TYPE", "TR") {
		t.Fatalf("expected string literal TYPE = 'TR' not to match HasEq")
	}

	// Comment containing IS_PRIMARY_KEY = 1 must NOT match.
	infoComment := inspectCatalogSQL("SELECT name FROM sys.indexes /* IS_PRIMARY_KEY = 1 */")
	if infoComment.HasEq("IS_PRIMARY_KEY", "1") {
		t.Fatalf("expected commented IS_PRIMARY_KEY = 1 not to match HasEq")
	}
}

func TestQuotedIdentWithDotPreserved(t *testing.T) {
	if got := cleanTargetTableName(`"dbo"."my.table"`); got != "my.table" {
		t.Fatalf("cleanTargetTableName(`\"dbo\".\"my.table\"`) = %q; want %q", got, "my.table")
	}
	if got := cleanTargetTableName(`"my.table"`); got != "my.table" {
		t.Fatalf("cleanTargetTableName(`\"my.table\"`) = %q; want %q", got, "my.table")
	}
	rec := map[string]any{"my.col": 42}
	if got := getMapValueCaseInsensitive(rec, `"t"."my.col"`); got != 42 {
		t.Fatalf("getMapValueCaseInsensitive quoted dot col = %v; want 42", got)
	}
	if got := getMapValueCaseInsensitive(rec, `"my.col"`); got != 42 {
		t.Fatalf("getMapValueCaseInsensitive quoted col = %v; want 42", got)
	}
}
