package virtual

import (
	"strings"

	"lionsql/pkg/proc"
)

// catalogQueryInfo holds deterministic, lexer-extracted structural metadata for a SQL query,
// completely immune to string literal and SQL comment contamination.
type catalogQueryInfo struct {
	tables         map[string]bool // Target tables from FROM/JOIN (uppercased, brackets/quotes stripped)
	fromTables     map[string]bool // Tables immediately following FROM
	idents         map[string]bool // Non-literal, non-comment identifiers & keywords (uppercased)
	tokens         []proc.Token    // Non-EOF tokens for positional pattern checks (e.g. col = val, col AS alias)
	stringLiterals []string        // Uppercased contents of TokenString literals
	hasJoin        bool
}

// inspectCatalogSQL tokenizes sql once using proc.Lexer and extracts structural query traits.
func inspectCatalogSQL(sql string) *catalogQueryInfo {
	qc := proc.ExtractQueryCharacteristics(sql)
	info := &catalogQueryInfo{
		tables:     make(map[string]bool, len(qc.TargetTables)*2),
		fromTables: make(map[string]bool, 2),
		idents:     make(map[string]bool, 32),
		hasJoin:    qc.HasJoin,
	}

	for _, t := range qc.TargetTables {
		recordCatalogTable(info.tables, t)
	}

	var l proc.Lexer
	l.Reset(sql)

	var prevTok proc.Token
	var prevNonDot proc.Token
	inFromList := false
	expectTable := false
	isFirstFrom := false
	var dotParts []string

	flushDotParts := func() {
		if len(dotParts) > 0 {
			joined := strings.Join(dotParts, ".")
			if len(dotParts) > 1 {
				info.idents[joined] = true
			}
			if expectTable {
				recordCatalogTable(info.tables, joined)
				if isFirstFrom {
					recordCatalogTable(info.fromTables, joined)
				}
				expectTable = false
				isFirstFrom = false
			}
		}
		dotParts = dotParts[:0]
	}

	for {
		tok := l.NextToken()
		if tok.Type == proc.TokenEOF {
			flushDotParts()
			break
		}

		info.tokens = append(info.tokens, tok)

		if tok.Type == proc.TokenJoin {
			info.hasJoin = true
		}

		if tok.Type == proc.TokenString {
			flushDotParts()
			upperLit := strings.ToUpper(tok.Literal)
			info.stringLiterals = append(info.stringLiterals, upperLit)
			prevTok = tok
			prevNonDot = tok
			continue
		}

		if tok.Literal == "." {
			// Continue accumulating dot-separated identifier chain (e.g. [sys].[columns]).
			if len(dotParts) == 0 && prevNonDot.Literal != "" && prevNonDot.Type != proc.TokenString {
				dotParts = append(dotParts, cleanCatalogIdent(prevNonDot.Literal))
			}
			prevTok = tok
			continue
		}

		norm := cleanCatalogIdent(tok.Literal)
		if prevTok.Literal == "." && norm != "" {
			dotParts = append(dotParts, norm)
			info.idents[norm] = true
			prevTok = tok
			prevNonDot = tok
			continue
		}

		flushDotParts()

		if norm != "" {
			info.idents[norm] = true
			// Also record the unqualified leaf for dotted identifiers (e.g. i.object_id -> object_id, sys.columns -> columns)
			// while keeping the full qualified form in idents.
			if _, leaf, ok := proc.ParseQualifiedIdent(norm); ok && leaf != "" && leaf != norm {
				info.idents[leaf] = true
			}
		}

		switch tok.Type {
		case proc.TokenFrom:
			inFromList = true
			expectTable = true
			isFirstFrom = true
		case proc.TokenJoin:
			inFromList = true
			expectTable = true
			isFirstFrom = false
		case proc.TokenComma:
			if inFromList {
				expectTable = true
				isFirstFrom = false
			}
		case proc.TokenWhere, proc.TokenGroup, proc.TokenOrder, proc.TokenHaving,
			proc.TokenLimit, proc.TokenSemicolon, proc.TokenSelect, proc.TokenSet, proc.TokenValues:
			inFromList = false
			expectTable = false
			isFirstFrom = false
		case proc.TokenOn, proc.TokenUsing:
			expectTable = false
			isFirstFrom = false
		default:
			if expectTable && norm != "" && tok.Type != proc.TokenLParen {
				dotParts = append(dotParts, norm)
			} else if tok.Type != proc.TokenLParen {
				expectTable = false
				isFirstFrom = false
			}
		}

		prevTok = tok
		prevNonDot = tok
	}

	return info
}

func cleanCatalogIdent(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.Trim(s, "[]\"'`")
	return strings.ToUpper(s)
}

func recordCatalogTable(dst map[string]bool, raw string) {
	schema, tbl, ok := proc.ParseQualifiedIdent(raw)
	if !ok {
		norm := cleanCatalogIdent(raw)
		if norm != "" {
			dst[norm] = true
		}
		return
	}
	normTbl := cleanCatalogIdent(tbl)
	if normTbl == "" {
		return
	}
	// If 3-part name (e.g. master.sys.tables), extract the immediate schema (sys).
	if _, subSchema, hasDB := proc.ParseQualifiedIdent(schema); hasDB && subSchema != "" {
		schema = subSchema
	}
	normSchema := cleanCatalogIdent(schema)
	if normSchema != "" {
		dst[normSchema+"."+normTbl] = true
		if normSchema == "PG_CATALOG" {
			dst[normTbl] = true
		}
		return
	}
	dst[normTbl] = true
}

// HasTable reports whether the query targets any of the given tables in FROM/JOIN
// (or as a standalone table identifier when TargetTables is empty).
func (info *catalogQueryInfo) HasTable(names ...string) bool {
	for _, name := range names {
		upper := strings.ToUpper(name)
		if info.tables[upper] {
			return true
		}
		if len(info.tables) == 0 && info.idents[upper] {
			return true
		}
	}
	return false
}

// HasFromTable reports whether the primary FROM table matches any of the given names.
func (info *catalogQueryInfo) HasFromTable(names ...string) bool {
	for _, name := range names {
		if info.fromTables[strings.ToUpper(name)] {
			return true
		}
	}
	return false
}

// HasIdent reports whether any of the given non-literal identifiers/keywords appear in the query.
func (info *catalogQueryInfo) HasIdent(names ...string) bool {
	for _, name := range names {
		if info.idents[strings.ToUpper(name)] {
			return true
		}
	}
	return false
}

// HasAllIdents reports whether all given non-literal identifiers/keywords appear in the query.
func (info *catalogQueryInfo) HasAllIdents(names ...string) bool {
	for _, name := range names {
		if !info.idents[strings.ToUpper(name)] {
			return false
		}
	}
	return true
}

// HasStringLiteral reports whether any TokenString literal equals one of the given values (case-insensitive).
func (info *catalogQueryInfo) HasStringLiteral(vals ...string) bool {
	for _, lit := range info.stringLiterals {
		for _, v := range vals {
			if lit == strings.ToUpper(v) {
				return true
			}
		}
	}
	return false
}

// HasStringFragment reports whether any TokenString literal contains the given substring (case-insensitive).
// Used strictly for SSMS URN path fragments such as "/TABLE@NAME=".
func (info *catalogQueryInfo) HasStringFragment(substr string) bool {
	upperSub := strings.ToUpper(substr)
	for _, lit := range info.stringLiterals {
		if strings.Contains(lit, upperSub) {
			return true
		}
	}
	return false
}

// HasEq reports whether the query contains `<col> = <val>` (matching unqualified or qualified col, e.g. i.is_primary_key = 1).
func (info *catalogQueryInfo) HasEq(col, val string) bool {
	upperCol := strings.ToUpper(col)
	upperVal := cleanCatalogIdent(val)
	for i := 0; i+2 < len(info.tokens); i++ {
		if info.tokens[i+1].Type != proc.TokenEq {
			continue
		}
		lhs := cleanCatalogIdent(info.tokens[i].Literal)
		if lhs == upperCol || strings.HasSuffix(lhs, "."+upperCol) {
			rhs := cleanCatalogIdent(info.tokens[i+2].Literal)
			if rhs == upperVal {
				return true
			}
		}
	}
	return false
}

// HasAlias reports whether the query contains `<exprIdent> AS <alias>`.
func (info *catalogQueryInfo) HasAlias(exprIdent, alias string) bool {
	upperExpr := strings.ToUpper(exprIdent)
	upperAlias := strings.ToUpper(alias)
	for i := 0; i+2 < len(info.tokens); i++ {
		if info.tokens[i+1].Type != proc.TokenAs {
			continue
		}
		if cleanCatalogIdent(info.tokens[i].Literal) == upperExpr &&
			cleanCatalogIdent(info.tokens[i+2].Literal) == upperAlias {
			return true
		}
	}
	return false
}

// hasSysTypesTAlias reports whether SQL references sys.types with alias t.
func hasSysTypesTAlias(sql string) bool {
	toks := inspectCatalogSQL(sql).tokens
	for i := 0; i < len(toks); i++ {
		nextIdx := -1
		if schema, tbl, ok := proc.ParseQualifiedIdent(toks[i].Literal); ok && strings.EqualFold(schema, "SYS") && strings.EqualFold(tbl, "TYPES") {
			nextIdx = i + 1
		} else if i+2 < len(toks) && cleanCatalogIdent(toks[i].Literal) == "SYS" && toks[i+1].Literal == "." && cleanCatalogIdent(toks[i+2].Literal) == "TYPES" {
			nextIdx = i + 3
		}
		if nextIdx > 0 {
			if nextIdx < len(toks) && toks[nextIdx].Type == proc.TokenAs {
				nextIdx++
			}
			if nextIdx < len(toks) && cleanCatalogIdent(toks[nextIdx].Literal) == "T" {
				return true
			}
		}
	}
	return false
}
