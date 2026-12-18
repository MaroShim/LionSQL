package planner

import (
	"testing"

	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
)

func TestValidateSelect_RejectsMissingOpenPrefixTable(t *testing.T) {
	schemas := map[string]*storage.TableSchema{
		"users": {
			Name:    "users",
			Columns: []storage.Column{{Name: "id", Type: storage.TypeInt, PrimaryKey: true}},
		},
	}
	for _, sql := range []string{
		"SELECT * FROM open_orders;",
		"SELECT * FROM users JOIN open_tickets ON users.id = open_tickets.id;",
	} {
		p := proc.NewParser(proc.NewLexer(sql))
		stmt, err := p.ParseStatement()
		if err != nil {
			t.Fatalf("parse %q: %v", sql, err)
		}
		if err := ValidateQueryAST(stmt.(*proc.GeneralSelectStmt), schemas); err == nil {
			t.Fatalf("expected table not found error for %q", sql)
		}
	}

	if err := validateMergeStmt(&proc.MergeStmt{SQL: "MERGE INTO missing_target AS t USING users AS s ON t.id = s.id WHEN MATCHED THEN DELETE;"}, schemas); err == nil {
		t.Fatalf("expected table not found error for missing MERGE target")
	}
	if err := validateMergeStmt(&proc.MergeStmt{SQL: "MERGE INTO users AS t USING users AS s ON t.id = s.id WHEN MATCHED THEN DELETE;"}, schemas); err != nil {
		t.Fatalf("unexpected error for valid MERGE target: %v", err)
	}
}
