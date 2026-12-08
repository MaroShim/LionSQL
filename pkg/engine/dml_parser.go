package engine

import (
	"fmt"
	"strings"

	"lionsql/pkg/sqlutil"
)

// dmlKind identifies the statement family recognized by the DML parser.
type dmlKind int

const (
	dmlInsert dmlKind = iota + 1
	dmlUpdate
	dmlDelete
)

// DMLStatement is the structured result of parsing a single INSERT / UPSERT /
// UPDATE / DELETE statement. String fields hold the raw clause text (trimmed,
// quoting preserved); callers apply cleanIdentifier to Table themselves.
type DMLStatement struct {
	kind   dmlKind
	Upsert bool

	Table      string // raw target table token
	TableAlias string // optional table alias (e.g. UPDATE "website_event" we)
	Columns    string // INSERT column list without the enclosing parentheses
	Output     string // OUTPUT clause body
	Values     string // text following VALUES (INSERT ... VALUES)
	Select     string // query text (INSERT ... SELECT), including optional parentheses
	Set        string // SET clause body (UPDATE)
	From       string // FROM / USING clause for UPDATE ... FROM / DELETE ... FROM
	Where      string // WHERE clause body (UPDATE / DELETE)
	HasWhere   bool   // true if a WHERE keyword was present in the query
}

// dmlScanner is a cursor over a statement. Quoted regions ('...', "...",
// [...]) and parenthesized groups are skipped atomically so that keywords
// inside literals or sub-expressions are never mistaken for clause keywords.
type dmlScanner struct {
	s   string
	pos int
}

func isDMLSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v'
}

// skipSpace advances over whitespace and reports how many bytes were skipped.
func (sc *dmlScanner) skipSpace() int {
	start := sc.pos
	for sc.pos < len(sc.s) && isDMLSpace(sc.s[sc.pos]) {
		sc.pos++
	}
	return sc.pos - start
}

// keyword consumes kw (case-insensitive) when it sits at the cursor and is
// followed by a word boundary (end of input, whitespace, '(' or ';').
func (sc *dmlScanner) keyword(kw string) bool {
	end := sc.pos + len(kw)
	if end > len(sc.s) || !strings.EqualFold(sc.s[sc.pos:end], kw) {
		return false
	}
	if end < len(sc.s) {
		c := sc.s[end]
		if !isDMLSpace(c) && c != '(' && c != ';' {
			return false
		}
	}
	sc.pos = end
	return true
}

// skipQuoted returns the index just past the quoted region opening at i, or
// len(s) when it is unterminated. Doubled closing quotes are escapes.
func skipQuoted(s string, i int) int {
	closer := s[i]
	if closer == '[' {
		closer = ']'
	}
	for j := i + 1; j < len(s); j++ {
		if s[j] != closer {
			continue
		}
		if j+1 < len(s) && s[j+1] == closer {
			j++
			continue
		}
		return j + 1
	}
	return len(s)
}

// ident reads an identifier token: stops at whitespace, '(' or ';' outside
// quotes/brackets.
func (sc *dmlScanner) ident() string {
	start := sc.pos
	for sc.pos < len(sc.s) {
		c := sc.s[sc.pos]
		if c == '\'' || c == '"' || c == '[' {
			sc.pos = skipQuoted(sc.s, sc.pos)
			continue
		}
		if isDMLSpace(c) || c == '(' || c == ';' {
			break
		}
		sc.pos++
	}
	return sc.s[start:sc.pos]
}

// group reads a balanced parenthesized group at the cursor and returns its
// inner text.
func (sc *dmlScanner) group() (string, bool) {
	if sc.pos >= len(sc.s) || sc.s[sc.pos] != '(' {
		return "", false
	}
	depth := 0
	for i := sc.pos; i < len(sc.s); i++ {
		switch sc.s[i] {
		case '\'', '"', '[':
			i = skipQuoted(sc.s, i) - 1
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				inner := sc.s[sc.pos+1 : i]
				sc.pos = i + 1
				return inner, true
			}
		}
	}
	return "", false
}

func (sc *dmlScanner) rest() string { return strings.TrimSpace(sc.s[sc.pos:]) }

// scanDMLHead recognizes the statement prefix `<VERB> [INTO|FROM] <table>`
// and leaves the cursor right after the table token.
func scanDMLHead(sql string) (*DMLStatement, *dmlScanner, bool) {
	sc := &dmlScanner{s: sql}
	st := &DMLStatement{}
	var optional string
	switch {
	case sc.keyword("INSERT"):
		st.kind, optional = dmlInsert, "INTO"
		save := sc.pos
		if sc.skipSpace() > 0 {
			if sc.keyword("OR") && sc.skipSpace() > 0 && sc.keyword("REPLACE") {
				st.Upsert = true
			} else {
				sc.pos = save
			}
		}
	case sc.keyword("REPLACE"):
		st.kind, st.Upsert, optional = dmlInsert, true, "INTO"
	case sc.keyword("UPSERT"):
		st.kind, st.Upsert, optional = dmlInsert, true, "INTO"
	case sc.keyword("UPDATE"):
		st.kind = dmlUpdate
	case sc.keyword("DELETE"):
		st.kind, optional = dmlDelete, "FROM"
	default:
		return nil, nil, false
	}
	if sc.skipSpace() == 0 {
		return nil, nil, false
	}
	if optional != "" {
		save := sc.pos
		if sc.keyword(optional) && sc.skipSpace() > 0 {
			if st.Table = sc.ident(); st.Table != "" {
				st.TableAlias = sc.scanTableAlias(st.kind)
				return st, sc, true
			}
		}
		sc.pos = save
	}
	if st.Table = sc.ident(); st.Table == "" {
		return nil, nil, false
	}
	st.TableAlias = sc.scanTableAlias(st.kind)
	return st, sc, true
}

func (sc *dmlScanner) scanTableAlias(kind dmlKind) string {
	if kind != dmlUpdate && kind != dmlDelete && kind != dmlInsert {
		return ""
	}
	save := sc.pos
	if sc.skipSpace() == 0 {
		sc.pos = save
		return ""
	}
	if sc.keyword("AS") && sc.skipSpace() > 0 {
		alias := sc.ident()
		return cleanIdentifier(alias)
	}
	if kind == dmlInsert {
		sc.pos = save
		return ""
	}
	sc.pos = save
	_ = sc.skipSpace()
	nextWord := sc.ident()
	upperWord := strings.ToUpper(nextWord)
	if upperWord == "SET" || upperWord == "WHERE" || upperWord == "OUTPUT" || upperWord == "RETURNING" || nextWord == "" {
		sc.pos = save
		return ""
	}
	saveAfterWord := sc.pos
	_ = sc.skipSpace()
	saveFollow := sc.pos
	followWord := strings.ToUpper(sc.ident())
	sc.pos = saveFollow
	if followWord == "SET" || followWord == "WHERE" || followWord == "OUTPUT" || followWord == "RETURNING" {
		sc.pos = saveAfterWord
		return cleanIdentifier(nextWord)
	}
	sc.pos = save
	return ""
}

// dmlHead reports the kind and raw table token of a DML statement without
// parsing the remaining clauses (used for routing and RBAC checks).
func dmlHead(sql string) (dmlKind, string, bool) {
	st, _, ok := scanDMLHead(sql)
	if !ok {
		return 0, "", false
	}
	return st.kind, st.Table, true
}

// ParseDMLCommand parses an INSERT / UPSERT / UPDATE / DELETE statement in a
// single pass over the text.
func ParseDMLCommand(sql string) (*DMLStatement, error) {
	sql = strings.TrimRight(strings.TrimSpace(sqlutil.StripLeadingComments(sql)), ";")
	st, sc, ok := scanDMLHead(sql)
	if !ok {
		return nil, fmt.Errorf("not a DML statement")
	}
	switch st.kind {
	case dmlInsert:
		return st, parseInsertBody(st, sc)
	case dmlUpdate:
		return st, parseUpdateBody(st, sc)
	default:
		return st, parseDeleteBody(st, sc)
	}
}

// splitOutputWhere splits `[OUTPUT <out>] [FROM/USING <from>] [WHERE <cond>] [RETURNING <out>]`
// at top-level keywords. head is the text before the first clause keyword.
func splitOutputWhere(body string) (head, output, from, where string) {
	whereIdx := sqlutil.FindTopLevelKeyword(body, "WHERE")
	outIdx := sqlutil.FindTopLevelKeyword(body, "OUTPUT")
	retIdx := sqlutil.FindTopLevelKeyword(body, "RETURNING")

	if outIdx != -1 && whereIdx != -1 && outIdx > whereIdx {
		outIdx = -1 // OUTPUT only counts before WHERE
	}

	end := len(body)
	if retIdx != -1 && (whereIdx == -1 || retIdx > whereIdx) {
		output = strings.TrimSpace(body[retIdx+len("RETURNING"):])
		end = retIdx
	}

	if whereIdx != -1 {
		where = strings.TrimSpace(body[whereIdx+len("WHERE") : end])
		end = whereIdx
	}
	if outIdx != -1 {
		afterOut := body[outIdx+len("OUTPUT") : end]
		if fromIdx := sqlutil.FindTopLevelKeyword(afterOut, "FROM"); fromIdx != -1 {
			output = strings.TrimSpace(afterOut[:fromIdx])
			from = strings.TrimSpace(afterOut[fromIdx+len("FROM"):])
			if from == "" {
				return "FROM", output, from, where
			}
		} else if usingIdx := sqlutil.FindTopLevelKeyword(afterOut, "USING"); usingIdx != -1 {
			output = strings.TrimSpace(afterOut[:usingIdx])
			from = strings.TrimSpace(afterOut[usingIdx+len("USING"):])
			if from == "" {
				return "USING", output, from, where
			}
		} else {
			output = strings.TrimSpace(afterOut)
		}
		end = outIdx
	}
	head = strings.TrimSpace(body[:end])
	if from == "" {
		if fromIdx := sqlutil.FindTopLevelKeyword(head, "FROM"); fromIdx != -1 {
			from = strings.TrimSpace(head[fromIdx+len("FROM"):])
			head = strings.TrimSpace(head[:fromIdx])
			if from == "" {
				head = "FROM" // mark invalid so caller fails
			}
		} else if usingIdx := sqlutil.FindTopLevelKeyword(head, "USING"); usingIdx != -1 {
			from = strings.TrimSpace(head[usingIdx+len("USING"):])
			head = strings.TrimSpace(head[:usingIdx])
			if from == "" {
				head = "USING" // mark invalid so caller fails
			}
		}
	}
	return head, output, from, where
}

func parseInsertBody(st *DMLStatement, sc *dmlScanner) error {
	sc.skipSpace()
	if sc.pos < len(sc.s) && sc.s[sc.pos] == '(' {
		save := sc.pos
		inner, ok := sc.group()
		trimmed := strings.TrimSpace(inner)
		if ok && !(len(trimmed) >= 6 && strings.EqualFold(trimmed[:6], "SELECT")) {
			st.Columns = inner
		} else {
			sc.pos = save // "(SELECT ...)" is the source query, not a column list
		}
	}
	rest := sc.rest()

	if len(rest) >= 6 && strings.EqualFold(rest[:6], "OUTPUT") && (len(rest) == 6 || isDMLSpace(rest[6])) {
		body := rest[6:]
		cut := len(body)
		for _, kw := range []string{"DEFAULT", "VALUES", "SELECT", "EXEC"} {
			if i := sqlutil.FindTopLevelKeyword(body, kw); i != -1 && i < cut {
				cut = i
			}
		}
		if cut == len(body) {
			if openP := sqlutil.FindTopLevelChar(body, '('); openP != -1 {
				rem := strings.TrimSpace(body[openP+1:])
				if sqlutil.HasPrefixKeyword(rem, "SELECT") || sqlutil.HasPrefixKeyword(rem, "WITH") {
					cut = openP
				}
			}
		}
		st.Output = strings.TrimSpace(body[:cut])
		rest = strings.TrimSpace(body[cut:])
	}

	rs := &dmlScanner{s: rest}
	if rs.keyword("DEFAULT") {
		rs.skipSpace()
		if rs.keyword("VALUES") {
			rs.skipSpace()
			rem := rs.s[rs.pos:]
			if retIdx := sqlutil.FindTopLevelKeyword(rem, "RETURNING"); retIdx != -1 {
				st.Output = strings.TrimSpace(rem[retIdx+len("RETURNING"):])
			}
			st.Values = "DEFAULT VALUES"
			return nil
		}
	}
	if rs.keyword("VALUES") {
		rs.skipSpace()
		valPart := rs.s[rs.pos:]
		if retIdx := sqlutil.FindTopLevelKeyword(valPart, "RETURNING"); retIdx != -1 {
			st.Values = strings.TrimSpace(valPart[:retIdx])
			st.Output = strings.TrimSpace(valPart[retIdx+len("RETURNING"):])
		} else {
			st.Values = valPart
		}
		return nil
	}
	probe := rest
	if strings.HasPrefix(probe, "(") {
		probe = strings.TrimSpace(probe[1:])
	}
	if (len(probe) > 6 && strings.EqualFold(probe[:6], "SELECT") && (isDMLSpace(probe[6]) || probe[6] == '(' || probe[6] == '*')) || sqlutil.HasPrefixKeyword(probe, "WITH") {
		if retIdx := sqlutil.FindTopLevelKeyword(rest, "RETURNING"); retIdx != -1 {
			st.Select = strings.TrimSpace(rest[:retIdx])
			st.Output = strings.TrimSpace(rest[retIdx+len("RETURNING"):])
		} else {
			st.Select = rest
		}
		return nil
	}
	if sqlutil.HasPrefixKeyword(probe, "EXEC") {
		st.Values = rest
		return nil
	}
	return fmt.Errorf("invalid INSERT INTO syntax")
}

func parseUpdateBody(st *DMLStatement, sc *dmlScanner) error {
	if sc.skipSpace() == 0 || !sc.keyword("SET") {
		return fmt.Errorf("invalid UPDATE syntax")
	}
	st.Set, st.Output, st.From, st.Where = splitOutputWhere(sc.s[sc.pos:])
	if whereIdx := sqlutil.FindTopLevelKeyword(sc.s[sc.pos:], "WHERE"); whereIdx != -1 {
		st.HasWhere = true
	}
	return nil
}

func parseDeleteBody(st *DMLStatement, sc *dmlScanner) error {
	head, out, from, where := splitOutputWhere(sc.s[sc.pos:])
	if head != "" {
		// Allow T-SQL table hints on DELETE target: e.g. DELETE FROM dbo.t (ROWLOCK) or WITH (ROWLOCK)
		upperHead := strings.ToUpper(strings.TrimSpace(head))
		isHint := (strings.HasPrefix(upperHead, "(") && strings.HasSuffix(upperHead, ")")) ||
			(strings.HasPrefix(upperHead, "WITH") && strings.HasSuffix(upperHead, ")"))
		if !isHint {
			// Allow target table alias before USING/FROM: e.g. DELETE FROM t_child c USING t_parent p ...
			aliasCand := strings.TrimSpace(head)
			if strings.HasPrefix(strings.ToUpper(aliasCand), "AS ") {
				aliasCand = strings.TrimSpace(aliasCand[3:])
			}
			if from != "" && sqlutil.IsColumnIdent(aliasCand) {
				if st.TableAlias == "" {
					st.TableAlias = cleanIdentifier(aliasCand)
				}
			} else {
				return fmt.Errorf("invalid DELETE syntax")
			}
		}
	}
	st.Output, st.From, st.Where = out, from, where
	if whereIdx := sqlutil.FindTopLevelKeyword(sc.s[sc.pos:], "WHERE"); whereIdx != -1 {
		st.HasWhere = true
	}
	return nil
}
