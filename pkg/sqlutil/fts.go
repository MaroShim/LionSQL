package sqlutil

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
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

type tsqNodeKind uint8

const (
	tsqNodeTerm tsqNodeKind = iota
	tsqNodeAnd
	tsqNodeOr
	tsqNodeNot
)

type tsqTermSpec struct {
	term   string
	prefix bool
}

type tsqNode struct {
	kind    tsqNodeKind
	termIdx int
	left    *tsqNode
	right   *tsqNode
}

type compiledTSQuery struct {
	root  *tsqNode
	terms []tsqTermSpec
	empty bool
}

const maxTSQCacheSize = 512

var (
	tsqCacheMu sync.RWMutex
	tsqCache   = make(map[string]*compiledTSQuery, 64)
)

type tsqParser struct {
	toks  []tsqToken
	pos   int
	terms []tsqTermSpec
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

func (p *tsqParser) addTerm(term string, prefix bool) int {
	for i, existing := range p.terms {
		if existing.term == term && existing.prefix == prefix {
			return i
		}
	}
	p.terms = append(p.terms, tsqTermSpec{term: term, prefix: prefix})
	return len(p.terms) - 1
}

func (p *tsqParser) parseOr(depth int) *tsqNode {
	if depth > 128 {
		return nil
	}
	left := p.parseAnd(depth + 1)
	for p.peek().kind == tsqOr {
		p.next()
		right := p.parseAnd(depth + 1)
		left = &tsqNode{kind: tsqNodeOr, left: left, right: right}
	}
	return left
}

func (p *tsqParser) parseAnd(depth int) *tsqNode {
	if depth > 128 {
		return nil
	}
	left := p.parseNot(depth + 1)
	for p.peek().kind == tsqAnd || p.peek().kind == tsqPhrase {
		p.next()
		right := p.parseNot(depth + 1)
		left = &tsqNode{kind: tsqNodeAnd, left: left, right: right}
	}
	return left
}

func (p *tsqParser) parseNot(depth int) *tsqNode {
	if depth > 128 {
		return nil
	}
	if p.peek().kind == tsqNot {
		p.next()
		child := p.parseNot(depth + 1)
		return &tsqNode{kind: tsqNodeNot, left: child}
	}
	return p.parsePrimary(depth + 1)
}

func (p *tsqParser) parsePrimary(depth int) *tsqNode {
	if depth > 128 {
		return nil
	}
	t := p.peek()
	if t.kind == tsqLParen {
		p.next()
		node := p.parseOr(depth + 1)
		if p.peek().kind == tsqRParen {
			p.next()
		}
		return node
	}
	if t.kind == tsqTerm {
		p.next()
		idx := p.addTerm(t.term, t.prefix)
		return &tsqNode{kind: tsqNodeTerm, termIdx: idx}
	}
	return nil
}

func compileTSQuery(tsqStr string) *compiledTSQuery {
	if strings.TrimSpace(tsqStr) == "" {
		return &compiledTSQuery{empty: true}
	}
	tsqCacheMu.RLock()
	if cached, ok := tsqCache[tsqStr]; ok {
		tsqCacheMu.RUnlock()
		return cached
	}
	tsqCacheMu.RUnlock()

	toks := tokenizeTSQuery(tsqStr)
	var cq *compiledTSQuery
	if len(toks) <= 1 {
		cq = &compiledTSQuery{empty: true}
	} else {
		p := &tsqParser{toks: toks}
		root := p.parseOr(0)
		cq = &compiledTSQuery{
			root:  root,
			terms: p.terms,
			empty: root == nil,
		}
	}

	tsqCacheMu.Lock()
	if len(tsqCache) >= maxTSQCacheSize {
		clear(tsqCache)
	}
	tsqCache[tsqStr] = cq
	tsqCacheMu.Unlock()
	return cq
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

func parsePosSpecScore(posSpec string) (float64, bool) {
	if posSpec == "" {
		return 0, false
	}
	var best float64
	i := 0
	n := len(posSpec)
	for i < n {
		digits := 0
		for i < n && posSpec[i] >= '0' && posSpec[i] <= '9' {
			digits++
			i++
		}
		if digits == 0 {
			return 0, false
		}
		var w byte
		if i < n && posSpec[i] != ',' {
			c := posSpec[i]
			switch c {
			case 'A', 'a':
				w = 'A'
			case 'B', 'b':
				w = 'B'
			case 'C', 'c':
				w = 'C'
			case 'D', 'd':
				w = 'D'
			default:
				return 0, false
			}
			i++
		}
		ws := weightScore(w)
		if ws > best {
			best = ws
		}
		if i < n {
			if posSpec[i] != ',' || i+1 >= n {
				return 0, false
			}
			i++
		}
	}
	return best, true
}

func evalTSQNode(n *tsqNode, matched []bool, scores []float64) (bool, float64) {
	if n == nil {
		return false, 0
	}
	switch n.kind {
	case tsqNodeTerm:
		if matched[n.termIdx] {
			return true, scores[n.termIdx]
		}
		return false, 0
	case tsqNodeNot:
		m, _ := evalTSQNode(n.left, matched, scores)
		return !m, 0
	case tsqNodeAnd:
		lm, ls := evalTSQNode(n.left, matched, scores)
		rm, rs := evalTSQNode(n.right, matched, scores)
		if lm && rm {
			return true, ls + rs
		}
		return false, 0
	case tsqNodeOr:
		lm, ls := evalTSQNode(n.left, matched, scores)
		rm, rs := evalTSQNode(n.right, matched, scores)
		return lm || rm, ls + rs
	default:
		return false, 0
	}
}

func matchTSVectorLexeme(lex string, terms []tsqTermSpec, matched []bool, scores []float64, posScore float64) {
	for k, t := range terms {
		if (t.prefix && strings.HasPrefix(lex, t.term)) || (!t.prefix && lex == t.term) {
			matched[k] = true
			if posScore > scores[k] {
				scores[k] = posScore
			}
		}
	}
}

func evalTSVector(tsvStr, tsqStr string) (bool, float64) {
	if tsvStr == "" || tsqStr == "" {
		return false, 0
	}
	cq := compileTSQuery(tsqStr)
	if cq.empty {
		return false, 0
	}

	var matchedBuf [16]bool
	var scoreBuf [16]float64
	var matched []bool
	var scores []float64
	if len(cq.terms) <= len(matchedBuf) {
		matched = matchedBuf[:len(cq.terms)]
		scores = scoreBuf[:len(cq.terms)]
	} else {
		matched = make([]bool, len(cq.terms))
		scores = make([]float64, len(cq.terms))
	}

	n := len(tsvStr)
	i := 0
	tokens := 0
	for i < n {
		for i < n && (tsvStr[i] == ' ' || tsvStr[i] == '\t' || tsvStr[i] == '\n' || tsvStr[i] == '\r') {
			i++
		}
		if i >= n {
			break
		}
		if tsvStr[i] != '\'' {
			return false, 0
		}
		i++ // skip opening '
		lexStart := i
		hasEscaped := false
		closed := false
		for i < n {
			if tsvStr[i] == '\'' {
				if i+1 < n && tsvStr[i+1] == '\'' {
					hasEscaped = true
					i += 2
					continue
				}
				closed = true
				break
			}
			i++
		}
		if !closed {
			return false, 0
		}
		lexEnd := i
		i++ // skip closing '
		if i >= n || tsvStr[i] != ':' {
			return false, 0
		}
		i++ // skip ':'
		posStart := i
		for i < n && tsvStr[i] != ' ' && tsvStr[i] != '\t' && tsvStr[i] != '\n' && tsvStr[i] != '\r' {
			i++
		}
		posScore, ok := parsePosSpecScore(tsvStr[posStart:i])
		if !ok {
			return false, 0
		}
		tokens++

		if !hasEscaped {
			matchTSVectorLexeme(tsvStr[lexStart:lexEnd], cq.terms, matched, scores, posScore)
		} else {
			var sb strings.Builder
			sb.Grow(lexEnd - lexStart)
			for j := lexStart; j < lexEnd; j++ {
				if tsvStr[j] == '\'' && j+1 < lexEnd && tsvStr[j+1] == '\'' {
					sb.WriteByte('\'')
					j++
					continue
				}
				sb.WriteByte(tsvStr[j])
			}
			matchTSVectorLexeme(sb.String(), cq.terms, matched, scores, posScore)
		}
	}
	if tokens == 0 {
		return false, 0
	}
	return evalTSQNode(cq.root, matched, scores)
}

// TSMatch evaluates PostgreSQL `tsvector @@ tsquery`.
func TSMatch(tsvStr, tsqStr string) bool {
	matched, _ := evalTSVector(tsvStr, tsqStr)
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
	matched, score := evalTSVector(tsvStr, tsqStr)
	if !matched {
		return 0.0
	}
	return score
}

// ArrayToString converts a slice or PostgreSQL "{a,b}" array string into delim-joined text.
func ArrayToString(val any, delim string) string {
	const maxArrayJoinBytes = 16 * 1024 * 1024
	const maxArraySplitElems = 100000
	if val == nil {
		return ""
	}
	switch v := val.(type) {
	case []string:
		return joinBounded(v, delim, maxArrayJoinBytes)
	case []any:
		limit := len(v)
		if limit > maxArraySplitElems {
			limit = maxArraySplitElems
		}
		parts := make([]string, 0, limit)
		for _, item := range v[:limit] {
			if item != nil {
				parts = append(parts, fmt.Sprint(item))
			}
		}
		return joinBounded(parts, delim, maxArrayJoinBytes)
	case string:
		s := strings.TrimSpace(v)
		if strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") {
			inner := s[1 : len(s)-1]
			if inner == "" {
				return ""
			}
			rawParts := strings.SplitN(inner, ",", maxArraySplitElems+1)
			if len(rawParts) > maxArraySplitElems {
				rawParts = rawParts[:maxArraySplitElems]
			}
			out := make([]string, 0, len(rawParts))
			for _, part := range rawParts {
				out = append(out, strings.Trim(strings.TrimSpace(part), `"`))
			}
			return joinBounded(out, delim, maxArrayJoinBytes)
		}
		if len(v) > maxArrayJoinBytes {
			return v[:maxArrayJoinBytes]
		}
		return v
	default:
		return fmt.Sprint(val)
	}
}

func joinBounded(parts []string, delim string, maxBytes int) string {
	if len(parts) == 0 {
		return ""
	}
	var b strings.Builder
	for i, p := range parts {
		if i > 0 {
			if b.Len()+len(delim) > maxBytes {
				break
			}
			b.WriteString(delim)
		}
		if b.Len()+len(p) > maxBytes {
			rem := maxBytes - b.Len()
			if rem > 0 {
				b.WriteString(p[:rem])
			}
			break
		}
		b.WriteString(p)
	}
	return b.String()
}

// TSHeadline extracts a search result snippet from doc highlighting terms matching tsqStr.
func TSHeadline(doc, tsqStr, opts string) string {
	words := strings.Fields(doc)
	if len(words) == 0 {
		return ""
	}
	startSel := "<b>"
	stopSel := "</b>"
	maxWords := 35
	for _, kv := range strings.Split(opts, ",") {
		parts := strings.SplitN(strings.TrimSpace(kv), "=", 2)
		if len(parts) != 2 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(parts[0]))
		v := strings.TrimSpace(parts[1])
		switch k {
		case "startsel":
			if v != "" {
				startSel = v
			}
		case "stopsel":
			if v != "" {
				stopSel = v
			}
		case "maxwords":
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				maxWords = n
			}
		}
	}

	toks := tokenizeTSQuery(tsqStr)
	type termSpec struct {
		text   string
		prefix bool
	}
	var terms []termSpec
	for _, t := range toks {
		if t.kind == tsqTerm && t.term != "" {
			terms = append(terms, termSpec{text: strings.ToLower(t.term), prefix: t.prefix})
		}
	}

	matchesTerm := func(w string) bool {
		clean := strings.ToLower(strings.Trim(w, ".,!?;:\"'()[]{}"))
		if clean == "" {
			return false
		}
		for _, t := range terms {
			if t.prefix {
				if strings.HasPrefix(clean, t.text) {
					return true
				}
			} else if clean == t.text {
				return true
			}
		}
		return false
	}

	firstMatch := -1
	for i, w := range words {
		if matchesTerm(w) {
			firstMatch = i
			break
		}
	}
	startIdx := 0
	if firstMatch > 0 && len(words) > maxWords {
		startIdx = firstMatch - maxWords/3
		if startIdx < 0 {
			startIdx = 0
		}
		if startIdx+maxWords > len(words) {
			startIdx = len(words) - maxWords
		}
	}
	endIdx := startIdx + maxWords
	if endIdx > len(words) {
		endIdx = len(words)
	}

	var sb strings.Builder
	const maxHeadlineBytes = 16 * 1024 * 1024
	for i := startIdx; i < endIdx; i++ {
		if sb.Len() >= maxHeadlineBytes {
			break
		}
		if i > startIdx {
			sb.WriteByte(' ')
		}
		w := words[i]
		if matchesTerm(w) {
			if sb.Len()+len(startSel)+len(w)+len(stopSel) > maxHeadlineBytes {
				break
			}
			sb.WriteString(startSel)
			sb.WriteString(w)
			sb.WriteString(stopSel)
		} else {
			sb.WriteString(w)
		}
	}
	return sb.String()
}

