package engine

import (
	"strings"

	"lionsql/pkg/proc"
	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

type pgNewAssignment struct {
	col  string
	expr proc.Expr
}

// extractTriggerOnTable returns the raw table identifier immediately following ON
// in a CREATE TRIGGER DDL string so 3-tier names like `db.schema.table` keep their
// database and schema qualifiers for logical namespace resolution.
func extractTriggerOnTable(query string) string {
	l := proc.NewLexer(query)
	for {
		tok := l.NextToken()
		if tok.Type == proc.TokenEOF {
			return ""
		}
		if tok.Type == proc.TokenOn {
			tblTok := l.NextToken()
			if tblTok.Type == proc.TokenIdent {
				return strings.TrimSpace(tblTok.Literal)
			}
			return ""
		}
	}
}

// extractExecuteFunctionName extracts the target function name from a PostgreSQL
// CREATE TRIGGER ... EXECUTE PROCEDURE/FUNCTION <name>() DDL string.
func extractExecuteFunctionName(triggerBody string) string {
	l := proc.NewLexer(triggerBody)
	for {
		tok := l.NextToken()
		if tok.Type == proc.TokenEOF {
			return ""
		}
		if strings.EqualFold(tok.Literal, "EXECUTE") {
			next := l.NextToken()
			if strings.EqualFold(next.Literal, "PROCEDURE") || strings.EqualFold(next.Literal, "FUNCTION") {
				fnTok := l.NextToken()
				if fnTok.Type == proc.TokenIdent {
					return proc.CleanSchemaPrefix(fnTok.Literal)
				}
			}
			return ""
		}
	}
}


// extractPGTriggerBody extracts the dollar-quoted or string literal body from CREATE FUNCTION ... AS $$ ... $$.
func extractPGTriggerBody(fnSQL string) string {
	l := proc.NewLexer(fnSQL)
	for {
		tok := l.NextToken()
		if tok.Type == proc.TokenEOF {
			return ""
		}
		if tok.Type == proc.TokenAs {
			bodyTok := l.NextToken()
			if bodyTok.Type == proc.TokenString {
				return bodyTok.Literal
			}
		}
	}
}


// extractPGNewAssignments parses top-level `NEW.<col> := <expr>;` statements from a PL/pgSQL trigger body.
func extractPGNewAssignments(fnSQL string) []pgNewAssignment {
	body := extractPGTriggerBody(fnSQL)
	if strings.TrimSpace(body) == "" {
		return nil
	}

	// Only evaluate the main BEGIN ... block before any EXCEPTION fallback handler.
	if excIdx := sqlutil.FindTopLevelKeyword(body, "EXCEPTION"); excIdx != -1 {
		body = body[:excIdx]
	}

	var assignments []pgNewAssignment
	stmts := sqlutil.SplitTopLevel(body, ';')
	for _, raw := range stmts {
		stmt := strings.TrimSpace(raw)
		for sqlutil.HasPrefixKeyword(stmt, "BEGIN") {
			stmt = strings.TrimSpace(stmt[len("BEGIN"):])
		}
		if stmt == "" || sqlutil.HasPrefixKeyword(stmt, "RETURN") || sqlutil.HasPrefixKeyword(stmt, "END") {
			continue
		}

		// Look for NEW.<col> := <expr> (single dotted ident or NEW . <col>).
		l := proc.NewLexer(stmt)
		first := l.NextToken()
		if first.Type != proc.TokenIdent {
			continue
		}
		ident := first.Literal
		var colName string
		if dotIdx := strings.IndexByte(ident, '.'); dotIdx != -1 {
			prefix := strings.TrimSpace(ident[:dotIdx])
			if !strings.EqualFold(prefix, "NEW") {
				continue
			}
			colName = sqlutil.CleanIdentifier(ident[dotIdx+1:])
		} else if strings.EqualFold(ident, "NEW") {
			dotTok := l.NextToken()
			if dotTok.Literal != "." {
				continue
			}
			colTok := l.NextToken()
			if colTok.Type != proc.TokenIdent {
				continue
			}
			colName = sqlutil.CleanIdentifier(colTok.Literal)
		} else {
			continue
		}

		assignTok := l.NextToken()
		if assignTok.Type != proc.TokenAssign {
			// Handle ':' followed by '=' if tokenized separately
			if assignTok.Type != proc.TokenColon {
				continue
			}
			eqTok := l.NextToken()
			if eqTok.Type != proc.TokenEq {
				continue
			}
		}

		assignIdx := findAssignOp(stmt)
		if assignIdx == -1 {
			continue
		}
		exprStr := strings.TrimSpace(stmt[assignIdx+2:])
		if exprStr == "" {
			continue
		}
		if parsed, ok := proc.ParseExpr(exprStr); ok && parsed != nil {
			assignments = append(assignments, pgNewAssignment{col: colName, expr: parsed})
		}
	}
	return assignments
}

func findAssignOp(s string) int {
	pos := -1
	sqlutil.ScanOutsideQuotes(s, func(i int) (int, bool) {
		if i+1 < len(s) && s[i] == ':' && s[i+1] == '=' {
			pos = i
			return 2, true
		}
		return 0, false
	})
	return pos
}

// HasBeforePGTrigger reports whether tableName has any PostgreSQL BEFORE trigger for event.
func (s *Coordinator) HasBeforePGTrigger(tableName, event string) bool {
	if s == nil || s.catalog == nil {
		return false
	}
	for _, trg := range s.catalog.GetTableTriggers(tableName) {
		if !strings.EqualFold(trg.Timing, "BEFORE") {
			continue
		}
		for _, ev := range trg.Events {
			if strings.EqualFold(ev, event) && extractExecuteFunctionName(trg.Body) != "" {
				return true
			}
		}
	}
	return false
}

// QueryHasBeforePGTrigger reports whether an INSERT or UPDATE SQL query targets a table
// with a PostgreSQL BEFORE trigger, so prepared VDBE execution can fall back to the DML path.
func (s *Coordinator) QueryHasBeforePGTrigger(query string) bool {
	if s == nil || s.catalog == nil {
		return false
	}
	l := proc.NewLexer(query)
	first := l.NextToken()
	if first.Type == proc.TokenInsert {
		tok := l.NextToken()
		if tok.Type == proc.TokenInto {
			tok = l.NextToken()
		}
		if tok.Type == proc.TokenIdent {
			return s.HasBeforePGTrigger(cleanIdentifier(tok.Literal), "INSERT")
		}
	} else if first.Type == proc.TokenUpdate {
		tok := l.NextToken()
		if tok.Type == proc.TokenIdent && strings.EqualFold(tok.Literal, "ONLY") {
			tok = l.NextToken()
		}
		if tok.Type == proc.TokenIdent {
			return s.HasBeforePGTrigger(cleanIdentifier(tok.Literal), "UPDATE")
		}
	}
	return false
}

func (s *Coordinator) hasBeforePGTrigger(tableName, event string) bool {
	return s.HasBeforePGTrigger(tableName, event)
}

// applyBeforePGTriggers executes PostgreSQL BEFORE INSERT/UPDATE trigger functions
// that assign `NEW.<col> := <expr>;`, mutating rec in-place before storage write.
func (s *Coordinator) applyBeforePGTriggers(tableName, event string, schema *storage.TableSchema, rec, orig storage.Record) {
	if s == nil || s.catalog == nil || rec == nil {
		return
	}
	triggers := s.catalog.GetTableTriggers(tableName)
	if len(triggers) == 0 {
		return
	}

	var rowMap map[string]any
	ensureRowMap := func() {
		if rowMap != nil {
			return
		}
		rowMap = make(map[string]any, len(rec)*2+16)
		if schema != nil {
			for _, colDef := range schema.Columns {
				rowMap[colDef.Name] = nil
				rowMap["new."+colDef.Name] = nil
				rowMap["NEW."+colDef.Name] = nil
			}
		}
		if orig != nil {
			for k, v := range orig {
				val := v.Interface()
				rowMap[k] = val
				rowMap["new."+k] = val
				rowMap["NEW."+k] = val
			}
		}
		for k, v := range rec {
			val := v.Interface()
			rowMap[k] = val
			rowMap["new."+k] = val
			rowMap["NEW."+k] = val
		}
	}

	for _, trg := range triggers {
		if !strings.EqualFold(trg.Timing, "BEFORE") {
			continue
		}
		matchedEvent := false
		for _, ev := range trg.Events {
			if strings.EqualFold(ev, event) {
				matchedEvent = true
				break
			}
		}
		if !matchedEvent {
			continue
		}
		fnName := extractExecuteFunctionName(trg.Body)
		if fnName == "" {
			continue
		}
		fnMeta, err := s.catalog.GetFunction(fnName)
		if err != nil || fnMeta == nil {
			continue
		}
		assignments := extractPGNewAssignments(fnMeta.Body)
		if len(assignments) == 0 {
			continue
		}
		ensureRowMap()
		for _, a := range assignments {
			val, evalErr := proc.EvalRowExpr(a.expr, rowMap, nil)
			if evalErr != nil {
				continue
			}
			targetCol := a.col
			colType := storage.TypeVarChar
			if schema != nil {
				for _, colDef := range schema.Columns {
					if strings.EqualFold(colDef.Name, a.col) {
						targetCol = colDef.Name
						colType = colDef.Type
						break
					}
				}
			}
			rec[targetCol] = storage.ValueFromAny(val, colType)
			rowMap[targetCol] = val
			rowMap["new."+targetCol] = val
			rowMap["NEW."+targetCol] = val
		}
	}
}

// resolvePGAfterTriggerBody populates trgStmt.Body directly as a parsed *proc.BlockStmt AST
// for PostgreSQL AFTER triggers invoking EXECUTE FUNCTION fn(), without synthesizing or
// re-parsing a fake CREATE TRIGGER DDL string (Phase 4).
func (s *Coordinator) resolvePGAfterTriggerBody(trgStmt *proc.CreateTriggerStmt, rawTriggerSQL string) bool {
	if s == nil || s.catalog == nil || trgStmt == nil {
		return false
	}
	if !strings.EqualFold(trgStmt.Timing, "AFTER") {
		return false
	}
	blk, ok := trgStmt.Body.(*proc.BlockStmt)
	if !ok || len(blk.Statements) > 0 {
		return false
	}
	fnName := extractExecuteFunctionName(rawTriggerSQL)
	if fnName == "" {
		return false
	}
	fnMeta, fnErr := s.catalog.GetFunction(fnName)
	if fnErr != nil || fnMeta == nil {
		return false
	}
	translatedBlock := buildPGAfterTriggerBlock(fnMeta.Body)
	if translatedBlock == nil {
		return false
	}
	trgStmt.Body = translatedBlock
	sqlutil.RecordCompatTrace(sqlutil.TracePGTriggerRewrite, "postgres", trgStmt.Name+"->"+fnName)
	return true
}

// buildPGAfterTriggerBlock translates a PostgreSQL AFTER trigger function body
// (e.g. `BEGIN INSERT INTO audit VALUES (NEW.id, NEW.v); RETURN NEW; END;`)
// directly into a *proc.BlockStmt AST operating over the `inserted`/`deleted`
// transient tables, eliminating fake `CREATE TRIGGER ...` string synthesis and re-parsing.
func buildPGAfterTriggerBlock(fnSQL string) *proc.BlockStmt {
	body := extractPGTriggerBody(fnSQL)
	if strings.TrimSpace(body) == "" {
		return nil
	}
	if excIdx := sqlutil.FindTopLevelKeyword(body, "EXCEPTION"); excIdx != -1 {
		body = body[:excIdx]
	}

	var stmts []proc.Statement
	for _, raw := range sqlutil.SplitTopLevel(body, ';') {
		stmtStr := strings.TrimSpace(raw)
		for sqlutil.HasPrefixKeyword(stmtStr, "BEGIN") {
			stmtStr = strings.TrimSpace(stmtStr[len("BEGIN"):])
		}
		if stmtStr == "" || sqlutil.HasPrefixKeyword(stmtStr, "RETURN") || sqlutil.HasPrefixKeyword(stmtStr, "END") {
			continue
		}
		if sqlutil.HasPrefixKeyword(stmtStr, "INSERT") {
			if rewritten, ok := rewritePGTriggerInsertValues(stmtStr); ok {
				stmtStr = rewritten
			}
		}
		l := proc.AcquireLexer(stmtStr + ";")
		p := proc.AcquireParser(l)
		parsed, err := p.ParseStatement()
		proc.ReleaseParser(p)
		proc.ReleaseLexer(l)
		if err != nil || parsed == nil {
			return nil
		}
		stmts = append(stmts, parsed)
	}
	if len(stmts) == 0 {
		return nil
	}
	return &proc.BlockStmt{Statements: stmts}
}

// rewritePGTriggerInsertValues rewrites `INSERT INTO tbl [(cols)] VALUES (exprs...)`
// containing `NEW.<col>` or `OLD.<col>` references into
// `INSERT INTO tbl [(cols)] SELECT <exprs with col> FROM inserted|deleted`.
func rewritePGTriggerInsertValues(stmt string) (string, bool) {
	valsIdx := sqlutil.FindTopLevelKeyword(stmt, "VALUES")
	if valsIdx == -1 {
		return "", false
	}
	prefix := strings.TrimSpace(stmt[:valsIdx])
	afterVals := strings.TrimSpace(stmt[valsIdx+len("VALUES"):])
	if !strings.HasPrefix(afterVals, "(") {
		return "", false
	}
	closeIdx := sqlutil.FindMatchingParen(afterVals, 0)
	if closeIdx == -1 {
		return "", false
	}
	inner := afterVals[1:closeIdx]
	tail := strings.TrimSpace(afterVals[closeIdx+1:])
	if tail != "" {
		return "", false
	}

	parts := sqlutil.SplitTopLevel(inner, ',')
	hasNew := false
	hasOld := false
	rewritten := make([]string, 0, len(parts))
	for _, p := range parts {
		expr := strings.TrimSpace(p)
		rw, fn := stripPGQualifier(expr, "NEW.")
		if fn {
			hasNew = true
		}
		rw, fo := stripPGQualifier(rw, "OLD.")
		if fo {
			hasOld = true
		}
		rewritten = append(rewritten, rw)
	}
	if !hasNew && !hasOld {
		return "", false
	}
	if hasNew && hasOld {
		// Rewriting both OLD. and NEW. against a single inserted/deleted table would silently corrupt OLD values.
		return "", false
	}
	src := "inserted"
	if hasOld {
		src = "deleted"
	}
	return prefix + " SELECT " + strings.Join(rewritten, ", ") + " FROM " + src, true
}

func stripPGQualifier(expr, qual string) (string, bool) {
	qlen := len(qual)
	if qlen == 0 {
		return expr, false
	}
	return sqlutil.RewriteOutsideQuotes(expr, func(i int) (string, int, bool) {
		if i+qlen <= len(expr) && strings.EqualFold(expr[i:i+qlen], qual) {
			if i == 0 || !isIdentChar(expr[i-1]) {
				return "", qlen, true
			}
		}
		return "", 0, false
	})
}

