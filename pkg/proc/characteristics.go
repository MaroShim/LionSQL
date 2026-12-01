package proc

import (
	"slices"
	"strings"
	"sync"
)

// QueryCharacteristics holds structural AST traits extracted from a query
// without relying on fragile raw string substring heuristics.
type QueryCharacteristics struct {
	StatementType   string   // "SELECT", "INSERT", "UPDATE", "DELETE", "DDL", "TX", "OTHER"
	TargetTables    []string // Unique referenced table names (e.g. "users", "sys.tables")
	HasReturning    bool     // Contains SQL RETURNING clause
	HasOutput       bool     // Contains T-SQL OUTPUT clause
	HasOnConflict   bool     // Contains ON CONFLICT clause
	HasJoin         bool     // References multiple tables via JOIN
	HasSubquery     bool     // References subqueries (e.g. nested SELECT)
	HasDerivedTable bool     // References derived table subquery: FROM (SELECT ...)
	HasParens       bool     // Contains '(' token (gates derived tables / table-valued functions)
	HasForClause    bool     // Contains FOR keyword (gates FOR JSON / FOR XML)
	HasPivot        bool     // Contains PIVOT keyword
	HasUnpivot      bool     // Contains UNPIVOT keyword
	HasApply        bool     // Contains APPLY keyword (CROSS/OUTER APPLY)
	HasSetOp        bool     // Contains UNION / INTERSECT / EXCEPT keyword
	HasInto         bool     // Contains INTO keyword
}

var tokenBufPool = sync.Pool{
	New: func() any {
		buf := make([]Token, 0, 64)
		return &buf
	},
}

// PutTokenBuffer returns a token slice obtained from TokenizeWithCharacteristics to the pool.
func PutTokenBuffer(tokens []Token) {
	if tokens == nil || cap(tokens) > 4096 {
		return
	}
	clear(tokens[:cap(tokens)])
	buf := tokens[:0]
	tokenBufPool.Put(&buf)
}

// TokenizeWithCharacteristics tokenizes sql in a single pass, returning both the
// structural QueryCharacteristics and a pooled []Token slice (terminated by TokenEOF).
// Callers should return tokens via PutTokenBuffer(tokens) when done.
func TokenizeWithCharacteristics(sql string) (QueryCharacteristics, []Token) {
	var l Lexer
	l.Reset(sql)
	bufPtr := tokenBufPool.Get().(*[]Token)
	tokens := (*bufPtr)[:0]
	qc := extractCharacteristics(&l, &tokens)
	tokens = append(tokens, Token{Type: TokenEOF})
	return qc, tokens
}

// ExtractQueryCharacteristics tokenizes the SQL query and extracts structural traits,
// ignoring string literals, SQL comments, and column aliases.
func ExtractQueryCharacteristics(sql string) QueryCharacteristics {
	var l Lexer
	l.Reset(sql)
	return extractCharacteristics(&l, nil)
}

func extractCharacteristics(l *Lexer, tokens *[]Token) QueryCharacteristics {
	var qc QueryCharacteristics
	var tableSet map[string]bool

	var prevTok Token
	firstSignificant := true

	recordTrait := func(tok, prev Token, first bool) {
		switch tok.Type {
		case TokenLParen:
			qc.HasParens = true
		case TokenReturning:
			qc.HasReturning = true
		case TokenOutput:
			qc.HasOutput = true
		case TokenConflict:
			if prev.Type == TokenOn {
				qc.HasOnConflict = true
			}
		case TokenJoin:
			qc.HasJoin = true
		case TokenFor:
			qc.HasForClause = true
		case TokenInto:
			qc.HasInto = true
		case TokenSelect:
			if !first {
				qc.HasSubquery = true
			}
		default:
			if strings.EqualFold(tok.Literal, "UNION") || strings.EqualFold(tok.Literal, "INTERSECT") ||
				strings.EqualFold(tok.Literal, "EXCEPT") || strings.EqualFold(tok.Literal, "MINUS") {
				qc.HasSetOp = true
			} else if strings.EqualFold(tok.Literal, "PIVOT") {
				qc.HasPivot = true
			} else if strings.EqualFold(tok.Literal, "UNPIVOT") {
				qc.HasUnpivot = true
			} else if strings.EqualFold(tok.Literal, "APPLY") || strings.EqualFold(tok.Literal, "LATERAL") {
				qc.HasApply = true
			}
		}
	}

	for {
		tok := l.NextToken()
		if tok.Type == TokenEOF {
			break
		}
		if tokens != nil {
			*tokens = append(*tokens, tok)
		}

		// 1. First statement keyword determination
		if firstSignificant && tok.Type != TokenSemicolon {
			firstSignificant = false
			switch tok.Type {
			case TokenSelect:
				qc.StatementType = "SELECT"
			case TokenInsert:
				qc.StatementType = "INSERT"
			case TokenUpdate:
				qc.StatementType = "UPDATE"
			case TokenDelete:
				qc.StatementType = "DELETE"
			case TokenCreate, TokenAlter, TokenDrop:
				qc.StatementType = "DDL"
			case TokenBegin, TokenCommit, TokenRollback, TokenSave, TokenSavepoint:
				qc.StatementType = "TX"
			default:
				if strings.EqualFold(tok.Literal, "WITH") {
					qc.StatementType = "SELECT"
					qc.HasSubquery = true
				} else if strings.EqualFold(tok.Literal, "EXEC") || strings.EqualFold(tok.Literal, "CALL") {
					qc.StatementType = "EXEC"
				} else if strings.EqualFold(tok.Literal, "TRUNCATE") {
					qc.StatementType = "DDL"
				} else if strings.EqualFold(tok.Literal, "RELEASE") {
					qc.StatementType = "TX"
				} else {
					qc.StatementType = strings.ToUpper(tok.Literal)
				}
			}
			recordTrait(tok, prevTok, true)
		} else {
			recordTrait(tok, prevTok, false)
		}

		// 3. Table references extraction: FROM, JOIN, INTO, UPDATE
		isStandaloneUpdate := tok.Type == TokenUpdate && !strings.EqualFold(prevTok.Literal, "DO") && !qc.HasOnConflict
		if tok.Type == TokenFrom || tok.Type == TokenJoin || tok.Type == TokenInto || isStandaloneUpdate {
			hasOpenParen, hasSubquery, tbl, lastTok := readTableIdentifierCollect(l, tokens, recordTrait, tok)
			if tok.Type == TokenFrom && hasOpenParen {
				qc.HasDerivedTable = true
			}
			if hasSubquery {
				qc.HasSubquery = true
			}
			if tbl != "" {
				norm := cleanTableRef(tbl)
				if norm != "" {
					if tableSet != nil {
						if !tableSet[norm] {
							tableSet[norm] = true
							qc.TargetTables = append(qc.TargetTables, norm)
						}
					} else if !slices.Contains(qc.TargetTables, norm) {
						qc.TargetTables = append(qc.TargetTables, norm)
						if len(qc.TargetTables) > 8 {
							tableSet = make(map[string]bool, len(qc.TargetTables)*2)
							for _, existing := range qc.TargetTables {
								tableSet[existing] = true
							}
						}
					}
				}
			}
			if lastTok.Type != TokenEOF {
				prevTok = lastTok
				continue
			}
		}

		prevTok = tok
	}

	return qc
}

func readTableIdentifierCollect(l *Lexer, tokens *[]Token, recordTrait func(Token, Token, bool), prev Token) (bool, bool, string, Token) {
	hadParen := false
	tok := l.NextToken()
	// Skip opening parens in parenthesized FROM clauses: FROM ("tbl" JOIN ...)
	for tok.Type == TokenLParen {
		if tokens != nil {
			*tokens = append(*tokens, tok)
		}
		recordTrait(tok, prev, false)
		hadParen = true
		prev = tok
		tok = l.NextToken()
	}

	if tok.Type == TokenEOF {
		return hadParen, false, "", tok
	}
	if tokens != nil {
		*tokens = append(*tokens, tok)
	}
	recordTrait(tok, prev, false)

	if tok.Type == TokenSelect || tok.Type == TokenWith {
		// Subquery
		return hadParen, true, "", tok
	}

	if tok.Type == TokenDoubleColon {
		nextTok := l.NextToken()
		if nextTok.Type != TokenEOF {
			if tokens != nil {
				*tokens = append(*tokens, nextTok)
			}
			recordTrait(nextTok, tok, false)
		}
		return hadParen, false, "::" + nextTok.Literal, nextTok
	}

	if tok.Type != TokenIdent && tok.Type != TokenString && tok.Type < 100 {
		// Only consider identifiers, string-escaped idents, or unreserved keywords
		if tok.Literal == "" {
			return hadParen, false, "", tok
		}
	}

	first := tok.Literal
	// When collecting full token streams for Parser reuse, do not consume '.' out-of-band;
	// Lexer already merges standard dot chains (e.g. dbo.users) into a single TokenIdent.
	if tokens != nil || !l.ConsumeDotIfPresent() {
		return hadParen, false, first, tok
	}

	nextTok := l.NextToken()
	if nextTok.Type == TokenEOF || (nextTok.Type != TokenIdent && nextTok.Type != TokenString && nextTok.Type >= 100) {
		return hadParen, false, first, nextTok
	}
	second := nextTok.Literal
	if !l.ConsumeDotIfPresent() {
		return hadParen, false, first + "." + second, nextTok
	}

	var sb strings.Builder
	sb.WriteString(first)
	sb.WriteByte('.')
	sb.WriteString(second)
	last := nextTok
	for {
		t := l.NextToken()
		last = t
		if t.Type != TokenEOF && (t.Type == TokenIdent || t.Type == TokenString || t.Type < 100) {
			sb.WriteByte('.')
			sb.WriteString(t.Literal)
		} else {
			break
		}
		if !l.ConsumeDotIfPresent() {
			break
		}
	}

	return hadParen, false, sb.String(), last
}

func cleanTableRef(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.Trim(s, "[]\"'`()")
	// Split schema.table
	if strings.Contains(s, ".") {
		parts := strings.Split(s, ".")
		for i := range parts {
			parts[i] = strings.Trim(strings.TrimSpace(parts[i]), "[]\"'`()")
		}
		// If 3 parts (db.schema.table), keep schema.table
		if len(parts) == 3 {
			parts = parts[1:]
		}
		return strings.ToLower(strings.Join(parts, "."))
	}
	return strings.ToLower(s)
}
