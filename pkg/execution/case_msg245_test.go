package execution

import (
	"strings"
	"testing"
	"time"

	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
)

func TestTsql_CaseWhen_Msg245_ParityWithCoalesce(t *testing.T) {
	tuple := Tuple{
		Index:  NewColumnIndexMapFromCols([]string{"c1"}),
		Values: []any{storage.Value{Type: storage.TypeVarChar, SVal: "abc"}},
	}

	coalesceExpr := proc.NewParser(proc.NewLexer("COALESCE(c1, -999)")).ParseExpr()
	if coalesceExpr == nil {
		t.Fatalf("failed to parse COALESCE expression")
	}
	resCoalesce, _ := EvalTupleExprWithContext(tuple, coalesceExpr, nil, nil)
	errCoalesce, isErr := resCoalesce.(error)
	if !isErr || !strings.Contains(errCoalesce.Error(), "Msg 245") {
		t.Fatalf("expected COALESCE to return Msg 245, got %v (%T)", resCoalesce, resCoalesce)
	}

	caseExpr := proc.NewParser(proc.NewLexer("CASE WHEN c1 IS NOT NULL THEN c1 ELSE -999 END")).ParseExpr()
	if caseExpr == nil {
		t.Fatalf("failed to parse CASE WHEN expression")
	}
	resCase, _ := EvalTupleExprWithContext(tuple, caseExpr, nil, nil)
	errCase, isCaseErr := resCase.(error)
	if !isCaseErr || !strings.Contains(errCase.Error(), "Msg 245") {
		t.Fatalf("expected CASE WHEN to return Msg 245 parity with COALESCE, got %v (%T)", resCase, resCase)
	}

	nullifExpr := proc.NewParser(proc.NewLexer("NULLIF(c1, 0)")).ParseExpr()
	if nullifExpr == nil {
		t.Fatalf("failed to parse NULLIF expression")
	}
	resNullif, _ := EvalTupleExprWithContext(tuple, nullifExpr, nil, nil)
	errNullif, isNullifErr := resNullif.(error)
	if !isNullifErr || !strings.Contains(errNullif.Error(), "Msg 245") {
		t.Fatalf("expected NULLIF to return Msg 245, got %v (%T)", resNullif, resNullif)
	}

	caseNullifExpr := proc.NewParser(proc.NewLexer("CASE WHEN c1 = 0 THEN NULL ELSE c1 END")).ParseExpr()
	if caseNullifExpr == nil {
		t.Fatalf("failed to parse CASE WHEN c1 = 0 expression")
	}
	resCaseNullif, _ := EvalTupleExprWithContext(tuple, caseNullifExpr, nil, nil)
	errCaseNullif, isCaseNullifErr := resCaseNullif.(error)
	if !isCaseNullifErr || !strings.Contains(errCaseNullif.Error(), "Msg 245") {
		t.Fatalf("expected CASE WHEN c1 = 0 to return Msg 245 parity with NULLIF, got %v (%T)", resCaseNullif, resCaseNullif)
	}

	dtTuple := Tuple{
		Index:  NewColumnIndexMapFromCols([]string{"c2"}),
		Values: []any{storage.DateTimeValue(time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC))},
	}
	nullifDT := proc.NewParser(proc.NewLexer("NULLIF(c2, 0)")).ParseExpr()
	caseDT := proc.NewParser(proc.NewLexer("CASE WHEN c2 = 0 THEN NULL ELSE c2 END")).ParseExpr()
	resNullifDT, _ := EvalTupleExprWithContext(dtTuple, nullifDT, nil, nil)
	resCaseDT, _ := EvalTupleExprWithContext(dtTuple, caseDT, nil, nil)
	if !isNullVal(resNullifDT) || !isNullVal(resCaseDT) {
		t.Fatalf("expected both NULLIF(1900-01-01, 0) and CASE WHEN c2 = 0 to be NULL, got nullif=%v, case=%v", resNullifDT, resCaseDT)
	}
}
