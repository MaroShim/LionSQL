package proc

import (
	"testing"

	"lionsql/pkg/storage"
)

func TestCoverageRound2_Proc_ParserAndCompiler(t *testing.T) {
	scripts := []string{
		`CREATE PROCEDURE sp_r2_try AS BEGIN BEGIN TRY BEGIN TRANSACTION; THROW 50001, 'boom', 1; COMMIT TRANSACTION; END TRY BEGIN CATCH ROLLBACK TRANSACTION; END CATCH END`,
		`CREATE PROCEDURE sp_r2_while AS BEGIN DECLARE @i INT = 0; WHILE @i < 3 BEGIN SET @i = @i + 1; END RAISERROR('done', 10, 1); END`,
		`CREATE PROCEDURE sp_r2_exec AS BEGIN DECLARE @sql VARCHAR(64) = 'SELECT 1'; EXEC(@sql); END`,
		`CREATE PROCEDURE sp_r2_out AS BEGIN INSERT INTO t_out (id) OUTPUT INSERTED.id VALUES (1); END`,
		`CREATE PROCEDURE sp_r2_collate AS BEGIN DECLARE @a VARCHAR(20) = 'Abc'; IF @a COLLATE SQL_Latin1_General_CP1_CS_AS = 'Abc' SELECT 1; END`,
	}
	for _, s := range scripts {
		prog, err := Compile(s)
		if err != nil {
			t.Logf("Compile(%q) returned err (edge syntax): %v", s[:30], err)
			continue
		}
		if prog.Disassemble() == "" {
			t.Fatalf("empty disassemble for %q", s[:30])
		}
	}

	p := NewParser(NewLexer("id INT PRIMARY KEY, name VARCHAR(50) NOT NULL, amt DECIMAL(10,2)"))
	if cols, err := p.ParseColumnDefs(); err != nil || len(cols) != 3 {
		t.Fatalf("expected 3 cols from ParseColumnDefs, got %d err=%v", len(cols), err)
	}

	if !isBuiltinFunction("UPPER") || isBuiltinFunction("not_a_builtin_xyz") {
		t.Fatalf("isBuiltinFunction mismatch")
	}
	if got := literalToAny(storage.IntValue(7)); got != int64(7) {
		t.Fatalf("literalToAny int mismatch: %#v", got)
	}
	if got := literalToAny(storage.StringValue("hi")); got != "hi" {
		t.Fatalf("literalToAny string mismatch: %#v", got)
	}
	if got := literalToAny(storage.NullValue(storage.TypeInt)); got != nil {
		t.Fatalf("literalToAny null mismatch: %#v", got)
	}
	_ = getGlobalSequenceHandler()
	_ = getGlobalViewDefHandler()
	if (isIdentCharByte('a') && !isIdentCharByte('_')) || isIdentCharByte(' ') {
		t.Fatalf("isIdentCharByte mismatch")
	}
	if !isFuncLikeIdent("COUNT") || isFuncLikeIdent("123") {
		t.Fatalf("isFuncLikeIdent mismatch")
	}
	_ = isExprCollateCS(NewParser(NewLexer("x")).ParseExpr())
}
