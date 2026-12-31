package storage

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
)

// jsonDOMCache stores parsed JSON roots keyed by document string.
// Bounded to 1024 entries with FIFO eviction to strictly bound memory ([RULE:BoundedBuffers]).
type jsonDOMCache struct {
	mu    sync.RWMutex
	items map[string]any
	keys  []string
	cap   int
}

var globalDOMCache = jsonDOMCache{
	items: make(map[string]any, 256),
	keys:  make([]string, 0, 256),
	cap:   1024,
}

func (c *jsonDOMCache) get(doc string) (any, bool) {
	c.mu.RLock()
	val, ok := c.items[doc]
	c.mu.RUnlock()
	return val, ok
}

const maxCachedJSONDocBytes = 64 * 1024 // 64 KiB cap to prevent 16 MiB LOBs from pinning RAM ([RULE:BoundedBuffers])

func (c *jsonDOMCache) put(doc string, root any) {
	if len(doc) > maxCachedJSONDocBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.items[doc]; ok {
		return
	}
	if len(c.items) >= c.cap {
		evictCount := c.cap / 4
		if evictCount > len(c.keys) {
			evictCount = len(c.keys)
		}
		for i := 0; i < evictCount; i++ {
			delete(c.items, c.keys[i])
		}
		rem := copy(c.keys, c.keys[evictCount:])
		clear(c.keys[rem:])
		c.keys = c.keys[:rem]
	}
	c.items[doc] = root
	c.keys = append(c.keys, doc)
}

func getParsedJSONDOM(doc string) (any, error) {
	if root, ok := globalDOMCache.get(doc); ok {
		return root, nil
	}
	var root any
	if err := json.Unmarshal([]byte(doc), &root); err != nil {
		return nil, err
	}
	globalDOMCache.put(doc, root)
	return root, nil
}

func isWhitespace(ch byte) bool {
	return ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n'
}

// ScanJSONTopLevelKey scans the raw JSON string doc for key at top-level object depth without building an AST/DOM.
// If unquote is true, string values have quotes stripped and escape sequences resolved.
// Returns (value, true) if found and cleanly extracted, or ("", false) if not found or if full DOM parsing is needed.
func ScanJSONTopLevelKey(doc string, key string, unquote bool) (string, bool) {
	doc = strings.TrimSpace(doc)
	if len(doc) < 2 || doc[0] != '{' || doc[len(doc)-1] != '}' {
		return "", false
	}

	i := 1
	n := len(doc) - 1

	for i < n {
		for i < n && isWhitespace(doc[i]) {
			i++
		}
		if i >= n || doc[i] == '}' {
			break
		}
		if doc[i] != '"' {
			return "", false
		}
		i++
		keyStart := i
		hasEscapes := false
		for i < n && doc[i] != '"' {
			if doc[i] == '\\' {
				hasEscapes = true
				i += 2
			} else {
				i++
			}
		}
		if i >= n {
			return "", false
		}
		rawKey := doc[keyStart:i]
		i++ // skip closing quote

		keyMatches := (!hasEscapes && rawKey == key)
		if hasEscapes {
			if unesc, err := strconv.Unquote(`"` + doc[keyStart-1:i] + `"`); err == nil && unesc == key {
				keyMatches = true
			}
		}

		for i < n && isWhitespace(doc[i]) {
			i++
		}
		if i >= n || doc[i] != ':' {
			return "", false
		}
		i++ // skip ':'
		for i < n && isWhitespace(doc[i]) {
			i++
		}
		if i >= n {
			return "", false
		}

		valStart := i
		switch doc[i] {
		case '"':
			i++
			valStrStart := i
			hasValEscapes := false
			for i < n && doc[i] != '"' {
				if doc[i] == '\\' {
					hasValEscapes = true
					i += 2
				} else {
					i++
				}
			}
			if i >= n {
				return "", false
			}
			valStrEnd := i
			i++ // skip closing quote
			if keyMatches {
				if unquote {
					if hasValEscapes {
						if s, err := strconv.Unquote(`"` + doc[valStrStart-1:i] + `"`); err == nil {
							return s, true
						}
					}
					return doc[valStrStart:valStrEnd], true
				}
				return doc[valStart:i], true
			}
		case '{', '[':
			openChar := doc[i]
			closeChar := byte('}')
			if openChar == '[' {
				closeChar = ']'
			}
			depth := 1
			inStr := false
			escaped := false
			i++
			for i < n && depth > 0 {
				ch := doc[i]
				if inStr {
					if escaped {
						escaped = false
					} else if ch == '\\' {
						escaped = true
					} else if ch == '"' {
						inStr = false
					}
				} else {
					switch ch {
					case '"':
						inStr = true
					case openChar:
						depth++
					case closeChar:
						depth--
					}
				}
				i++
			}
			if depth != 0 {
				return "", false
			}
			if keyMatches {
				return doc[valStart:i], true
			}
		default:
			// Scalar (number, bool, null)
			for i < n && doc[i] != ',' && doc[i] != '}' && !isWhitespace(doc[i]) {
				i++
			}
			if keyMatches {
				return doc[valStart:i], true
			}
		}

		for i < n && isWhitespace(doc[i]) {
			i++
		}
		if i < n && doc[i] == ',' {
			i++
		} else if i < n && doc[i] == '}' {
			break
		} else {
			return "", false
		}
	}

	return "", false
}

// IsValidJSON reports whether s is a valid JSON-encoded string.
func IsValidJSON(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	return json.Valid([]byte(s))
}

// ExtractJSON implements -> operator: returns target element as formatted JSON string.
func ExtractJSON(doc string, keyOrIndex any) (string, bool) {
	doc = strings.TrimSpace(doc)
	if doc == "" {
		return "", false
	}

	if keyStr, isStr := keyOrIndex.(string); isStr {
		trimmedKey := strings.Trim(keyStr, "'\"`")
		if raw, ok := ScanJSONTopLevelKey(doc, trimmedKey, false); ok {
			if !strings.HasPrefix(raw, "{") && !strings.HasPrefix(raw, "[") {
				return raw, true
			}
		}
	}

	root, err := getParsedJSONDOM(doc)
	if err != nil {
		return "", false
	}

	elem, ok := accessElement(root, keyOrIndex)
	if !ok || elem == nil {
		return "", false
	}

	b, err := json.Marshal(elem)
	if err != nil {
		return "", false
	}
	return string(b), true
}

// ExtractJSONPath implements #> (asText=false) and #>> (asText=true) operators for PostgreSQL '{a,b,0}' path syntax.
func ExtractJSONPath(doc, pathExpr string, asText bool) (string, bool) {
	doc = strings.TrimSpace(doc)
	if doc == "" {
		return "", false
	}
	root, err := getParsedJSONDOM(doc)
	if err != nil {
		return "", false
	}
	p := strings.TrimSpace(strings.Trim(pathExpr, "'\"`"))
	p = strings.TrimPrefix(p, "{")
	p = strings.TrimSuffix(p, "}")
	if p == "" {
		if asText {
			return doc, true
		}
		return doc, true
	}
	parts := strings.Split(p, ",")
	cur := root
	for _, rawPart := range parts {
		part := strings.TrimSpace(strings.Trim(rawPart, "\"'"))
		var key any = part
		if idx, err := strconv.Atoi(part); err == nil {
			key = idx
		}
		elem, ok := accessElement(cur, key)
		if !ok {
			return "", false
		}
		cur = elem
	}
	if cur == nil {
		return "", false
	}
	if asText {
		switch v := cur.(type) {
		case string:
			return v, true
		case bool:
			if v {
				return "true", true
			}
			return "false", true
		default:
			b, err := json.Marshal(cur)
			if err != nil {
				return fmt.Sprintf("%v", cur), true
			}
			return string(b), true
		}
	}
	b, err := json.Marshal(cur)
	if err != nil {
		return "", false
	}
	return string(b), true
}

// ExtractJSONText implements ->> operator: returns target element as unquoted text string.
func ExtractJSONText(doc string, keyOrIndex any) (string, bool) {
	doc = strings.TrimSpace(doc)
	if doc == "" {
		return "", false
	}

	if keyStr, isStr := keyOrIndex.(string); isStr {
		trimmedKey := strings.Trim(keyStr, "'\"`")
		if raw, ok := ScanJSONTopLevelKey(doc, trimmedKey, true); ok {
			if !strings.HasPrefix(raw, "{") && !strings.HasPrefix(raw, "[") {
				return raw, true
			}
		}
	}

	root, err := getParsedJSONDOM(doc)
	if err != nil {
		return "", false
	}

	elem, ok := accessElement(root, keyOrIndex)
	if !ok || elem == nil {
		return "", false
	}

	switch v := elem.(type) {
	case string:
		return v, true
	case float64:
		if v == math.Trunc(v) && v >= float64(math.MinInt64) && v < float64(math.MaxInt64) {
			return strconv.FormatInt(int64(v), 10), true
		}
		return strconv.FormatFloat(v, 'f', -1, 64), true
	case bool:
		return strconv.FormatBool(v), true
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return "", false
		}
		return string(b), true
	}
}

// DeleteJSONKey implements PostgreSQL jsonb - text / jsonb - integer operator:
// deletes a key from a JSON object, or an element from a JSON array.
func DeleteJSONKey(doc string, keyOrIndex any) (string, error) {
	trimmed := strings.TrimSpace(doc)
	if trimmed == "" {
		return doc, nil
	}
	var root any
	if err := json.Unmarshal([]byte(trimmed), &root); err != nil {
		return doc, err
	}

	switch v := root.(type) {
	case map[string]any:
		keyStr := fmt.Sprintf("%v", keyOrIndex)
		keyStr = strings.Trim(keyStr, "'\"`")
		delete(v, keyStr)
		out, err := json.Marshal(v)
		if err != nil {
			return doc, err
		}
		return string(out), nil
	case []any:
		var intIdx int
		isInt := false
		switch iv := keyOrIndex.(type) {
		case int:
			intIdx = iv
			isInt = true
		case int64:
			intIdx = int(iv)
			isInt = true
		case string:
			if n, err := strconv.Atoi(strings.Trim(iv, "'\"`")); err == nil {
				intIdx = n
				isInt = true
			}
		}
		if isInt {
			if intIdx < 0 {
				intIdx = len(v) + intIdx
			}
			if intIdx >= 0 && intIdx < len(v) {
				v = append(v[:intIdx], v[intIdx+1:]...)
			}
		} else {
			keyStr := fmt.Sprintf("%v", keyOrIndex)
			keyStr = strings.Trim(keyStr, "'\"`")
			filtered := make([]any, 0, len(v))
			for _, item := range v {
				if fmt.Sprintf("%v", item) != keyStr {
					filtered = append(filtered, item)
				}
			}
			v = filtered
		}
		out, err := json.Marshal(v)
		if err != nil {
			return doc, err
		}
		return string(out), nil
	default:
		return doc, nil
	}
}

// JSONContains implements PostgreSQL jsonb @> jsonb:
// reports whether doc1 contains doc2.
func JSONContains(doc1, doc2 string) bool {
	doc1 = strings.TrimSpace(doc1)
	doc2 = strings.TrimSpace(doc2)
	if doc1 == "" || doc2 == "" {
		return false
	}
	var r1, r2 any
	if err := json.Unmarshal([]byte(doc1), &r1); err != nil {
		return false
	}
	if err := json.Unmarshal([]byte(doc2), &r2); err != nil {
		return false
	}
	return jsonValueContains(r1, r2)
}

func jsonValueContains(v1, v2 any) bool {
	switch val2 := v2.(type) {
	case map[string]any:
		val1, ok1 := v1.(map[string]any)
		if !ok1 {
			return false
		}
		for k, exp := range val2 {
			act, exists := val1[k]
			if !exists {
				return false
			}
			if !jsonValueContains(act, exp) {
				return false
			}
		}
		return true
	case []any:
		val1, ok1 := v1.([]any)
		if !ok1 {
			if len(val2) == 1 {
				return jsonValueContains(v1, val2[0])
			}
			return false
		}
		for _, exp := range val2 {
			found := false
			for _, act := range val1 {
				if jsonValueContains(act, exp) {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
		return true
	default:
		if arr1, ok1 := v1.([]any); ok1 {
			for _, act := range arr1 {
				if jsonValueContains(act, val2) {
					return true
				}
			}
			return false
		}
		return fmt.Sprintf("%v", v1) == fmt.Sprintf("%v", val2)
	}
}

func accessElement(root any, keyOrIndex any) (any, bool) {
	switch r := root.(type) {
	case map[string]any:
		key := fmt.Sprintf("%v", keyOrIndex)
		key = strings.Trim(key, "'\"`")
		val, ok := r[key]
		return val, ok

	case []any:
		var idx int
		switch k := keyOrIndex.(type) {
		case int:
			idx = k
		case int64:
			idx = int(k)
		case float64:
			idx = int(k)
		case string:
			k = strings.Trim(k, "'\"`")
			n, err := strconv.Atoi(k)
			if err != nil {
				return nil, false
			}
			idx = n
		default:
			return nil, false
		}

		if idx < 0 || idx >= len(r) {
			return nil, false
		}
		return r[idx], true

	default:
		return nil, false
	}
}

func parseSimpleTopLevelPath(path string) (string, bool) {
	p := strings.TrimSpace(path)
	pUpper := strings.ToUpper(p)
	if strings.HasPrefix(pUpper, "LAX ") {
		p = strings.TrimSpace(p[4:])
	} else if strings.HasPrefix(pUpper, "STRICT ") {
		p = strings.TrimSpace(p[7:])
	}
	p = strings.Trim(p, "'\"`")
	p = strings.TrimPrefix(p, "$")
	p = strings.TrimPrefix(p, ".")
	if p == "" || strings.ContainsAny(p, ".[]") {
		return "", false
	}
	return p, true
}

// JSONValueByPath extracts a scalar value from JSON string at specified path (e.g. "$.user.name" or "$.tags[0]").
// Per SQL standard, if target element is an object or array, JSON_VALUE returns nil.
func JSONValueByPath(doc string, path string) (any, bool) {
	val, ok, _ := JSONValueByPathStrict(doc, path)
	return val, ok
}

// JSONValueByPathStrict extracts a scalar value from JSON and returns strict mode errors.
func JSONValueByPathStrict(doc string, path string) (any, bool, error) {
	if topKey, ok := parseSimpleTopLevelPath(path); ok && !strings.HasPrefix(strings.ToUpper(strings.TrimSpace(path)), "STRICT") {
		if rawVal, found := ScanJSONTopLevelKey(doc, topKey, true); found {
			if rawVal == "null" {
				return nil, false, nil
			}
			if strings.HasPrefix(rawVal, "{") || strings.HasPrefix(rawVal, "[") {
				return nil, false, nil
			}
			if rawVal == "true" {
				return true, true, nil
			}
			if rawVal == "false" {
				return false, true, nil
			}
			if n, err := strconv.ParseInt(rawVal, 10, 64); err == nil {
				return n, true, nil
			}
			if f, err := strconv.ParseFloat(rawVal, 64); err == nil {
				return f, true, nil
			}
			return rawVal, true, nil
		}
	}

	target, ok, err := navigatePathWithMode(doc, path)
	if err != nil {
		return nil, false, err
	}
	if !ok || target == nil {
		return nil, false, nil
	}

	switch v := target.(type) {
	case map[string]any, []any:
		// JSON_VALUE only returns scalars
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(path)), "STRICT") {
			return nil, false, fmt.Errorf("Msg 13608, Level 16, State 1: Property cannot be found on the specified JSON path: non-scalar target") //nolint:staticcheck // SQL Server canonical Msg format
		}
		return nil, false, nil
	case string:
		return v, true, nil
	case float64:
		if v == math.Trunc(v) && v >= float64(math.MinInt64) && v < float64(math.MaxInt64) {
			return int64(v), true, nil
		}
		return v, true, nil
	case bool:
		return v, true, nil
	default:
		return fmt.Sprintf("%v", v), true, nil
	}
}

// JSONQueryByPath extracts an object or array from JSON string at specified path (e.g. "$.tags").
// Per SQL standard, if target element is a scalar, JSON_QUERY returns nil.
func JSONQueryByPath(doc string, path string) (string, bool) {
	res, ok, _ := JSONQueryByPathStrict(doc, path)
	return res, ok
}

// JSONQueryByPathStrict extracts an object or array and returns strict mode errors.
func JSONQueryByPathStrict(doc string, path string) (string, bool, error) {
	if topKey, ok := parseSimpleTopLevelPath(path); ok && !strings.HasPrefix(strings.ToUpper(strings.TrimSpace(path)), "STRICT") {
		if rawVal, found := ScanJSONTopLevelKey(doc, topKey, false); found {
			if strings.HasPrefix(rawVal, "{") || strings.HasPrefix(rawVal, "[") {
				return rawVal, true, nil
			}
			return "", false, nil
		}
	}

	target, ok, err := navigatePathWithMode(doc, path)
	if err != nil {
		return "", false, err
	}
	if !ok || target == nil {
		return "", false, nil
	}

	switch v := target.(type) {
	case map[string]any, []any:
		b, err := json.Marshal(v)
		if err != nil {
			return "", false, nil //nolint:nilerr // non-strict JSON_QUERY returns missing on marshal error
		}
		return string(b), true, nil
	default:
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(path)), "STRICT") {
			return "", false, fmt.Errorf("Msg 13608, Level 16, State 1: Property cannot be found on the specified JSON path: scalar target") //nolint:staticcheck // SQL Server canonical Msg format
		}
		// JSON_QUERY only returns objects and arrays
		return "", false, nil
	}
}

func navigatePath(doc string, path string) (any, bool) {
	val, ok, _ := navigatePathWithMode(doc, path)
	return val, ok
}

// navigatePathWithMode navigates a JSON path and returns whether strict mode was specified and violated.
func navigatePathWithMode(doc string, path string) (any, bool, error) {
	doc = strings.TrimSpace(doc)
	if doc == "" {
		return nil, false, nil
	}

	root, err := getParsedJSONDOM(doc)
	if err != nil {
		return nil, false, nil //nolint:nilerr // non-strict navigatePath returns missing on invalid JSON
	}

	p := strings.TrimSpace(path)
	p = strings.Trim(p, "'\"`")
	pUpper := strings.ToUpper(p)
	isStrict := false
	if strings.HasPrefix(pUpper, "LAX ") {
		p = strings.TrimSpace(p[4:])
	} else if strings.HasPrefix(pUpper, "STRICT ") {
		isStrict = true
		p = strings.TrimSpace(p[7:])
	}

	p = strings.TrimPrefix(p, "$")
	p = strings.TrimPrefix(p, ".")

	if p == "" {
		return root, true, nil
	}

	segments := ParsePathSegments(p)

	curr := root
	for _, seg := range segments {
		if strings.HasPrefix(seg, "[") && strings.HasSuffix(seg, "]") {
			idxStr := seg[1 : len(seg)-1]
			idx, err := strconv.Atoi(idxStr)
			if err != nil {
				if isStrict {
					return nil, false, fmt.Errorf("Msg 13608, Level 16, State 1: Property cannot be found on the specified JSON path: invalid array index %q", seg) //nolint:staticcheck // SQL Server canonical Msg format
				}
				return nil, false, nil
			}
			slice, ok := curr.([]any)
			if !ok || idx < 0 || idx >= len(slice) {
				if isStrict {
					return nil, false, fmt.Errorf("Msg 13608, Level 16, State 1: Property cannot be found on the specified JSON path: index %d out of bounds", idx) //nolint:staticcheck // SQL Server canonical Msg format
				}
				return nil, false, nil
			}
			curr = slice[idx]
		} else {
			m, ok := curr.(map[string]any)
			if !ok {
				if isStrict {
					return nil, false, fmt.Errorf("Msg 13608, Level 16, State 1: Property %q cannot be found on the specified JSON path.", seg) //nolint:staticcheck // SQL Server canonical Msg format
				}
				return nil, false, nil
			}
			val, exists := m[seg]
			if !exists {
				if isStrict {
					return nil, false, fmt.Errorf("Msg 13608, Level 16, State 1: Property %q cannot be found on the specified JSON path.", seg) //nolint:staticcheck // SQL Server canonical Msg format
				}
				return nil, false, nil
			}
			curr = val
		}
	}

	return curr, true, nil
}

// ParsePathSegments breaks a JSON path into object property keys and bracketed array indices ([RULE:ModularAbstraction]).
func ParsePathSegments(p string) []string {
	var segments []string
	var cur strings.Builder

	for i := 0; i < len(p); i++ {
		ch := p[i]
		switch ch {
		case '.':
			if cur.Len() > 0 {
				segments = append(segments, cur.String())
				cur.Reset()
			}
		case '[':
			if cur.Len() > 0 {
				segments = append(segments, cur.String())
				cur.Reset()
			}
			cur.WriteByte(ch)
		case ']':
			cur.WriteByte(ch)
			segments = append(segments, cur.String())
			cur.Reset()
		default:
			cur.WriteByte(ch)
		}
	}
	if cur.Len() > 0 {
		segments = append(segments, cur.String())
	}
	return segments
}

// JSONPathExists checks if a specified SQL/JSON path exists in the input JSON document.
// Returns (exists bool, validJSON bool). If doc is not valid JSON, validJSON is false.
func JSONPathExists(doc string, path string) (bool, bool) {
	doc = strings.TrimSpace(doc)
	if doc == "" {
		return false, false
	}
	_, ok := navigatePath(doc, path)
	if !ok {
		if _, err := getParsedJSONDOM(doc); err != nil {
			return false, false
		}
		return false, true
	}
	return true, true
}

// ExtractJSONIndexKey extracts an index key value from a JSON document at the specified path.
func ExtractJSONIndexKey(docStr string, path string) Value {
	if docStr == "" {
		return NullValue(TypeVarChar)
	}
	val, ok := JSONValueByPath(docStr, path)
	if !ok || val == nil {
		return NullValue(TypeVarChar)
	}
	switch v := val.(type) {
	case string:
		return StringValue(v)
	case int64:
		return IntValue(v)
	case int:
		return IntValue(int64(v))
	case float64:
		if v == math.Trunc(v) && v >= float64(math.MinInt64) && v < float64(math.MaxInt64) {
			return IntValue(int64(v))
		}
		return FloatValue(v)
	case bool:
		return BoolValue(v)
	default:
		return StringValue(fmt.Sprintf("%v", v))
	}
}

// JSONKeyExists checks if key exists in the top-level of JSON object, or as an element if JSON array.
func JSONKeyExists(doc, key string) bool {
	doc = strings.TrimSpace(doc)
	if doc == "" {
		return false
	}
	root, err := getParsedJSONDOM(doc)
	if err != nil || root == nil {
		return false
	}
	switch m := root.(type) {
	case map[string]any:
		_, exists := m[key]
		return exists
	case []any:
		for _, item := range m {
			if s, ok := item.(string); ok && s == key {
				return true
			}
		}
	}
	return false
}

// JSONKeyExistsAny checks if any key in keys exists in the top-level of JSON doc.
func JSONKeyExistsAny(doc string, keys []string) bool {
	for _, k := range keys {
		if JSONKeyExists(doc, k) {
			return true
		}
	}
	return false
}

// JSONKeyExistsAll checks if all keys exist in the top-level of JSON doc.
func JSONKeyExistsAll(doc string, keys []string) bool {
	if len(keys) == 0 {
		return true
	}
	for _, k := range keys {
		if !JSONKeyExists(doc, k) {
			return false
		}
	}
	return true
}

// ConcatJSON concatenates or merges two JSON documents according to PostgreSQL JSONB || rules.
// If both are objects, their key/value pairs are merged (right overrides left).
// If both are arrays, they are concatenated.
// If one is array and one is element, the element is appended/prepended.
func ConcatJSON(doc1, doc2 string) (string, error) {
	doc1 = strings.TrimSpace(doc1)
	doc2 = strings.TrimSpace(doc2)
	if doc1 == "" {
		return doc2, nil
	}
	if doc2 == "" {
		return doc1, nil
	}

	r1, err1 := getParsedJSONDOM(doc1)
	r2, err2 := getParsedJSONDOM(doc2)
	if err1 != nil || err2 != nil {
		return "", fmt.Errorf("invalid json in concat")
	}

	// Both objects -> merge keys
	m1, ok1 := r1.(map[string]any)
	m2, ok2 := r2.(map[string]any)
	if ok1 && ok2 {
		merged := make(map[string]any, len(m1)+len(m2))
		for k, v := range m1 {
			merged[k] = v
		}
		for k, v := range m2 {
			merged[k] = v
		}
		b, err := json.Marshal(merged)
		if err != nil {
			return "", err
		}
		return string(b), nil
	}

	// Both arrays -> concatenate elements
	a1, isArr1 := r1.([]any)
	a2, isArr2 := r2.([]any)
	if isArr1 && isArr2 {
		merged := make([]any, 0, len(a1)+len(a2))
		merged = append(merged, a1...)
		merged = append(merged, a2...)
		b, err := json.Marshal(merged)
		if err != nil {
			return "", err
		}
		return string(b), nil
	}

	if isArr1 {
		merged := append(a1, r2)
		b, err := json.Marshal(merged)
		if err != nil {
			return "", err
		}
		return string(b), nil
	}

	if isArr2 {
		merged := append([]any{r1}, a2...)
		b, err := json.Marshal(merged)
		if err != nil {
			return "", err
		}
		return string(b), nil
	}

	// Both scalars -> array of two elements
	b, err := json.Marshal([]any{r1, r2})
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// ParseStringArray parses a Postgres string array literal '{a, b}' or JSON array '["a", "b"]'.
func ParseStringArray(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		var arr []string
		if err := json.Unmarshal([]byte(s), &arr); err == nil {
			return arr
		}
	}
	if strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") {
		inner := strings.Trim(s, "{}")
		parts := strings.Split(inner, ",")
		res := make([]string, 0, len(parts))
		for _, p := range parts {
			p = strings.TrimSpace(p)
			p = strings.Trim(p, "\"")
			if p != "" {
				res = append(res, p)
			}
		}
		return res
	}
	return []string{s}
}



