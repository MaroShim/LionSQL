package sqlutil

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// OrderByItem represents a single sorted column or expression.
type OrderByItem struct {
	Column     string // Clean identifier or expression
	Desc       bool   // true if DESC, false if ASC
	NullsFirst *bool  // optional explicit NULLS FIRST (true) or NULLS LAST (false)
}

// SetPair represents a column = value assignment in an UPDATE or MERGE statement.
type SetPair struct {
	Column string // Column name (cleaned)
	Value  string // Expression or literal value
}

// SplitTopLevel splits string s by the given delimiter rune (e.g. comma ',' or semicolon ';')
// ONLY at depth 0, ignoring delimiters inside single quotes ('...'), double quotes ("..."),
// brackets ([...]), line comments (-- ...), block comments (/* ... */), and parentheses ((...)).
// Escaped quotes ('' or "") do not prematurely terminate quoted strings.
// Leading and trailing spaces of each part are trimmed.
func SplitTopLevel(s string, delimiter rune) []string {
	n := len(s)
	if n == 0 {
		return nil
	}

	var parts []string
	start := 0
	depth := 0
	inSingleQuote := false
	inDoubleQuote := false
	inBracket := false
	inLineComment := false
	inBlockComment := false

	for i := 0; i < n; i++ {
		ch := s[i]

		// Handle comments
		if inLineComment {
			if ch == '\n' {
				inLineComment = false
			}
			continue
		}
		if inBlockComment {
			if ch == '*' && i+1 < n && s[i+1] == '/' {
				inBlockComment = false
				i++
			}
			continue
		}

		// Handle single quotes ('...') with '' escape
		if inSingleQuote {
			if ch == '\'' {
				if i+1 < n && s[i+1] == '\'' {
					i++ // Skip escaped quote ''
					continue
				}
				inSingleQuote = false
			}
			continue
		}

		// Handle double quotes ("...") with "" escape
		if inDoubleQuote {
			if ch == '"' {
				if i+1 < n && s[i+1] == '"' {
					i++ // Skip escaped quote ""
					continue
				}
				inDoubleQuote = false
			}
			continue
		}

		// Handle bracket identifiers ([...])
		if inBracket {
			if ch == ']' {
				if i+1 < n && s[i+1] == ']' {
					i++ // Skip escaped bracket ]]
					continue
				}
				inBracket = false
			}
			continue
		}

		// Check start of comments or quotes outside any quote/bracket
		if ch == '-' && i+1 < n && s[i+1] == '-' {
			inLineComment = true
			i++
			continue
		}
		if ch == '/' && i+1 < n && s[i+1] == '*' {
			inBlockComment = true
			i++
			continue
		}
		if ch == '\'' {
			inSingleQuote = true
			continue
		}
		if ch == '"' {
			inDoubleQuote = true
			continue
		}
		if ch == '[' {
			inBracket = true
			continue
		}

		// Check parentheses depth
		if ch == '(' {
			depth++
			continue
		}
		if ch == ')' {
			if depth > 0 {
				depth--
			}
			continue
		}

		// Delimiter check at depth 0
		if depth == 0 && rune(ch) == delimiter {
			part := strings.TrimSpace(s[start:i])
			parts = append(parts, part)
			start = i + 1
		}
	}

	if start <= n {
		part := strings.TrimSpace(s[start:n])
		if part != "" || len(parts) > 0 {
			parts = append(parts, part)
		}
	}

	return parts
}

// SplitTopLevelTokens splits s by whitespace at depth 0, preserving tokens inside quotes and parentheses.
func SplitTopLevelTokens(s string) []string {
	n := len(s)
	if n == 0 {
		return nil
	}

	var tokens []string
	start := -1
	depth := 0
	inSingleQuote := false
	inDoubleQuote := false
	inBracket := false
	inLineComment := false
	inBlockComment := false

	for i := 0; i < n; i++ {
		ch := s[i]

		if inLineComment {
			if ch == '\n' {
				inLineComment = false
			}
			continue
		}
		if inBlockComment {
			if ch == '*' && i+1 < n && s[i+1] == '/' {
				inBlockComment = false
				i++
			}
			continue
		}

		if inSingleQuote {
			if ch == '\'' {
				if i+1 < n && s[i+1] == '\'' {
					i++
					continue
				}
				inSingleQuote = false
			}
			continue
		}
		if inDoubleQuote {
			if ch == '"' {
				if i+1 < n && s[i+1] == '"' {
					i++
					continue
				}
				inDoubleQuote = false
			}
			continue
		}
		if inBracket {
			if ch == ']' {
				if i+1 < n && s[i+1] == ']' {
					i++
					continue
				}
				inBracket = false
			}
			continue
		}

		if ch == '-' && i+1 < n && s[i+1] == '-' {
			if start != -1 && depth == 0 {
				tokens = append(tokens, s[start:i])
				start = -1
			}
			inLineComment = true
			i++
			continue
		}
		if ch == '/' && i+1 < n && s[i+1] == '*' {
			if start != -1 && depth == 0 {
				tokens = append(tokens, s[start:i])
				start = -1
			}
			inBlockComment = true
			i++
			continue
		}

		if ch == '\'' {
			inSingleQuote = true
			if start == -1 {
				start = i
			}
			continue
		}
		if ch == '"' {
			inDoubleQuote = true
			if start == -1 {
				start = i
			}
			continue
		}
		if ch == '[' {
			inBracket = true
			if start == -1 {
				start = i
			}
			continue
		}

		if ch == '(' {
			depth++
			if start == -1 {
				start = i
			}
			continue
		}
		if ch == ')' {
			if depth > 0 {
				depth--
			}
			continue
		}

		isSpace := unicode.IsSpace(rune(ch))
		if depth == 0 {
			if isSpace {
				if start != -1 {
					tokens = append(tokens, s[start:i])
					start = -1
				}
			} else {
				if start == -1 {
					start = i
				}
			}
		}
	}

	if start != -1 {
		tokens = append(tokens, s[start:n])
	}

	return tokens
}

// ParseOrderBy parses an ORDER BY clause string (e.g. "col1, col2 DESC, COALESCE(col3, 0) ASC")
// into a slice of OrderByItem structs. It correctly handles multiple columns, commas inside functions,
// bracket identifiers, and case-insensitive ASC/DESC directions.
func ParseOrderBy(clause string) []OrderByItem {
	clause = strings.TrimSpace(clause)
	if clause == "" {
		return nil
	}

	parts := SplitTopLevel(clause, ',')
	items := make([]OrderByItem, 0, len(parts))

	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}

		tokens := SplitTopLevelTokens(part)
		if len(tokens) == 0 {
			continue
		}

		desc := false
		var nullsFirst *bool
		colTokens := tokens

		if len(colTokens) >= 3 && strings.EqualFold(colTokens[len(colTokens)-2], "NULLS") {
			nullsDir := strings.TrimRight(colTokens[len(colTokens)-1], ";")
			if strings.EqualFold(nullsDir, "FIRST") {
				nf := true
				nullsFirst = &nf
				colTokens = colTokens[:len(colTokens)-2]
			} else if strings.EqualFold(nullsDir, "LAST") {
				nf := false
				nullsFirst = &nf
				colTokens = colTokens[:len(colTokens)-2]
			}
		}

		if len(colTokens) >= 2 {
			lastToken := strings.TrimRight(colTokens[len(colTokens)-1], ";")
			if strings.EqualFold(lastToken, "DESC") {
				desc = true
				colTokens = colTokens[:len(colTokens)-1]
			} else if strings.EqualFold(lastToken, "ASC") {
				desc = false
				colTokens = colTokens[:len(colTokens)-1]
			}
		}

		colExpr := strings.TrimSpace(strings.Join(colTokens, " "))
		if colExpr == "" {
			continue
		}

		items = append(items, OrderByItem{
			Column:     colExpr,
			Desc:       desc,
			NullsFirst: nullsFirst,
		})
	}

	return items
}

// SplitAndConditions splits a WHERE clause on top-level AND keywords,
// strictly ignoring AND inside quotes ('...', "..."), brackets ([...]), and parentheses ((...)).
// It guarantees that escaped quotes ('' or "") do not falsely toggle quote state.
func SplitAndConditions(where string) []string {
	where = strings.TrimSpace(where)
	if where == "" {
		return nil
	}

	// If WHERE clause contains unparenthesized OR at depth 0,
	// the top-level expression is a disjunction and cannot be split by AND.
	if HasTopLevelOr(where) {
		return []string{where}
	}

	n := len(where)
	var conds []string
	start := 0
	depth := 0
	betweenCount := 0
	inSingleQuote := false
	inDoubleQuote := false
	inBracket := false
	inLineComment := false
	inBlockComment := false

	for i := 0; i < n; i++ {
		ch := where[i]

		if inLineComment {
			if ch == '\n' {
				inLineComment = false
			}
			continue
		}
		if inBlockComment {
			if ch == '*' && i+1 < n && where[i+1] == '/' {
				inBlockComment = false
				i++
			}
			continue
		}

		if inSingleQuote {
			if ch == '\'' {
				if i+1 < n && where[i+1] == '\'' {
					i++
					continue
				}
				inSingleQuote = false
			}
			continue
		}
		if inDoubleQuote {
			if ch == '"' {
				if i+1 < n && where[i+1] == '"' {
					i++
					continue
				}
				inDoubleQuote = false
			}
			continue
		}
		if inBracket {
			if ch == ']' {
				if i+1 < n && where[i+1] == ']' {
					i++
					continue
				}
				inBracket = false
			}
			continue
		}

		if ch == '-' && i+1 < n && where[i+1] == '-' {
			inLineComment = true
			i++
			continue
		}
		if ch == '/' && i+1 < n && where[i+1] == '*' {
			inBlockComment = true
			i++
			continue
		}

		if ch == '\'' {
			inSingleQuote = true
			continue
		}
		if ch == '"' {
			inDoubleQuote = true
			continue
		}
		if ch == '[' {
			inBracket = true
			continue
		}

		if ch == '(' {
			depth++
			continue
		}
		if ch == ')' {
			if depth > 0 {
				depth--
			}
			continue
		}

		if depth == 0 && i+7 <= n {
			word := where[i : i+7]
			if strings.EqualFold(word, "BETWEEN") {
				isLeftBoundary := (i == 0 || isWordBoundary(where[i-1]))
				isRightBoundary := (i+7 == n || isWordBoundary(where[i+7]))
				if isLeftBoundary && isRightBoundary {
					betweenCount++
					i += 6
					continue
				}
			}
		}

		if depth == 0 && i+3 <= n {
			word := where[i : i+3]
			if strings.EqualFold(word, "AND") {
				isLeftBoundary := (i == 0 || isWordBoundary(where[i-1]))
				isRightBoundary := (i+3 == n || isWordBoundary(where[i+3]))
				if isLeftBoundary && isRightBoundary {
					if betweenCount > 0 {
						betweenCount--
						i += 2
						continue
					}
					cond := strings.TrimSpace(where[start:i])
					if cond != "" {
						conds = append(conds, cond)
					}
					i += 2
					start = i + 1
					continue
				}
			}
		}
	}

	if start < n {
		cond := strings.TrimSpace(where[start:n])
		if cond != "" {
			conds = append(conds, cond)
		}
	}

	return conds
}

// HasTopLevelOr checks if a SQL expression contains an unparenthesized, unquoted OR keyword at depth 0.
func HasTopLevelOr(s string) bool {
	n := len(s)
	depth := 0
	inSingleQuote := false
	inDoubleQuote := false
	inBracket := false
	inLineComment := false
	inBlockComment := false

	for i := 0; i < n; i++ {
		ch := s[i]

		if inLineComment {
			if ch == '\n' {
				inLineComment = false
			}
			continue
		}
		if inBlockComment {
			if ch == '*' && i+1 < n && s[i+1] == '/' {
				inBlockComment = false
				i++
			}
			continue
		}

		if inSingleQuote {
			if ch == '\'' {
				if i+1 < n && s[i+1] == '\'' {
					i++
					continue
				}
				inSingleQuote = false
			}
			continue
		}
		if inDoubleQuote {
			if ch == '"' {
				if i+1 < n && s[i+1] == '"' {
					i++
					continue
				}
				inDoubleQuote = false
			}
			continue
		}
		if inBracket {
			if ch == ']' {
				if i+1 < n && s[i+1] == ']' {
					i++
					continue
				}
				inBracket = false
			}
			continue
		}

		if ch == '-' && i+1 < n && s[i+1] == '-' {
			inLineComment = true
			i++
			continue
		}
		if ch == '/' && i+1 < n && s[i+1] == '*' {
			inBlockComment = true
			i++
			continue
		}
		if ch == '\'' {
			inSingleQuote = true
			continue
		}
		if ch == '"' {
			inDoubleQuote = true
			continue
		}
		if ch == '[' {
			inBracket = true
			continue
		}
		if ch == '(' {
			depth++
			continue
		}
		if ch == ')' {
			if depth > 0 {
				depth--
			}
			continue
		}

		if depth == 0 && i+2 <= n {
			word := s[i : i+2]
			if strings.EqualFold(word, "OR") {
				isLeftBoundary := (i == 0 || isWordBoundary(s[i-1]))
				isRightBoundary := (i+2 == n || isWordBoundary(s[i+2]))
				if isLeftBoundary && isRightBoundary {
					return true
				}
			}
		}
	}
	return false
}

// SplitSetClauses parses comma-separated assignment expressions in an UPDATE or MERGE statement
// (e.g. "name = 'Doe, John', count = count + 1, score = COALESCE(src.score, 0)").
// It correctly handles commas inside quotes and parentheses and returns structured SetPair items.
func SplitSetClauses(setClause string) []SetPair {
	rawPairs := SplitTopLevel(setClause, ',')
	var pairs []SetPair

	for _, p := range rawPairs {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}

		eqIdx := FindTopLevelChar(p, '=')
		if eqIdx != -1 {
			col := strings.TrimSpace(p[:eqIdx])
			val := strings.TrimSpace(p[eqIdx+1:])
			pairs = append(pairs, SetPair{
				Column: CleanIdentifier(col),
				Value:  val,
			})
		}
	}

	return pairs
}

// SplitAsAlias checks for a top-level " AS " keyword outside parentheses, brackets, and quotes.
// If found, it returns the trimmed expression, the unquoted alias, and true.
// Otherwise, it returns the original item trimmed, empty alias, and false.
func SplitAsAlias(item string) (expr string, alias string, hasAs bool) {
	item = strings.TrimSpace(item)
	n := len(item)
	if n == 0 {
		return "", "", false
	}

	depth := 0
	inSingleQuote := false
	inDoubleQuote := false
	inBracket := false

	for i := 0; i < n; i++ {
		ch := item[i]

		if inSingleQuote {
			if ch == '\'' {
				if i+1 < n && item[i+1] == '\'' {
					i++
					continue
				}
				inSingleQuote = false
			}
			continue
		}
		if inDoubleQuote {
			if ch == '"' {
				if i+1 < n && item[i+1] == '"' {
					i++
					continue
				}
				inDoubleQuote = false
			}
			continue
		}
		if inBracket {
			if ch == ']' {
				if i+1 < n && item[i+1] == ']' {
					i++
					continue
				}
				inBracket = false
			}
			continue
		}

		if ch == '\'' {
			inSingleQuote = true
			continue
		}
		if ch == '"' {
			inDoubleQuote = true
			continue
		}
		if ch == '[' {
			inBracket = true
			continue
		}

		if ch == '(' {
			depth++
			continue
		}
		if ch == ')' {
			if depth > 0 {
				depth--
			}
			continue
		}

		if depth == 0 && i+4 <= n {
			candidate := item[i : i+4]
			if strings.EqualFold(candidate, " AS ") {
				expr = strings.TrimSpace(item[:i])
				rawAlias := strings.TrimSpace(item[i+4:])
				alias = CleanIdentifier(rawAlias)
				return expr, alias, true
			}
		}
	}

	return item, "", false
}

var nonAliasKeywords = map[string]struct{}{
	"AND": {}, "OR": {}, "NOT": {}, "IS": {}, "IN": {}, "LIKE": {}, "BETWEEN": {},
	"THEN": {}, "ELSE": {}, "WHEN": {}, "CASE": {}, "END": {}, "ASC": {}, "DESC": {},
	"NULL": {}, "TRUE": {}, "FALSE": {}, "FROM": {}, "WHERE": {}, "JOIN": {}, "ON": {},
	"GROUP": {}, "BY": {}, "HAVING": {}, "ORDER": {}, "SELECT": {}, "UNION": {},
	"EXCEPT": {}, "INTERSECT": {}, "LIMIT": {}, "OFFSET": {}, "TOP": {}, "DISTINCT": {},
	"ALL": {}, "AS": {}, "INTO": {}, "OVER": {}, "PARTITION": {}, "WINDOW": {},
	"ROWS": {}, "RANGE": {}, "FOR": {}, "WITH": {}, "WITHIN": {},
}

var operatorKeywords = map[string]struct{}{
	"AND": {}, "OR": {}, "NOT": {}, "IS": {}, "IN": {}, "LIKE": {}, "BETWEEN": {},
	"THEN": {}, "ELSE": {}, "WHEN": {}, "CASE": {}, "FOR": {}, "FROM": {}, "OVER": {},
	"BY": {}, "WITH": {}, "WITHIN": {}, "AS": {},
}

// SplitProjectionAlias splits a projection item into an expression and alias.
// It handles both explicit aliases ("expr AS alias") and implicit aliases ("expr alias").
// An implicit alias must be a trailing identifier preceded by an expression (e.g. "COUNT(*) col2",
// "a + b total", "tab.col my_col", "32 val").
// If the trailing identifier is an operand of an operator (e.g. "+ b", "= c", "AND d"), it is not an alias.
func SplitProjectionAlias(item string) (expr string, alias string, hasAlias bool) {
	item = strings.TrimSpace(item)
	if item == "" {
		return "", "", false
	}

	if exp, al, hasAs := SplitAsAlias(item); hasAs {
		return exp, al, true
	}

	// Single variable tokens (@var, @@identity) without whitespace never have implicit aliases
	if strings.HasPrefix(item, "@") && !strings.ContainsAny(item, " \t\r\n") {
		return item, "", false
	}

	n := len(item)
	// Check if ends with bracketed identifier: [...]
	if item[n-1] == ']' {
		openIdx := strings.LastIndexByte(item, '[')
		if openIdx > 0 {
			prefix := strings.TrimRight(item[:openIdx], " \t\r\n")
			if prefix != "" && !isPrefixEndingWithOp(prefix) {
				return prefix, CleanIdentifier(item[openIdx:]), true
			}
		}
		return item, "", false
	}

	// Check if ends with quoted identifier: "..." or `...`
	if item[n-1] == '"' || item[n-1] == '`' {
		quoteChar := item[n-1]
		openIdx := strings.LastIndexByte(item[:n-1], quoteChar)
		if openIdx > 0 {
			prefix := strings.TrimRight(item[:openIdx], " \t\r\n")
			if prefix != "" && !isPrefixEndingWithOp(prefix) {
				return prefix, CleanIdentifier(item[openIdx:]), true
			}
		}
		return item, "", false
	}

	// Scan backward for standard identifier (letters, digits, underscores, dollar)
	i := n - 1
	for i >= 0 && (isIdentByte(item[i]) || item[i] == '$') {
		i--
	}
	// An identifier cannot start with a digit
	aliasStart := i + 1
	if aliasStart >= n || (item[aliasStart] >= '0' && item[aliasStart] <= '9') {
		return item, "", false
	}

	rawAlias := item[aliasStart:]
	upperAlias := strings.ToUpper(rawAlias)
	if _, isReserved := nonAliasKeywords[upperAlias]; isReserved {
		return item, "", false
	}

	prefix := strings.TrimRight(item[:aliasStart], " \t\r\n")
	if prefix == "" || isPrefixEndingWithOp(prefix) {
		return item, "", false
	}

	return prefix, CleanIdentifier(rawAlias), true
}

func isIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func isPrefixEndingWithOp(prefix string) bool {
	if prefix == "" {
		return true
	}
	lastChar := prefix[len(prefix)-1]
	// Check operator characters
	switch lastChar {
	case '+', '-', '*', '/', '%', '=', '<', '>', '!', '~', '^', '&', '|', ',', '(', '[', '.', '@', ':', ';':
		return true
	}
	// Check operator keywords (find last word in prefix)
	i := len(prefix) - 1
	for i >= 0 && isIdentByte(prefix[i]) {
		i--
	}
	lastWord := strings.ToUpper(prefix[i+1:])
	if _, isOpKw := operatorKeywords[lastWord]; isOpKw {
		return true
	}
	return false
}

func isWhitespaceByte(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

// SkipWhitespaceAndComments advances the index past any spaces, tabs, newlines,
// and SQL comments (-- ... and /* ... */).
func SkipWhitespaceAndComments(s string, start int) int {
	return skipWhitespaceAndComments(s, start)
}

// StripLeadingComments removes leading SQL line comments (--), block comments (/* */),
// and whitespace from s.
func StripLeadingComments(s string) string {
	idx := skipWhitespaceAndComments(s, 0)
	if idx >= len(s) {
		return ""
	}
	return s[idx:]
}

// skipWhitespaceAndComments advances the index past any spaces, tabs, newlines,
// and SQL comments (-- ... and /* ... */).
func skipWhitespaceAndComments(s string, start int) int {
	n := len(s)
	curr := start
	for curr < n {
		ch := s[curr]
		if isWhitespaceByte(ch) {
			curr++
			continue
		}
		if ch == '-' && curr+1 < n && s[curr+1] == '-' {
			curr += 2
			for curr < n && s[curr] != '\n' {
				curr++
			}
			if curr < n && s[curr] == '\n' {
				curr++
			}
			continue
		}
		if ch == '/' && curr+1 < n && s[curr+1] == '*' {
			curr += 2
			for curr+1 < n && !(s[curr] == '*' && s[curr+1] == '/') {
				curr++
			}
			if curr+1 < n {
				curr += 2 // Skip */
			} else {
				curr = n
			}
			continue
		}
		break
	}
	return curr
}

// matchWordsAt checks if words match in sequence starting at index start in s.
// Between consecutive words, arbitrary whitespace (spaces, tabs, newlines) and
// comments (-- ... and /* ... */) are transparently accepted.
// Returns the index after the matched sequence and true on success.
func matchWordsAt(s string, start int, words []string) (int, bool) {
	n := len(s)
	curr := start

	// Check left boundary for first word
	if curr > 0 && !isWordBoundary(s[curr-1]) {
		return 0, false
	}

	for wIdx, word := range words {
		if wIdx > 0 {
			// Between words, there MUST be at least one whitespace or comment character
			next := skipWhitespaceAndComments(s, curr)
			if next == curr {
				return 0, false
			}
			curr = next
		}

		wLen := len(word)
		if curr+wLen > n {
			return 0, false
		}
		if !strings.EqualFold(s[curr:curr+wLen], word) {
			return 0, false
		}
		curr += wLen
		// Right boundary of this word
		if curr < n && !isWordBoundary(s[curr]) {
			return 0, false
		}
	}

	return curr, true
}

// HasPrefixKeyword checks whether the statement starts with keyword at top level,
// ignoring leading whitespace and SQL comments (-- ... and /* ... */).
// Multi-word keywords (e.g. "CREATE TABLE") accept arbitrary whitespace and comments between words.
func HasPrefixKeyword(s string, keyword string) bool {
	var wordBuf [8]string
	words := splitKeywordWords(keyword, &wordBuf)
	if len(words) == 0 {
		return false
	}
	start := skipWhitespaceAndComments(s, 0)
	if start >= len(s) {
		return false
	}
	_, ok := matchWordsAt(s, start, words)
	return ok
}

// HasAnyPrefixKeyword checks whether the statement starts with ANY of the specified keywords at top level,
// safely skipping leading whitespace and SQL comments (-- ... and /* ... */) only ONCE.
func HasAnyPrefixKeyword(s string, keywords ...string) bool {
	if len(keywords) == 0 {
		return false
	}
	start := skipWhitespaceAndComments(s, 0)
	if start >= len(s) {
		return false
	}

	var wordBuf [8]string
	for _, kw := range keywords {
		words := splitKeywordWords(kw, &wordBuf)
		if len(words) == 0 {
			continue
		}
		if _, ok := matchWordsAt(s, start, words); ok {
			return true
		}
	}
	return false
}

// TrimPrefixKeyword tests if s begins with the given keyword (case-insensitively, respecting comments/spaces and word boundaries).
// If it matches, it returns the remainder of the string after the keyword (with leading/trailing whitespace trimmed) and true.
// Otherwise it returns original s and false.
func TrimPrefixKeyword(s string, keyword string) (string, bool) {
	var wordBuf [8]string
	words := splitKeywordWords(keyword, &wordBuf)
	if len(words) == 0 {
		return s, false
	}
	start := skipWhitespaceAndComments(s, 0)
	if start >= len(s) {
		return s, false
	}
	endIdx, ok := matchWordsAt(s, start, words)
	if ok {
		return strings.TrimSpace(s[endIdx:]), true
	}
	return s, false
}

// TrimAnyPrefixKeyword tries each keyword prefix in order and returns the trimmed remainder upon the first match.
func TrimAnyPrefixKeyword(s string, keywords ...string) (string, bool) {
	for _, kw := range keywords {
		if rem, ok := TrimPrefixKeyword(s, kw); ok {
			return rem, true
		}
	}
	return s, false
}

// splitKeywordWords splits keyword on ASCII whitespace into buf without heap allocation for <= 8 words.
func splitKeywordWords(keyword string, buf *[8]string) []string {
	// Fast-path for common single-word keywords without spaces/tabs/newlines
	hasSpace := false
	for i := 0; i < len(keyword); i++ {
		b := keyword[i]
		if b == ' ' || b == '\t' || b == '\n' || b == '\r' {
			hasSpace = true
			break
		}
	}
	if !hasSpace {
		if len(keyword) == 0 {
			return nil
		}
		buf[0] = keyword
		return buf[:1]
	}

	count := 0
	i := 0
	n := len(keyword)
	for i < n {
		for i < n && (keyword[i] == ' ' || keyword[i] == '\t' || keyword[i] == '\n' || keyword[i] == '\r') {
			i++
		}
		if i >= n {
			break
		}
		start := i
		for i < n && keyword[i] != ' ' && keyword[i] != '\t' && keyword[i] != '\n' && keyword[i] != '\r' {
			i++
		}
		if count >= len(buf) {
			return strings.Fields(keyword)
		}
		buf[count] = keyword[start:i]
		count++
	}
	return buf[:count]
}

// scanKeyword scans s for standalone occurrences of keyword outside single quotes,
// double quotes, brackets, and comments.
// If keyword consists of multiple words (e.g. "IF EXISTS", "WITHIN GROUP"), arbitrary
// whitespace (spaces, tabs, newlines) between the words is transparently matched.
// If allowInsideParens is true, matches inside nested parentheses are accepted.
// If firstOnly is true, scanning stops immediately upon the first match.
func scanKeyword(s string, keyword string, allowInsideParens bool, firstOnly bool) []int {
	_, indices := scanKeywordCore(s, keyword, allowInsideParens, firstOnly)
	return indices
}

func scanKeywordCore(s string, keyword string, allowInsideParens bool, firstOnly bool) (int, []int) {
	var wordBuf [8]string
	words := splitKeywordWords(keyword, &wordBuf)
	if len(words) == 0 {
		return -1, nil
	}
	n := len(s)
	firstWordLen := len(words[0])
	if n < firstWordLen {
		return -1, nil
	}

	var indices []int
	depth := 0
	inSingleQuote := false
	inDoubleQuote := false
	inBracket := false
	inLineComment := false
	inBlockComment := false

	for i := 0; i <= n-firstWordLen; i++ {
		ch := s[i]

		if inLineComment {
			if ch == '\n' {
				inLineComment = false
			}
			continue
		}
		if inBlockComment {
			if ch == '*' && i+1 < n && s[i+1] == '/' {
				inBlockComment = false
				i++
			}
			continue
		}

		if inSingleQuote {
			if ch == '\'' {
				if i+1 < n && s[i+1] == '\'' {
					i++
					continue
				}
				inSingleQuote = false
			}
			continue
		}
		if inDoubleQuote {
			if ch == '"' {
				if i+1 < n && s[i+1] == '"' {
					i++
					continue
				}
				inDoubleQuote = false
			}
			continue
		}
		if inBracket {
			if ch == ']' {
				if i+1 < n && s[i+1] == ']' {
					i++
					continue
				}
				inBracket = false
			}
			continue
		}

		// Check start of comments or quotes outside any quote/bracket
		if ch == '-' && i+1 < n && s[i+1] == '-' {
			inLineComment = true
			i++
			continue
		}
		if ch == '/' && i+1 < n && s[i+1] == '*' {
			inBlockComment = true
			i++
			continue
		}

		if ch == '\'' {
			inSingleQuote = true
			continue
		}
		if ch == '"' {
			inDoubleQuote = true
			continue
		}
		if ch == '[' {
			inBracket = true
			continue
		}

		if ch == '(' {
			depth++
			continue
		}
		if ch == ')' {
			if depth > 0 {
				depth--
			}
			continue
		}

		if depth == 0 || allowInsideParens {
			if end, ok := matchWordsAt(s, i, words); ok {
				if firstOnly {
					return i, nil
				}
				indices = append(indices, i)
				i = end - 1
			}
		}
	}

	return -1, indices
}

// FindAllTopLevelKeyword returns all starting byte indices of standalone keyword in s
// occurring at depth 0 outside single/double quotes, brackets, comments, and parentheses.
func FindAllTopLevelKeyword(s string, keyword string) []int {
	return scanKeyword(s, keyword, false, false)
}

// ContainsKeyword reports whether keyword appears as a standalone token in s
// outside single quotes, double quotes, brackets, and comments.
// If allowInsideParens is true, occurrences inside nested parentheses (e.g. "(a = 1 OR b = 2)")
// are matched; otherwise only depth-0 occurrences are matched.
func ContainsKeyword(s string, keyword string, allowInsideParens bool) bool {
	idx, _ := scanKeywordCore(s, keyword, allowInsideParens, true)
	return idx != -1
}

// FindTopLevelKeyword finds the byte index of a keyword (e.g. "FROM") in s where:
// 1. It is outside single/double quotes, brackets, and parentheses (depth == 0).
// 2. It is flanked by word boundaries (spaces, punctuation, or string start/end).
// Returns -1 if not found.
func FindTopLevelKeyword(s string, keyword string) int {
	return FindKeyword(s, keyword, false)
}

// FindKeyword finds the byte index of a keyword in s outside single/double quotes, brackets, and comments.
// If allowInsideParens is true, occurrences inside nested parentheses are matched.
// Returns -1 if not found.
func FindKeyword(s string, keyword string, allowInsideParens bool) int {
	idx, _ := scanKeywordCore(s, keyword, allowInsideParens, true)
	return idx
}

// ContainsIdentifier checks whether ident appears as a standalone or dot-qualified
// identifier (e.g. "indisprimary" or "i.indisprimary") outside SQL quotes, brackets, and comments.
func ContainsIdentifier(s, ident string) bool {
	if ident == "" || len(s) < len(ident) {
		return false
	}
	isIdent := func(b byte) bool {
		return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
	}
	inSingle, inDouble, inBracket := false, false, false
	inLine, inBlock := false, false
	n := len(s)
	k := len(ident)
	for i := 0; i < n; i++ {
		c := s[i]
		if inLine {
			if c == '\n' {
				inLine = false
			}
			continue
		}
		if inBlock {
			if c == '*' && i+1 < n && s[i+1] == '/' {
				inBlock = false
				i++
			}
			continue
		}
		if inSingle {
			if c == '\'' {
				if i+1 < n && s[i+1] == '\'' {
					i++
				} else {
					inSingle = false
				}
			}
			continue
		}
		if inDouble {
			if c == '"' {
				if i+1 < n && s[i+1] == '"' {
					i++
				} else {
					inDouble = false
				}
			}
			continue
		}
		if inBracket {
			if c == ']' {
				inBracket = false
			}
			continue
		}
		if c == '-' && i+1 < n && s[i+1] == '-' {
			inLine = true
			i++
			continue
		}
		if c == '/' && i+1 < n && s[i+1] == '*' {
			inBlock = true
			i++
			continue
		}
		if c == '\'' {
			inSingle = true
			continue
		}
		if c == '"' {
			inDouble = true
			continue
		}
		if c == '[' {
			inBracket = true
			continue
		}
		if i+k <= n && strings.EqualFold(s[i:i+k], ident) {
			prevOK := i == 0 || !isIdent(s[i-1])
			nextOK := i+k == n || !isIdent(s[i+k])
			if prevOK && nextOK {
				return true
			}
		}
	}
	return false
}

// KeywordMatch represents a matched keyword token at depth 0.
type KeywordMatch struct {
	Pos     int
	End     int
	Keyword string
}

type parsedKW struct {
	raw   string
	words []string
}

// FindAllTopLevelAnyKeywords returns all starting byte indices and matched keyword strings in s
// occurring at depth 0 outside single/double quotes, brackets, comments, and parentheses.
// Keywords are checked in the provided order at each match position (pass longer multi-word variants first).
func FindAllTopLevelAnyKeywords(s string, keywords ...string) []KeywordMatch {
	if len(keywords) == 0 {
		return nil
	}
	var parsed []parsedKW
	minWordLen := 1000000
	for _, kw := range keywords {
		w := strings.Fields(kw)
		if len(w) > 0 {
			parsed = append(parsed, parsedKW{raw: kw, words: w})
			if len(w[0]) < minWordLen {
				minWordLen = len(w[0])
			}
		}
	}
	n := len(s)
	if n < minWordLen || len(parsed) == 0 {
		return nil
	}

	var matches []KeywordMatch
	depth := 0
	inSingleQuote := false
	inDoubleQuote := false
	inBracket := false
	inLineComment := false
	inBlockComment := false

	for i := 0; i < n; i++ {
		ch := s[i]

		if inLineComment {
			if ch == '\n' {
				inLineComment = false
			}
			continue
		}
		if inBlockComment {
			if ch == '*' && i+1 < n && s[i+1] == '/' {
				inBlockComment = false
				i++
			}
			continue
		}

		if inSingleQuote {
			if ch == '\'' {
				if i+1 < n && s[i+1] == '\'' {
					i++
					continue
				}
				inSingleQuote = false
			}
			continue
		}
		if inDoubleQuote {
			if ch == '"' {
				if i+1 < n && s[i+1] == '"' {
					i++
					continue
				}
				inDoubleQuote = false
			}
			continue
		}
		if inBracket {
			if ch == ']' {
				if i+1 < n && s[i+1] == ']' {
					i++
					continue
				}
				inBracket = false
			}
			continue
		}

		// Check start of comments or quotes outside any quote/bracket
		if ch == '-' && i+1 < n && s[i+1] == '-' {
			inLineComment = true
			i++
			continue
		}
		if ch == '/' && i+1 < n && s[i+1] == '*' {
			inBlockComment = true
			i++
			continue
		}

		if ch == '\'' {
			inSingleQuote = true
			continue
		}
		if ch == '"' {
			inDoubleQuote = true
			continue
		}
		if ch == '[' {
			inBracket = true
			continue
		}

		if ch == '(' {
			depth++
			continue
		}
		if ch == ')' {
			if depth > 0 {
				depth--
			}
			continue
		}

		if depth == 0 {
			for _, kw := range parsed {
				if end, ok := matchWordsAt(s, i, kw.words); ok {
					matches = append(matches, KeywordMatch{Pos: i, End: end, Keyword: kw.raw})
					i = end - 1
					break
				}
			}
		}
	}

	return matches
}

// HasSuffixKeyword checks whether s ends with keyword (case-insensitively),
// ignoring trailing whitespace and comments, and ensuring a word boundary before the keyword.
func HasSuffixKeyword(s string, keyword string) bool {
	trimmed := strings.TrimRight(s, " \t\r\n")
	for {
		if strings.HasSuffix(trimmed, "*/") {
			if idx := strings.LastIndex(trimmed, "/*"); idx != -1 {
				trimmed = strings.TrimRight(trimmed[:idx], " \t\r\n")
				continue
			}
		}
		break
	}
	kwLen := len(keyword)
	if len(trimmed) < kwLen {
		return false
	}
	if !strings.EqualFold(trimmed[len(trimmed)-kwLen:], keyword) {
		return false
	}
	// Check word boundary before keyword
	beforeIdx := len(trimmed) - kwLen - 1
	if beforeIdx >= 0 {
		ch := trimmed[beforeIdx]
		if IsIdentChar(ch) || ch == '@' || ch == '#' {
			return false
		}
	}
	return true
}

// HasAnySuffixKeyword checks whether s ends with any of the specified keywords.
func HasAnySuffixKeyword(s string, keywords ...string) bool {
	for _, kw := range keywords {
		if HasSuffixKeyword(s, kw) {
			return true
		}
	}
	return false
}

// FindAllQueryLevelKeywords returns all starting byte indices of standalone keyword in s
// that occur at the current query level, meaning outside single/double quotes, brackets,
// comments, and not enclosed inside an inner subquery (e.g. (SELECT ...) or (WITH ...)).
// Crucially, grouping parentheses like "(a = 1 AND EXISTS (...))" are traversed because
// they do not introduce a separate query level.
func FindAllQueryLevelKeywords(s string, keyword string) []int {
	var wordBuf [8]string
	words := splitKeywordWords(keyword, &wordBuf)
	if len(words) == 0 {
		return nil
	}
	n := len(s)
	firstWordLen := len(words[0])
	if n < firstWordLen {
		return nil
	}

	var indices []int
	subqueryDepth := 0
	var isSubqueryParen []bool

	inSingleQuote := false
	inDoubleQuote := false
	inBracket := false
	inLineComment := false
	inBlockComment := false

	for i := 0; i < n; i++ {
		ch := s[i]

		if inLineComment {
			if ch == '\n' {
				inLineComment = false
			}
			continue
		}
		if inBlockComment {
			if ch == '*' && i+1 < n && s[i+1] == '/' {
				inBlockComment = false
				i++
			}
			continue
		}

		if inSingleQuote {
			if ch == '\'' {
				if i+1 < n && s[i+1] == '\'' {
					i++
					continue
				}
				inSingleQuote = false
			}
			continue
		}
		if inDoubleQuote {
			if ch == '"' {
				if i+1 < n && s[i+1] == '"' {
					i++
					continue
				}
				inDoubleQuote = false
			}
			continue
		}
		if inBracket {
			if ch == ']' {
				if i+1 < n && s[i+1] == ']' {
					i++
					continue
				}
				inBracket = false
			}
			continue
		}

		if ch == '-' && i+1 < n && s[i+1] == '-' {
			inLineComment = true
			i++
			continue
		}
		if ch == '/' && i+1 < n && s[i+1] == '*' {
			inBlockComment = true
			i++
			continue
		}

		if ch == '\'' {
			inSingleQuote = true
			continue
		}
		if ch == '"' {
			inDoubleQuote = true
			continue
		}
		if ch == '[' {
			inBracket = true
			continue
		}

		if ch == '(' {
			nextNonSpace := SkipWhitespaceAndComments(s, i+1)
			isSub := false
			if nextNonSpace < n {
				if HasPrefixKeyword(s[nextNonSpace:], "SELECT") || HasPrefixKeyword(s[nextNonSpace:], "WITH") {
					isSub = true
				}
			}
			isSubqueryParen = append(isSubqueryParen, isSub)
			if isSub {
				subqueryDepth++
			}
			continue
		}
		if ch == ')' {
			if len(isSubqueryParen) > 0 {
				last := isSubqueryParen[len(isSubqueryParen)-1]
				isSubqueryParen = isSubqueryParen[:len(isSubqueryParen)-1]
				if last && subqueryDepth > 0 {
					subqueryDepth--
				}
			}
			continue
		}

		if subqueryDepth == 0 && i <= n-firstWordLen {
			if end, ok := matchWordsAt(s, i, words); ok {
				indices = append(indices, i)
				i = end - 1
			}
		}
	}

	return indices
}

// SplitJoinCond splits a simple or parenthesized join condition (e.g. "a.id = b.id", "(a.id = b.id)")
// by the top-level '=' operator. It returns leftKey and rightKey trimmed, or empty strings if invalid.
func SplitJoinCond(cond string) (string, string) {
	cond = strings.TrimSpace(cond)
	// Strip optional outer parentheses if wrapping the entire condition
	for strings.HasPrefix(cond, "(") && strings.HasSuffix(cond, ")") {
		// Only strip if parentheses match depth 0
		trimmed := strings.TrimSpace(cond[1 : len(cond)-1])
		if isBalanced(trimmed) {
			cond = trimmed
		} else {
			break
		}
	}

	eqIdx := FindTopLevelChar(cond, '=')
	if eqIdx != -1 {
		left := strings.TrimSpace(cond[:eqIdx])
		right := strings.TrimSpace(cond[eqIdx+1:])
		return left, right
	}

	return "", ""
}

// CleanIdentifier strips quotes (`"`, `'`), backticks (```), and brackets (`[`, `]`) from an identifier,
// unescaping doubled delimiters (`]]` -> `]`, `""` -> `"`, `''` -> `'`).
func CleanIdentifier(s string) string {
	s = strings.TrimSpace(StripLeadingComments(s))
	if (strings.HasPrefix(s, "N'") || strings.HasPrefix(s, "n'") || strings.HasPrefix(s, "E'") || strings.HasPrefix(s, "e'")) && strings.HasSuffix(s, "'") && len(s) >= 3 {
		s = s[2 : len(s)-1]
		return strings.ReplaceAll(s, "''", "'")
	}
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") && len(s) >= 2 {
		inner := s[1 : len(s)-1]
		return strings.ReplaceAll(inner, "]]", "]")
	}
	if strings.HasPrefix(s, "\"") && strings.HasSuffix(s, "\"") && len(s) >= 2 {
		inner := s[1 : len(s)-1]
		return strings.ReplaceAll(inner, `""`, `"`)
	}
	if strings.HasPrefix(s, "`") && strings.HasSuffix(s, "`") && len(s) >= 2 {
		inner := s[1 : len(s)-1]
		return strings.ReplaceAll(inner, "``", "`")
	}
	if strings.HasPrefix(s, "'") && strings.HasSuffix(s, "'") && len(s) >= 2 {
		inner := s[1 : len(s)-1]
		return strings.ReplaceAll(inner, "''", "'")
	}
	return strings.Trim(s, "\"`'[]")
}

// UnquoteSQLString unquotes a SQL string literal, correctly handling outer quotes and escaped '' quotes.
func UnquoteSQLString(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && ((s[0] == '\'' && s[len(s)-1] == '\'') || (s[0] == '"' && s[len(s)-1] == '"')) {
		quote := s[0]
		inner := s[1 : len(s)-1]
		if quote == '\'' {
			return strings.ReplaceAll(inner, "''", "'")
		}
		return strings.ReplaceAll(inner, `""`, `"`)
	}
	return s
}

// NormalizeSequenceName sanitizes a sequence relation name from SQL calls like
// nextval('my_seq'), nextval('my_seq'::regclass), nextval('public.my_seq'), nextval('"My_Seq"').
// It strips PostgreSQL explicit type casts (e.g. ::regclass, ::text), quotes, schema prefixes, and converts to lowercase.
func NormalizeSequenceName(s string) string {
	s = strings.TrimSpace(s)
	if castIdx := strings.Index(s, "::"); castIdx != -1 {
		s = strings.TrimSpace(s[:castIdx])
	}
	s = CleanIdentifier(s)
	if dot := strings.LastIndex(s, "."); dot != -1 {
		s = s[dot+1:]
	}
	s = CleanIdentifier(s)
	return strings.ToLower(s)
}

// NormalizeRelationName sanitizes relation names for functions like to_regclass('public.accounts') or 'tbl'::regclass.
// Returns (schema, relname). If no schema is specified, schema is empty and relname is lowercased.
// Strictly conforms to [Invariant 7: Zero-Regex] and [RULE:ModularAbstraction].
func NormalizeRelationName(s string) (string, string) {
	s = strings.TrimSpace(s)
	if castIdx := strings.Index(s, "::"); castIdx != -1 {
		s = strings.TrimSpace(s[:castIdx])
	}
	s = strings.Trim(s, "'\"[] \t\r\n")
	if dot := strings.Index(s, "."); dot != -1 {
		schema := strings.Trim(s[:dot], "'\"[] \t\r\n")
		rel := strings.Trim(s[dot+1:], "'\"[] \t\r\n")
		return strings.ToLower(schema), strings.ToLower(rel)
	}
	return "", strings.ToLower(s)
}

// UnescapePostgresStringLiteral decodes PostgreSQL E'...' escape sequences.
func UnescapePostgresStringLiteral(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	n := len(s)
	for i := 0; i < n; i++ {
		ch := s[i]
		if ch == '\'' && i+1 < n && s[i+1] == '\'' {
			b.WriteByte('\'')
			i++
			continue
		}
		if ch == '\\' && i+1 < n {
			i++
			esc := s[i]
			switch esc {
			case 'b':
				b.WriteByte('\b')
			case 'f':
				b.WriteByte('\f')
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case '\\':
				b.WriteByte('\\')
			case '\'':
				b.WriteByte('\'')
			case '"':
				b.WriteByte('"')
			case 'x', 'X':
				hexVal := 0
				digits := 0
				for digits < 2 && i+1 < n {
					nextCh := s[i+1]
					var d int
					if nextCh >= '0' && nextCh <= '9' {
						d = int(nextCh - '0')
					} else if nextCh >= 'a' && nextCh <= 'f' {
						d = int(nextCh-'a') + 10
					} else if nextCh >= 'A' && nextCh <= 'F' {
						d = int(nextCh-'A') + 10
					} else {
						break
					}
					hexVal = (hexVal << 4) | d
					digits++
					i++
				}
				if digits > 0 {
					b.WriteByte(byte(hexVal))
				} else {
					b.WriteByte('x')
				}
			case '0', '1', '2', '3', '4', '5', '6', '7':
				octVal := int(esc - '0')
				digits := 1
				for digits < 3 && i+1 < n {
					nextCh := s[i+1]
					if nextCh >= '0' && nextCh <= '7' {
						octVal = (octVal << 3) | int(nextCh-'0')
						digits++
						i++
					} else {
						break
					}
				}
				b.WriteByte(byte(octVal))
			default:
				b.WriteByte(esc)
			}
			continue
		}
		b.WriteByte(ch)
	}
	return b.String()
}

// FindTopLevelChar finds the byte index of target in s outside quotes, brackets, and parentheses (depth == 0).
func FindTopLevelChar(s string, target byte) int {
	n := len(s)
	depth := 0
	inSingleQuote := false
	inDoubleQuote := false
	inBracket := false
	inLineComment := false
	inBlockComment := false

	for i := 0; i < n; i++ {
		ch := s[i]

		if inLineComment {
			if ch == '\n' {
				inLineComment = false
			}
			continue
		}
		if inBlockComment {
			if ch == '*' && i+1 < n && s[i+1] == '/' {
				inBlockComment = false
				i++
			}
			continue
		}

		if inSingleQuote {
			if ch == '\'' {
				if i+1 < n && s[i+1] == '\'' {
					i++
					continue
				}
				inSingleQuote = false
			}
			continue
		}
		if inDoubleQuote {
			if ch == '"' {
				if i+1 < n && s[i+1] == '"' {
					i++
					continue
				}
				inDoubleQuote = false
			}
			continue
		}
		if inBracket {
			if ch == ']' {
				if i+1 < n && s[i+1] == ']' {
					i++
					continue
				}
				inBracket = false
			}
			continue
		}

		if ch == '-' && i+1 < n && s[i+1] == '-' {
			inLineComment = true
			i++
			continue
		}
		if ch == '/' && i+1 < n && s[i+1] == '*' {
			inBlockComment = true
			i++
			continue
		}

		if ch == '\'' {
			inSingleQuote = true
			continue
		}
		if ch == '"' {
			inDoubleQuote = true
			continue
		}
		if ch == '[' {
			inBracket = true
			continue
		}

		if depth == 0 && ch == target {
			return i
		}

		if ch == '(' {
			depth++
			continue
		}
		if ch == ')' {
			if depth > 0 {
				depth--
			}
			continue
		}
	}

	return -1
}

// FindLastTopLevelPgCast finds the outermost PostgreSQL ::type cast operator outside quotes,
// comments, brackets, and parentheses (at depth 0).
func FindLastTopLevelPgCast(s string) (base string, castType string, ok bool) {
	n := len(s)
	depth := 0
	inSingleQuote := false
	inDoubleQuote := false
	inBracket := false
	inLineComment := false
	inBlockComment := false

	lastCastIdx := -1

	for i := 0; i < n; i++ {
		ch := s[i]

		if inLineComment {
			if ch == '\n' {
				inLineComment = false
			}
			continue
		}
		if inBlockComment {
			if ch == '*' && i+1 < n && s[i+1] == '/' {
				inBlockComment = false
				i++
			}
			continue
		}

		if inSingleQuote {
			if ch == '\'' {
				if i+1 < n && s[i+1] == '\'' {
					i++
					continue
				}
				inSingleQuote = false
			}
			continue
		}
		if inDoubleQuote {
			if ch == '"' {
				if i+1 < n && s[i+1] == '"' {
					i++
					continue
				}
				inDoubleQuote = false
			}
			continue
		}
		if inBracket {
			if ch == ']' {
				if i+1 < n && s[i+1] == ']' {
					i++
					continue
				}
				inBracket = false
			}
			continue
		}

		if ch == '-' && i+1 < n && s[i+1] == '-' {
			inLineComment = true
			i++
			continue
		}
		if ch == '/' && i+1 < n && s[i+1] == '*' {
			inBlockComment = true
			i++
			continue
		}

		if ch == '\'' {
			inSingleQuote = true
			continue
		}
		if ch == '"' {
			inDoubleQuote = true
			continue
		}
		if ch == '[' {
			inBracket = true
			continue
		}

		if ch == '(' {
			depth++
			continue
		}
		if ch == ')' {
			if depth > 0 {
				depth--
			}
			continue
		}

		if depth == 0 && ch == ':' && i+1 < n && s[i+1] == ':' {
			lastCastIdx = i
			i++ // skip adjacent ':'
		}
	}

	if lastCastIdx == -1 {
		return "", "", false
	}

	rawBase := strings.TrimSpace(s[:lastCastIdx])
	rawType := strings.TrimSpace(s[lastCastIdx+2:])
	if rawBase == "" || rawType == "" {
		return "", "", false
	}

	if !isValidCastType(rawType) {
		return "", "", false
	}

	return rawBase, rawType, true
}

func isValidCastType(t string) bool {
	t = strings.TrimSpace(t)
	if t == "" {
		return false
	}
	depth := 0
	for i := 0; i < len(t); i++ {
		ch := t[i]
		if ch == '(' {
			depth++
			continue
		}
		if ch == ')' {
			if depth <= 0 {
				return false
			}
			depth--
			continue
		}
		if depth == 0 {
			switch ch {
			case '\'', '"', ';', ',', '+', '*', '/', '=', '<', '>', '!', '%', '&', '|', '^', ':':
				return false
			case '-':
				return false
			}
		}
	}
	return depth == 0
}


// IsWordBoundary returns true if ch represents a word boundary separator in SQL.
func IsWordBoundary(ch byte) bool {
	return isWordBoundary(ch)
}

// IsSubqueryHashSetToken reports whether s matches the synthetic materialized subquery token pattern (__subq_hashset_<id>__).
func IsSubqueryHashSetToken(s string) bool {
	return strings.HasPrefix(s, "__subq_hashset_") && strings.HasSuffix(s, "__")
}

// IsColumnIdent checks whether s represents a potential column identifier rather than a literal constant,
// boolean/NULL literal, or arithmetic/operator expression.
func IsColumnIdent(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	if IsSubqueryHashSetToken(s) {
		return false
	}
	// String literal
	if (strings.HasPrefix(s, "'") && strings.HasSuffix(s, "'")) ||
		(strings.HasPrefix(s, "N'") && strings.HasSuffix(s, "'")) {
		return false
	}
	// Numeric literal (positive, negative, float)
	if _, err := strconv.ParseFloat(s, 64); err == nil {
		return false
	}
	// Boolean/NULL literals
	lower := strings.ToLower(s)
	if lower == "null" || lower == "true" || lower == "false" {
		return false
	}
	// Operator characters that indicate an expression rather than an identifier
	if strings.ContainsAny(s, "+*/%^") {
		return false
	}
	return true
}

// IsIdentChar returns true if ch is a valid character inside an unquoted SQL identifier.
func IsIdentChar(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_'
}

func isWordBoundary(ch byte) bool {
	return unicode.IsSpace(rune(ch)) || ch == '(' || ch == ')' || ch == ',' || ch == ';' || ch == '\n' || ch == '\r' || ch == '\t' ||
		ch == '[' || ch == ']' || ch == '=' || ch == '<' || ch == '>' || ch == '!' || ch == '+' || ch == '-' || ch == '*' || ch == '/' || ch == '%'
}

func isBalanced(s string) bool {
	depth := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '(' {
			depth++
		} else if s[i] == ')' {
			depth--
			if depth < 0 {
				return false
			}
		}
	}
	return depth == 0
}

// FindMatchingParen finds the index of the matching closing parenthesis ')' for the '(' at openIdx,
// safely skipping quotes ('...', "..."), brackets ([...]), comments, and nested parentheses.
// Returns -1 if no matching parenthesis is found.
func FindMatchingParen(s string, openIdx int) int {
	n := len(s)
	if openIdx < 0 || openIdx >= n || s[openIdx] != '(' {
		return -1
	}

	depth := 0
	inSingleQuote := false
	inDoubleQuote := false
	inBracket := false
	inLineComment := false
	inBlockComment := false

	for i := openIdx; i < n; i++ {
		ch := s[i]

		if inLineComment {
			if ch == '\n' {
				inLineComment = false
			}
			continue
		}
		if inBlockComment {
			if ch == '*' && i+1 < n && s[i+1] == '/' {
				inBlockComment = false
				i++
			}
			continue
		}

		if inSingleQuote {
			if ch == '\'' {
				if i+1 < n && s[i+1] == '\'' {
					i++
					continue
				}
				inSingleQuote = false
			}
			continue
		}
		if inDoubleQuote {
			if ch == '"' {
				if i+1 < n && s[i+1] == '"' {
					i++
					continue
				}
				inDoubleQuote = false
			}
			continue
		}
		if inBracket {
			if ch == ']' {
				if i+1 < n && s[i+1] == ']' {
					i++
					continue
				}
				inBracket = false
			}
			continue
		}

		if ch == '-' && i+1 < n && s[i+1] == '-' {
			inLineComment = true
			i++
			continue
		}
		if ch == '/' && i+1 < n && s[i+1] == '*' {
			inBlockComment = true
			i++
			continue
		}

		if ch == '\'' {
			inSingleQuote = true
			continue
		}
		if ch == '"' {
			inDoubleQuote = true
			continue
		}
		if ch == '[' {
			inBracket = true
			continue
		}

		if ch == '(' {
			depth++
			continue
		}
		if ch == ')' {
			depth--
			if depth == 0 {
				return i
			}
			if depth < 0 {
				return -1
			}
		}
	}

	return -1
}

// UnwrapOuterParens unwraps all outermost balanced parentheses enclosing the entire SQL string,
// ignoring leading/trailing comments and whitespace.
// It safely ignores parentheses inside string literals, comments, or brackets.
// If the first parenthesis closes before the end of the statement (e.g. "(SELECT 1) UNION (SELECT 2)"),
// it is recognized as sibling subqueries and the outer structure is preserved intact.
func UnwrapOuterParens(sql string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(sql), ";")
	for {
		trimmed = StripLeadingComments(trimmed)
		if len(trimmed) == 0 || trimmed[0] != '(' {
			break
		}
		closeIdx := FindMatchingParen(trimmed, 0)
		if closeIdx == -1 {
			break
		}
		// Check whether the matching close paren covers the entire remaining SQL (ignoring whitespace and semicolons)
		remainder := strings.TrimRight(strings.TrimSpace(trimmed[closeIdx+1:]), ";")
		if remainder == "" {
			trimmed = strings.TrimRight(strings.TrimSpace(trimmed[1:closeIdx]), ";")
		} else {
			break
		}
	}
	return trimmed
}

// SplitTopLevelKeyword splits string s by a standalone keyword (e.g. "AND", "OR") at depth 0,
// safely skipping string literals ('...', "..."), brackets ([...]), comments, and parentheses ((...)).
func SplitTopLevelKeyword(s string, kw string) []string {
	n := len(s)
	kwLen := len(kw)
	if n == 0 || kwLen == 0 {
		return nil
	}

	upperS := strings.ToUpper(s)
	upperKw := strings.ToUpper(kw)

	var parts []string
	start := 0
	depth := 0
	inSingleQuote := false
	inDoubleQuote := false
	inBracket := false
	inLineComment := false
	inBlockComment := false

	for i := 0; i < n; i++ {
		ch := s[i]

		if inLineComment {
			if ch == '\n' {
				inLineComment = false
			}
			continue
		}
		if inBlockComment {
			if ch == '*' && i+1 < n && s[i+1] == '/' {
				inBlockComment = false
				i++
			}
			continue
		}

		if inSingleQuote {
			if ch == '\'' {
				if i+1 < n && s[i+1] == '\'' {
					i++
					continue
				}
				inSingleQuote = false
			}
			continue
		}
		if inDoubleQuote {
			if ch == '"' {
				if i+1 < n && s[i+1] == '"' {
					i++
					continue
				}
				inDoubleQuote = false
			}
			continue
		}
		if inBracket {
			if ch == ']' {
				if i+1 < n && s[i+1] == ']' {
					i++
					continue
				}
				inBracket = false
			}
			continue
		}

		if ch == '-' && i+1 < n && s[i+1] == '-' {
			inLineComment = true
			i++
			continue
		}
		if ch == '/' && i+1 < n && s[i+1] == '*' {
			inBlockComment = true
			i++
			continue
		}
		if ch == '\'' {
			inSingleQuote = true
			continue
		}
		if ch == '"' {
			inDoubleQuote = true
			continue
		}
		if ch == '[' {
			inBracket = true
			continue
		}

		if ch == '(' {
			depth++
			continue
		}
		if ch == ')' {
			if depth > 0 {
				depth--
			}
			continue
		}

		if depth == 0 && i+kwLen <= n && upperS[i:i+kwLen] == upperKw {
			beforeOk := i == 0 || isWordBoundary(s[i-1])
			afterOk := i+kwLen == n || isWordBoundary(s[i+kwLen])
			if beforeOk && afterOk {
				part := strings.TrimSpace(s[start:i])
				if part != "" {
					parts = append(parts, part)
				}
				start = i + kwLen
				i += kwLen - 1
			}
		}
	}

	if start <= n {
		part := strings.TrimSpace(s[start:n])
		if part != "" {
			parts = append(parts, part)
		}
	}

	return parts
}

// FindTopLevelArithmeticOp returns the index and operator character of the primary arithmetic operator (+, -, *, /)
// at depth 0, giving precedence to lowest binding operators (+, -) before (*, /).
func FindTopLevelArithmeticOp(s string) (int, byte) {
	depth := 0
	inSingleQuote := false
	inDoubleQuote := false
	inBracket := false
	inLineComment := false
	inBlockComment := false

	addSubIdx := -1
	var addSubOp byte
	mulDivIdx := -1
	var mulDivOp byte

	for i := 0; i < len(s); i++ {
		ch := s[i]

		if inLineComment {
			if ch == '\n' {
				inLineComment = false
			}
			continue
		}
		if inBlockComment {
			if ch == '*' && i+1 < len(s) && s[i+1] == '/' {
				inBlockComment = false
				i++
			}
			continue
		}

		if inSingleQuote {
			if ch == '\'' {
				if i+1 < len(s) && s[i+1] == '\'' {
					i++
					continue
				}
				inSingleQuote = false
			}
			continue
		}
		if inDoubleQuote {
			if ch == '"' {
				if i+1 < len(s) && s[i+1] == '"' {
					i++
					continue
				}
				inDoubleQuote = false
			}
			continue
		}
		if inBracket {
			if ch == ']' {
				if i+1 < len(s) && s[i+1] == ']' {
					i++
					continue
				}
				inBracket = false
			}
			continue
		}

		if ch == '-' && i+1 < len(s) && s[i+1] == '-' {
			inLineComment = true
			i++
			continue
		}
		if ch == '/' && i+1 < len(s) && s[i+1] == '*' {
			inBlockComment = true
			i++
			continue
		}

		switch ch {
		case '\'':
			inSingleQuote = true
		case '"':
			inDoubleQuote = true
		case '[':
			inBracket = true
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case '+', '-':
			if depth == 0 && i > 0 {
				prev := s[i-1]
				if prev != 'e' && prev != 'E' && prev != '+' && prev != '-' && prev != '*' && prev != '/' {
					addSubIdx = i
					addSubOp = ch
				}
			}
		case '*', '/':
			if depth == 0 && i > 0 {
				mulDivIdx = i
				mulDivOp = ch
			}
		}
	}

	if addSubIdx != -1 {
		return addSubIdx, addSubOp
	}
	if mulDivIdx != -1 {
		return mulDivIdx, mulDivOp
	}
	return -1, 0
}

// ExtractTopLevelTuples extracts raw strings of depth-1 parentheses tuples from VALUES clause, e.g. "(1, 'a'), (2, 'b')".
func ExtractTopLevelTuples(s string) []string {
	var tuples []string
	var cur strings.Builder
	inTuple := false
	depth := 0
	inSingleQuote := false
	inDoubleQuote := false
	inBracket := false
	inLineComment := false
	inBlockComment := false

	for i := 0; i < len(s); i++ {
		c := s[i]

		if inLineComment {
			if inTuple {
				cur.WriteByte(c)
			}
			if c == '\n' {
				inLineComment = false
			}
			continue
		}
		if inBlockComment {
			if inTuple {
				cur.WriteByte(c)
			}
			if c == '*' && i+1 < len(s) && s[i+1] == '/' {
				inBlockComment = false
				i++
				if inTuple {
					cur.WriteByte('/')
				}
			}
			continue
		}

		if inSingleQuote {
			cur.WriteByte(c)
			if c == '\'' {
				if i+1 < len(s) && s[i+1] == '\'' {
					i++
					cur.WriteByte(s[i])
					continue
				}
				inSingleQuote = false
			}
			continue
		}
		if inDoubleQuote {
			cur.WriteByte(c)
			if c == '"' {
				if i+1 < len(s) && s[i+1] == '"' {
					i++
					cur.WriteByte(s[i])
					continue
				}
				inDoubleQuote = false
			}
			continue
		}
		if inBracket {
			if c == ']' {
				if i+1 < len(s) && s[i+1] == ']' {
					i++
					if inTuple {
						cur.WriteByte(s[i])
					}
					continue
				}
				inBracket = false
			}
			if inTuple {
				cur.WriteByte(c)
			}
			continue
		}

		if c == '-' && i+1 < len(s) && s[i+1] == '-' {
			inLineComment = true
			i++
			if inTuple {
				cur.WriteString("--")
			}
			continue
		}
		if c == '/' && i+1 < len(s) && s[i+1] == '*' {
			inBlockComment = true
			i++
			if inTuple {
				cur.WriteString("/*")
			}
			continue
		}

		if c == '[' {
			inBracket = true
			if inTuple {
				cur.WriteByte(c)
			}
			continue
		}

		if c == '\'' {
			inSingleQuote = true
			if inTuple {
				cur.WriteByte(c)
			}
			continue
		}
		if c == '"' {
			inDoubleQuote = true
			if inTuple {
				cur.WriteByte(c)
			}
			continue
		}

		if c == '(' {
			if !inTuple {
				inTuple = true
				depth = 1
				cur.Reset()
				continue
			}
			depth++
			cur.WriteByte(c)
			continue
		}
		if c == ')' {
			if inTuple {
				depth--
				if depth == 0 {
					tuples = append(tuples, cur.String())
					inTuple = false
					cur.Reset()
					continue
				}
				cur.WriteByte(c)
			}
			continue
		}
		if inTuple {
			cur.WriteByte(c)
		}
	}
	return tuples
}

// FormatSQLLiteral converts an arbitrary value into a valid SQL literal representation.
func FormatSQLLiteral(v any) string {
	if v == nil {
		return "NULL"
	}
	switch val := v.(type) {
	case string:
		return "'" + strings.ReplaceAll(val, "'", "''") + "'"
	case []byte:
		return "'" + strings.ReplaceAll(string(val), "'", "''") + "'"
	case time.Time:
		return "'" + val.Format("2006-01-02 15:04:05") + "'"
	case bool:
		if val {
			return "1"
		}
		return "0"
	default:
		return fmt.Sprintf("%v", val)
	}
}

// ReplaceCorrelatedTokens tokenizes input SQL and substitutes identifier references outside string literals.
func ReplaceCorrelatedTokens(s string, replacements map[string]string) string {
	n := len(s)
	if n == 0 || len(replacements) == 0 {
		return s
	}

	var sb strings.Builder
	sb.Grow(n + 16)

	inSingleQuote := false
	inLineComment := false
	inBlockComment := false
	prevUpper := ""

	i := 0
	for i < n {
		ch := s[i]

		if inLineComment {
			sb.WriteByte(ch)
			if ch == '\n' {
				inLineComment = false
			}
			i++
			continue
		}
		if inBlockComment {
			sb.WriteByte(ch)
			if ch == '*' && i+1 < n && s[i+1] == '/' {
				sb.WriteByte(s[i+1])
				inBlockComment = false
				i += 2
				continue
			}
			i++
			continue
		}

		if inSingleQuote {
			sb.WriteByte(ch)
			if ch == '\'' {
				if i+1 < n && s[i+1] == '\'' {
					sb.WriteByte(s[i+1])
					i += 2
					continue
				}
				inSingleQuote = false
			}
			i++
			continue
		}

		if ch == '-' && i+1 < n && s[i+1] == '-' {
			sb.WriteByte(ch)
			sb.WriteByte(s[i+1])
			inLineComment = true
			i += 2
			continue
		}
		if ch == '/' && i+1 < n && s[i+1] == '*' {
			sb.WriteByte(ch)
			sb.WriteByte(s[i+1])
			inBlockComment = true
			i += 2
			continue
		}

		if ch == '\'' {
			inSingleQuote = true
			sb.WriteByte(ch)
			i++
			continue
		}

		// Match identifier or qualified identifier (e.g. u.id, [u].[id], id, [id], "u"."id")
		r, rSize := utf8.DecodeRuneInString(s[i:])
		if ch == '[' || ch == '"' || ch == '`' || r == '_' || unicode.IsLetter(r) {
			start := i
			for i < n {
				c := s[i]
				if c == '[' {
					i++
					for i < n {
						if s[i] == ']' {
							if i+1 < n && s[i+1] == ']' {
								i += 2
								continue
							}
							i++
							break
						}
						i++
					}
				} else if c == '"' || c == '`' {
					quote := c
					i++
					for i < n && s[i] != quote {
						i++
					}
					if i < n {
						i++
					}
				} else {
					cr, crSize := utf8.DecodeRuneInString(s[i:])
					if unicode.IsLetter(cr) || unicode.IsDigit(cr) || cr == '_' || cr == '.' {
						i += crSize
					} else {
						break
					}
				}
			}
			ident := s[start:i]
			cleanLower := strings.ToLower(CleanIdentifierParts(ident))
			isTableRef := prevUpper == "FROM" || prevUpper == "JOIN" || prevUpper == "INTO" || prevUpper == "UPDATE" || prevUpper == "TABLE"
			if !isTableRef {
				if repl, ok := replacements[cleanLower]; ok {
					sb.WriteString(repl)
				} else if repl, ok := replacements[strings.ToLower(ident)]; ok {
					sb.WriteString(repl)
				} else {
					sb.WriteString(ident)
				}
			} else {
				sb.WriteString(ident)
			}
			prevUpper = strings.ToUpper(cleanLower)
			continue
		}

		sb.WriteString(s[i : i+rSize])
		i += rSize
	}

	return sb.String()
}

// ParameterizeSubquery substitutes outer row values into a subquery string.
func ParameterizeSubquery(subquerySQL string, row map[string]any) string {
	if len(row) == 0 {
		return subquerySQL
	}
	// Check if row contains qualified keys (e.g. "e.dept_id", "emp.dept_id")
	hasQualified := false
	for k := range row {
		if strings.Contains(k, ".") {
			hasQualified = true
			break
		}
	}

	shadowed := extractDeclaredFromAliases(subquerySQL)
	replacements := make(map[string]string, len(row)*2)
	for k, v := range row {
		// If qualified keys exist, only qualified references should be substituted
		// to prevent corrupting inner subquery unqualified column names.
		if hasQualified && !strings.Contains(k, ".") {
			continue
		}
		normKey := strings.ToLower(CleanIdentifierParts(k))
		if dot := strings.LastIndexByte(normKey, '.'); dot != -1 {
			if shadowed[normKey[:dot]] {
				continue
			}
		}
		lit := FormatSQLLiteral(v)
		replacements[normKey] = lit
		replacements[strings.ToLower(k)] = lit
	}
	return ReplaceCorrelatedTokens(subquerySQL, replacements)
}

// extractDeclaredFromAliases collects table and alias identifiers declared in FROM/JOIN
// clauses of sql so ParameterizeSubquery does not shadow inner table references with outer values.
func extractDeclaredFromAliases(sql string) map[string]bool {
	aliases := make(map[string]bool)
	n := len(sql)
	inSingleQuote := false
	inDoubleQuote := false
	inLineComment := false
	inBlockComment := false

	nextWord := func(pos int) (word string, end int) {
		for pos < n && (sql[pos] == ' ' || sql[pos] == '\t' || sql[pos] == '\n' || sql[pos] == '\r') {
			pos++
		}
		if pos >= n {
			return "", pos
		}
		if sql[pos] == '"' || sql[pos] == '[' || sql[pos] == '`' {
			closeCh := sql[pos]
			if closeCh == '[' {
				closeCh = ']'
			}
			pos++
			start := pos
			for pos < n && sql[pos] != closeCh {
				pos++
			}
			w := sql[start:pos]
			if pos < n {
				pos++
			}
			return w, pos
		}
		start := pos
		for pos < n && (IsIdentChar(sql[pos]) || sql[pos] == '.') {
			pos++
		}
		return sql[start:pos], pos
	}

	for i := 0; i < n; i++ {
		ch := sql[i]
		if inLineComment {
			if ch == '\n' {
				inLineComment = false
			}
			continue
		}
		if inBlockComment {
			if ch == '*' && i+1 < n && sql[i+1] == '/' {
				inBlockComment = false
				i++
			}
			continue
		}
		if inSingleQuote {
			if ch == '\'' {
				if i+1 < n && sql[i+1] == '\'' {
					i++
					continue
				}
				inSingleQuote = false
			}
			continue
		}
		if inDoubleQuote {
			if ch == '"' {
				inDoubleQuote = false
			}
			continue
		}
		switch ch {
		case '\'':
			inSingleQuote = true
			continue
		case '"':
			inDoubleQuote = true
			continue
		case '-':
			if i+1 < n && sql[i+1] == '-' {
				inLineComment = true
				i++
				continue
			}
		case '/':
			if i+1 < n && sql[i+1] == '*' {
				inBlockComment = true
				i++
				continue
			}
		}
		if !IsIdentChar(ch) || (i > 0 && IsIdentChar(sql[i-1])) {
			continue
		}
		j := i
		for j < n && IsIdentChar(sql[j]) {
			j++
		}
		kw := strings.ToUpper(sql[i:j])
		if kw == "FROM" || kw == "JOIN" {
			tbl, p := nextWord(j)
			if tbl != "" && !strings.HasPrefix(tbl, "(") {
				cleanTbl := strings.ToLower(CleanIdentifier(tbl))
				if dot := strings.LastIndexByte(cleanTbl, '.'); dot != -1 {
					cleanTbl = cleanTbl[dot+1:]
				}
				next, p2 := nextWord(p)
				if strings.EqualFold(next, "AS") {
					alias, _ := nextWord(p2)
					if a := strings.ToLower(CleanIdentifier(alias)); a != "" {
						aliases[a] = true
					}
				} else if next != "" && !isClauseBoundaryWord(next) {
					if a := strings.ToLower(CleanIdentifier(next)); a != "" {
						aliases[a] = true
					}
				} else if cleanTbl != "" {
					aliases[cleanTbl] = true
				}
			}
		}
		i = j - 1
	}
	return aliases
}

func isClauseBoundaryWord(w string) bool {
	switch strings.ToUpper(w) {
	case "WHERE", "JOIN", "INNER", "LEFT", "RIGHT", "FULL", "CROSS", "NATURAL",
		"ON", "USING", "GROUP", "ORDER", "HAVING", "LIMIT", "OFFSET",
		"UNION", "INTERSECT", "EXCEPT", "SET", "VALUES", "FOR", "WITH", "WINDOW":
		return true
	default:
		return false
	}
}

// IsCorrelatedSubquery reports whether innerSQL references any of outerNames (e.g. outer.col, [outer].[col]).
func IsCorrelatedSubquery(innerSQL string, outerNames []string) bool {
	if len(outerNames) == 0 {
		return false
	}
	normOuters := make(map[string]bool, len(outerNames))
	for _, o := range outerNames {
		clean := strings.ToLower(CleanIdentifier(o))
		if clean != "" {
			normOuters[clean] = true
		}
	}

	n := len(innerSQL)
	inSingleQuote := false
	inLineComment := false
	inBlockComment := false
	i := 0
	for i < n {
		ch := innerSQL[i]

		if inLineComment {
			if ch == '\n' {
				inLineComment = false
			}
			i++
			continue
		}
		if inBlockComment {
			if ch == '*' && i+1 < n && innerSQL[i+1] == '/' {
				inBlockComment = false
				i += 2
				continue
			}
			i++
			continue
		}

		if inSingleQuote {
			if ch == '\'' {
				if i+1 < n && innerSQL[i+1] == '\'' {
					i += 2
					continue
				}
				inSingleQuote = false
			}
			i++
			continue
		}

		if ch == '-' && i+1 < n && innerSQL[i+1] == '-' {
			inLineComment = true
			i += 2
			continue
		}
		if ch == '/' && i+1 < n && innerSQL[i+1] == '*' {
			inBlockComment = true
			i += 2
			continue
		}

		if ch == '\'' {
			inSingleQuote = true
			i++
			continue
		}

		r, rSize := utf8.DecodeRuneInString(innerSQL[i:])
		if ch == '[' || ch == '"' || ch == '`' || r == '_' || unicode.IsLetter(r) {
			start := i
			for i < n {
				c := innerSQL[i]
				if c == '[' {
					i++
					for i < n {
						if innerSQL[i] == ']' {
							if i+1 < n && innerSQL[i+1] == ']' {
								i += 2
								continue
							}
							i++
							break
						}
						i++
					}
				} else if c == '"' || c == '`' {
					quote := c
					i++
					for i < n && innerSQL[i] != quote {
						i++
					}
					if i < n {
						i++
					}
				} else {
					cr, crSize := utf8.DecodeRuneInString(innerSQL[i:])
					if unicode.IsLetter(cr) || unicode.IsDigit(cr) || cr == '_' || cr == '.' {
						i += crSize
					} else {
						break
					}
				}
			}
			token := innerSQL[start:i]
			if dotIdx := strings.Index(token, "."); dotIdx != -1 {
				tblPrefix := strings.ToLower(CleanIdentifier(token[:dotIdx]))
				if normOuters[tblPrefix] {
					return true
				}
			}
			continue
		}
		i += rSize
	}
	return false
}

var volatileFuncs = map[string]bool{
	"RAND":                true,
	"RANDOM":              true,
	"NEWID":               true,
	"NEWID7":              true,
	"NEWSEQUENTIALID":     true,
	"UUID":                true,
	"UUIDV7":              true,
	"UUID_GENERATE_V7":    true,
	"GEN_RANDOM_UUID":     true,
	"GEN_UUID_V7":         true,
	"GETDATE":             true,
	"GETUTCDATE":          true,
	"SYSDATETIME":         true,
	"SYSUTCDATETIME":      true,
	"SYSDATETIMEOFFSET":   true,
	"CURRENT_TIMESTAMP":   true,
	"NOW":                 true,
	"CLOCK_TIMESTAMP":     true,
	"TIMEOFDAY":           true,
	"STATEMENT_TIMESTAMP": true,
	"SYSDATE":             true,
}

// IsVolatileSubquery reports whether subquerySQL contains non-deterministic functions
// (e.g. RAND, NEWID, UUID, GETDATE, NOW, CURRENT_TIMESTAMP, etc.) that must not be
// memoized across outer tuple iterations or folded into static constants at compile time.
func IsVolatileSubquery(sql string) bool {
	if sql == "" {
		return false
	}
	upper := strings.ToUpper(sql)
	// Fast path: return false if none of the volatile substrings exist
	if !strings.Contains(upper, "RAND") &&
		!strings.Contains(upper, "NEWID") &&
		!strings.Contains(upper, "UUID") &&
		!strings.Contains(upper, "DATE") &&
		!strings.Contains(upper, "TIME") &&
		!strings.Contains(upper, "NOW") {
		return false
	}

	n := len(sql)
	inSingleQuote := false
	i := 0
	for i < n {
		ch := sql[i]
		if inSingleQuote {
			if ch == '\'' {
				if i+1 < n && sql[i+1] == '\'' {
					i += 2
					continue
				}
				inSingleQuote = false
			}
			i++
			continue
		}
		if ch == '\'' {
			inSingleQuote = true
			i++
			continue
		}

		// Skip single-line comments (-- ...)
		if ch == '-' && i+1 < n && sql[i+1] == '-' {
			i += 2
			for i < n && sql[i] != '\n' && sql[i] != '\r' {
				i++
			}
			continue
		}
		// Skip multi-line comments (/* ... */)
		if ch == '/' && i+1 < n && sql[i+1] == '*' {
			i += 2
			for i+1 < n && !(sql[i] == '*' && sql[i+1] == '/') {
				i++
			}
			if i+1 < n {
				i += 2
			}
			continue
		}

		r, rSize := utf8.DecodeRuneInString(sql[i:])
		if ch == '[' || ch == '"' || ch == '`' || r == '_' || unicode.IsLetter(r) {
			start := i
			for i < n {
				c := sql[i]
				if c == '[' {
					i++
					for i < n {
						if sql[i] == ']' {
							if i+1 < n && sql[i+1] == ']' {
								i += 2
								continue
							}
							i++
							break
						}
						i++
					}
				} else if c == '"' || c == '`' {
					quote := c
					i++
					for i < n && sql[i] != quote {
						i++
					}
					if i < n {
						i++
					}
				} else {
					cr, crSize := utf8.DecodeRuneInString(sql[i:])
					if unicode.IsLetter(cr) || unicode.IsDigit(cr) || cr == '_' {
						i += crSize
					} else {
						break
					}
				}
			}
			token := sql[start:i]
			clean := strings.ToUpper(CleanIdentifier(token))
			if volatileFuncs[clean] {
				return true
			}
			continue
		}
		i += rSize
	}
	return false
}

// CleanIdentifierParts strips quotes from each dot-separated segment of an identifier,
// respecting dot characters inside brackets/quotes.
func CleanIdentifierParts(name string) string {
	parts := SplitTopLevel(name, '.')
	for i, p := range parts {
		parts[i] = CleanIdentifier(p)
	}
	return strings.Join(parts, ".")
}

// ExtractLeafColumn returns the terminal column name from a potentially qualified column expression (e.g. "tbl.col" -> "col").
func ExtractLeafColumn(ident string) string {
	clean := CleanIdentifier(ident)
	if dot := strings.LastIndex(clean, "."); dot != -1 {
		return clean[dot+1:]
	}
	return clean
}

