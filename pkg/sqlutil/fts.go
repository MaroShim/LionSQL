package sqlutil

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

type tsPos struct {
	pos    int
	weight byte // 'A', 'B', 'C', 'D', or 0
}

type tsVectorMap map[string][]tsPos

// ToTSVector tokenizes text into a canonical PostgreSQL-style tsvector string:
// e.g. "'hello':1 'world':2".
func ToTSVector(text string) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}
	m := make(tsVectorMap)
	pos := 0
	var cur strings.Builder
	flush := func() {
		if cur.Len() == 0 {
			return
		}
		pos++
		lexeme := strings.ToLower(cur.String())
		m[lexeme] = append(m[lexeme], tsPos{pos: pos})
		cur.Reset()
	}
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur.WriteRune(unicode.ToLower(r))
		} else {
			flush()
		}
	}
	flush()
	return formatTSVector(m)
}

func parseTSVector(s string) (tsVectorMap, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return make(tsVectorMap), true
	}
	m := make(tsVectorMap)
	i := 0
	n := len(s)
	for i < n {
		for i < n && unicode.IsSpace(rune(s[i])) {
			i++
		}
		if i >= n {
			break
		}
		if s[i] != '\'' {
			return nil, false
		}
		i++ // skip opening '
		var lex strings.Builder
		closed := false
		for i < n {
			if s[i] == '\'' {
				if i+1 < n && s[i+1] == '\'' {
					lex.WriteByte('\'')
					i += 2
					continue
				}
				i++
				closed = true
				break
			}
			lex.WriteByte(s[i])
			i++
		}
		if !closed || i >= n || s[i] != ':' {
			return nil, false
		}
		i++ // skip ':'
		posStart := i
		for i < n && !unicode.IsSpace(rune(s[i])) {
			i++
		}
		posSpec := s[posStart:i]
		if posSpec == "" {
			return nil, false
		}
		parts := strings.Split(posSpec, ",")
		var positions []tsPos
		for _, p := range parts {
			if p == "" {
				return nil, false
			}
			var w byte
			last := p[len(p)-1]
			numPart := p
			if last == 'A' || last == 'B' || last == 'C' || last == 'D' || last == 'a' || last == 'b' || last == 'c' || last == 'd' {
				w = byte(unicode.ToUpper(rune(last)))
				numPart = p[:len(p)-1]
			}
			posVal, err := strconv.Atoi(numPart)
			if err != nil || posVal < 0 {
				return nil, false
			}
			positions = append(positions, tsPos{pos: posVal, weight: w})
		}
		key := lex.String()
		m[key] = append(m[key], positions...)
	}
	return m, len(m) > 0
}

// IsTSVectorString reports whether s is a non-empty canonical tsvector literal.
func IsTSVectorString(s string) bool {
	if strings.TrimSpace(s) == "" {
		return false
	}
	_, ok := parseTSVector(s)
	return ok
}

func formatTSVector(m tsVectorMap) string {
	if len(m) == 0 {
		return ""
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var sb strings.Builder
	for idx, k := range keys {
		if idx > 0 {
			sb.WriteByte(' ')
		}
		sb.WriteByte('\'')
		sb.WriteString(strings.ReplaceAll(k, "'", "''"))
		sb.WriteString("':")
		positions := m[k]
		sort.Slice(positions, func(a, b int) bool {
			return positions[a].pos < positions[b].pos
		})
		for pi, p := range positions {
			if pi > 0 {
				sb.WriteByte(',')
			}
			sb.WriteString(strconv.Itoa(p.pos))
			if p.weight != 0 {
				sb.WriteByte(p.weight)
			}
		}
	}
	return sb.String()
}

// SetWeight assigns weight ('A', 'B', 'C', 'D') to every position in a tsvector.
func SetWeight(tsv, weight string) string {
	m, ok := parseTSVector(tsv)
	if !ok || len(m) == 0 {
		return ""
	}
	w := byte('D')
	weight = strings.ToUpper(strings.TrimSpace(weight))
	if len(weight) > 0 && (weight[0] == 'A' || weight[0] == 'B' || weight[0] == 'C' || weight[0] == 'D') {
		w = weight[0]
	}
	for k, positions := range m {
		for i := range positions {
			positions[i].weight = w
		}
		m[k] = positions
	}
	return formatTSVector(m)
}

// ConcatTSVector merges two tsvector strings, offsetting positions of right by maxPos(left).
func ConcatTSVector(left, right string) string {
	lm, lok := parseTSVector(left)
	rm, rok := parseTSVector(right)
	if !lok {
		lm = make(tsVectorMap)
	}
	if !rok {
		rm = make(tsVectorMap)
	}
	maxPos := 0
	for _, positions := range lm {
		for _, p := range positions {
			if p.pos > maxPos {
				maxPos = p.pos
			}
		}
	}
	for k, positions := range rm {
		for _, p := range positions {
			lm[k] = append(lm[k], tsPos{pos: p.pos + maxPos, weight: p.weight})
		}
	}
	return formatTSVector(lm)
}

// PlainToTSQuery converts plain text into an AND-joined tsquery string.
func PlainToTSQuery(text string) string {
	words := tokenizeQueryWords(text)
	if len(words) == 0 {
		return ""
	}
	for i := range words {
		words[i] = "'" + strings.ReplaceAll(words[i], "'", "''") + "'"
	}
	return strings.Join(words, " & ")
}

// PhraseToTSQuery converts plain text into a phrase (<->) tsquery string.
func PhraseToTSQuery(text string) string {
	words := tokenizeQueryWords(text)
	if len(words) == 0 {
		return ""
	}
	for i := range words {
		words[i] = "'" + strings.ReplaceAll(words[i], "'", "''") + "'"
	}
	return strings.Join(words, " <-> ")
}

func tokenizeQueryWords(text string) []string {
	var words []string
	var cur strings.Builder
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur.WriteRune(unicode.ToLower(r))
		} else if cur.Len() > 0 {
			words = append(words, cur.String())
			cur.Reset()
		}
	}
	if cur.Len() > 0 {
		words = append(words, cur.String())
	}
	return words
}

// ToTSQuery normalizes a tsquery string.
func ToTSQuery(query string) string {
	return strings.TrimSpace(query)
}

type tsqTokKind int

const (
	tsqEOF tsqTokKind = iota
	tsqTerm
	tsqAnd
	tsqOr
	tsqNot
	tsqPhrase
	tsqLParen
	tsqRParen
)

type tsqToken struct {
	kind   tsqTokKind
	term   string
	prefix bool
}

func tokenizeTSQuery(q string) []tsqToken {
	var toks []tsqToken
	i := 0
	n := len(q)
	for i < n {
		r := rune(q[i])
		if unicode.IsSpace(r) {
			i++
			continue
		}
		switch q[i] {
		case '&':
			toks = append(toks, tsqToken{kind: tsqAnd})
			i++
		case '|':
			toks = append(toks, tsqToken{kind: tsqOr})
			i++
		case '!':
			toks = append(toks, tsqToken{kind: tsqNot})
			i++
		case '(':
			toks = append(toks, tsqToken{kind: tsqLParen})
			i++
		case ')':
			toks = append(toks, tsqToken{kind: tsqRParen})
			i++
		case '<':
			end := strings.IndexByte(q[i:], '>')
			if end != -1 {
				toks = append(toks, tsqToken{kind: tsqPhrase})
				i += end + 1
			} else {
				i++
			}
		case '\'':
			i++
			var sb strings.Builder
			for i < n {
				if q[i] == '\'' {
					if i+1 < n && q[i+1] == '\'' {
						sb.WriteByte('\'')
						i += 2
						continue
					}
					i++
					break
				}
				sb.WriteByte(q[i])
				i++
			}
			prefix := false
			if i < n && q[i] == ':' {
				i++
				for i < n && !unicode.IsSpace(rune(q[i])) && q[i] != '&' && q[i] != '|' && q[i] != ')' && q[i] != '<' {
					if q[i] == '*' {
						prefix = true
					}
					i++
				}
			}
			if sb.Len() > 0 {
				toks = append(toks, tsqToken{kind: tsqTerm, term: strings.ToLower(sb.String()), prefix: prefix})
			}
		default:
			start := i
			for i < n && !unicode.IsSpace(rune(q[i])) && q[i] != '&' && q[i] != '|' && q[i] != '!' && q[i] != '(' && q[i] != ')' && q[i] != '<' && q[i] != ':' {
				i++
			}
			word := strings.ToLower(q[start:i])
			prefix := false
			if i < n && q[i] == ':' {
				i++
				for i < n && !unicode.IsSpace(rune(q[i])) && q[i] != '&' && q[i] != '|' && q[i] != ')' && q[i] != '<' {
					if q[i] == '*' {
						prefix = true
					}
					i++
				}
			}
			if word != "" {
				toks = append(toks, tsqToken{kind: tsqTerm, term: word, prefix: prefix})
			}
		}
	}
	toks = append(toks, tsqToken{kind: tsqEOF})
	return toks
}

type tsqParser struct {
	toks []tsqToken
	pos  int
	tsv  tsVectorMap
}

func (p *tsqParser) peek() tsqToken {
	if p.pos >= len(p.toks) {
		return tsqToken{kind: tsqEOF}
	}
	return p.toks[p.pos]
}

func (p *tsqParser) next() tsqToken {
	t := p.peek()
	if p.pos < len(p.toks) {
		p.pos++
	}
	return t
}

func (p *tsqParser) evalOr(depth int) (bool, float64) {
	if depth > 128 {
		return false, 0
	}
	matched, score := p.evalAnd(depth + 1)
	for p.peek().kind == tsqOr {
		p.next()
		rm, rs := p.evalAnd(depth + 1)
		matched = matched || rm
		score += rs
	}
	return matched, score
}

func (p *tsqParser) evalAnd(depth int) (bool, float64) {
	if depth > 128 {
		return false, 0
	}
	matched, score := p.evalNot(depth + 1)
	for p.peek().kind == tsqAnd || p.peek().kind == tsqPhrase {
		p.next()
		rm, rs := p.evalNot(depth + 1)
		matched = matched && rm
		if matched {
			score += rs
		} else {
			score = 0
		}
	}
	return matched, score
}

func (p *tsqParser) evalNot(depth int) (bool, float64) {
	if depth > 128 {
		return false, 0
	}
	if p.peek().kind == tsqNot {
		p.next()
		m, _ := p.evalNot(depth + 1)
		return !m, 0
	}
	return p.evalPrimary(depth + 1)
}

func weightScore(w byte) float64 {
	switch w {
	case 'A':
		return 1.0
	case 'B':
		return 0.4
	case 'C':
		return 0.2
	default:
		return 0.1
	}
}

func (p *tsqParser) evalPrimary(depth int) (bool, float64) {
	if depth > 128 {
		return false, 0
	}
	t := p.peek()
	if t.kind == tsqLParen {
		p.next()
		m, s := p.evalOr(depth + 1)
		if p.peek().kind == tsqRParen {
			p.next()
		}
		return m, s
	}
	if t.kind == tsqTerm {
		p.next()
		var best float64
		matched := false
		for lex, positions := range p.tsv {
			if (t.prefix && strings.HasPrefix(lex, t.term)) || (!t.prefix && lex == t.term) {
				matched = true
				for _, pos := range positions {
					ws := weightScore(pos.weight)
					if ws > best {
						best = ws
					}
				}
			}
		}
		return matched, best
	}
	return false, 0
}

// TSMatch evaluates PostgreSQL `tsvector @@ tsquery`.
func TSMatch(tsvStr, tsqStr string) bool {
	if strings.TrimSpace(tsvStr) == "" || strings.TrimSpace(tsqStr) == "" {
		return false
	}
	tsv, ok := parseTSVector(tsvStr)
	if !ok || len(tsv) == 0 {
		return false
	}
	toks := tokenizeTSQuery(tsqStr)
	if len(toks) <= 1 {
		return false
	}
	p := &tsqParser{toks: toks, tsv: tsv}
	matched, _ := p.evalOr(0)
	return matched
}

// TSQueryNumNode returns the number of lexeme and operator nodes in a tsquery (PostgreSQL numnode()).
func TSQueryNumNode(tsqStr string) int64 {
	if strings.TrimSpace(tsqStr) == "" {
		return 0
	}
	toks := tokenizeTSQuery(tsqStr)
	var count int64
	for _, t := range toks {
		switch t.kind {
		case tsqTerm, tsqAnd, tsqOr, tsqNot, tsqPhrase:
			count++
		}
	}
	return count
}

// TSRank computes PostgreSQL-compatible ts_rank(tsvector, tsquery).
func TSRank(tsvStr, tsqStr string) float64 {
	if strings.TrimSpace(tsvStr) == "" || strings.TrimSpace(tsqStr) == "" {
		return 0.0
	}
	tsv, ok := parseTSVector(tsvStr)
	if !ok || len(tsv) == 0 {
		return 0.0
	}
	toks := tokenizeTSQuery(tsqStr)
	if len(toks) <= 1 {
		return 0.0
	}
	p := &tsqParser{toks: toks, tsv: tsv}
	matched, score := p.evalOr(0)
	if !matched {
		return 0.0
	}
	return score
}

// ArrayToString converts a slice or PostgreSQL "{a,b}" array string into delim-joined text.
func ArrayToString(val any, delim string) string {
	if val == nil {
		return ""
	}
	switch v := val.(type) {
	case []string:
		return strings.Join(v, delim)
	case []any:
		parts := make([]string, 0, len(v))
		for _, item := range v {
			if item != nil {
				parts = append(parts, fmt.Sprint(item))
			}
		}
		return strings.Join(parts, delim)
	case string:
		s := strings.TrimSpace(v)
		if strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") {
			inner := s[1 : len(s)-1]
			if inner == "" {
				return ""
			}
			rawParts := strings.Split(inner, ",")
			out := make([]string, 0, len(rawParts))
			for _, part := range rawParts {
				out = append(out, strings.Trim(strings.TrimSpace(part), `"`))
			}
			return strings.Join(out, delim)
		}
		return v
	default:
		return fmt.Sprint(val)
	}
}
