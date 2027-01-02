package sqlutil

import "strings"

// ScanOutsideQuotes iterates over byte indices in s outside single quotes ('...' with ''),
// double quotes ("..." with ""), bracketed identifiers ([...] with ]]), line comments (--),
// and block comments (/* */).
//
// Returning consume > 0 advances past that many bytes (at least 1 is enforced to guarantee
// forward progress). Returning stop=true terminates scanning immediately.
func ScanOutsideQuotes(s string, fn func(i int) (consume int, stop bool)) {
	n := len(s)
	inSingle := false
	inDouble := false
	inBracket := false
	inLineComment := false
	inBlockComment := false

	for i := 0; i < n; {
		ch := s[i]
		if inLineComment {
			if ch == '\n' {
				inLineComment = false
			}
			i++
			continue
		}
		if inBlockComment {
			if ch == '*' && i+1 < n && s[i+1] == '/' {
				inBlockComment = false
				i += 2
				continue
			}
			i++
			continue
		}
		if inSingle {
			if ch == '\'' {
				if i+1 < n && s[i+1] == '\'' {
					i += 2
					continue
				}
				inSingle = false
			}
			i++
			continue
		}
		if inDouble {
			if ch == '"' {
				if i+1 < n && s[i+1] == '"' {
					i += 2
					continue
				}
				inDouble = false
			}
			i++
			continue
		}
		if inBracket {
			if ch == ']' {
				if i+1 < n && s[i+1] == ']' {
					i += 2
					continue
				}
				inBracket = false
			}
			i++
			continue
		}

		if ch == '-' && i+1 < n && s[i+1] == '-' {
			inLineComment = true
			i += 2
			continue
		}
		if ch == '/' && i+1 < n && s[i+1] == '*' {
			inBlockComment = true
			i += 2
			continue
		}
		if ch == '\'' {
			inSingle = true
			i++
			continue
		}
		if ch == '"' {
			inDouble = true
			i++
			continue
		}
		if ch == '[' {
			inBracket = true
			i++
			continue
		}

		consume, stop := fn(i)
		if stop {
			return
		}
		if consume > 0 {
			i += consume
		} else {
			i++
		}
	}
}

// RewriteOutsideQuotes copies s while invoking fn at each byte index outside SQL quotes,
// brackets, and comments. When matched is true, replacement is written instead of the next
// consume bytes (at least 1 byte is consumed when matched to guarantee forward progress).
// Returns the rewritten string and whether any match occurred.
func RewriteOutsideQuotes(s string, fn func(i int) (replacement string, consume int, matched bool)) (string, bool) {
	n := len(s)
	var b strings.Builder
	b.Grow(n)
	changed := false
	inSingle := false
	inDouble := false
	inBracket := false
	inLineComment := false
	inBlockComment := false

	for i := 0; i < n; {
		ch := s[i]
		if inLineComment {
			b.WriteByte(ch)
			if ch == '\n' {
				inLineComment = false
			}
			i++
			continue
		}
		if inBlockComment {
			b.WriteByte(ch)
			if ch == '*' && i+1 < n && s[i+1] == '/' {
				b.WriteByte('/')
				inBlockComment = false
				i += 2
				continue
			}
			i++
			continue
		}
		if inSingle {
			b.WriteByte(ch)
			if ch == '\'' {
				if i+1 < n && s[i+1] == '\'' {
					b.WriteByte('\'')
					i += 2
					continue
				}
				inSingle = false
			}
			i++
			continue
		}
		if inDouble {
			b.WriteByte(ch)
			if ch == '"' {
				if i+1 < n && s[i+1] == '"' {
					b.WriteByte('"')
					i += 2
					continue
				}
				inDouble = false
			}
			i++
			continue
		}
		if inBracket {
			b.WriteByte(ch)
			if ch == ']' {
				if i+1 < n && s[i+1] == ']' {
					b.WriteByte(']')
					i += 2
					continue
				}
				inBracket = false
			}
			i++
			continue
		}

		if ch == '-' && i+1 < n && s[i+1] == '-' {
			inLineComment = true
			b.WriteString("--")
			i += 2
			continue
		}
		if ch == '/' && i+1 < n && s[i+1] == '*' {
			inBlockComment = true
			b.WriteString("/*")
			i += 2
			continue
		}
		if ch == '\'' {
			inSingle = true
			b.WriteByte(ch)
			i++
			continue
		}
		if ch == '"' {
			inDouble = true
			b.WriteByte(ch)
			i++
			continue
		}
		if ch == '[' {
			inBracket = true
			b.WriteByte(ch)
			i++
			continue
		}

		repl, consume, matched := fn(i)
		if matched {
			b.WriteString(repl)
			changed = true
			if consume > 0 {
				i += consume
			} else {
				i++
			}
			continue
		}
		b.WriteByte(ch)
		i++
	}
	return b.String(), changed
}
