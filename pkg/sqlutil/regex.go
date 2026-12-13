package sqlutil

import (
	"regexp"
	"sync"
)

// MaxRegexCacheEntries bounds the shared compiled-regex cache ([RULE:BoundedBuffers]).
const MaxRegexCacheEntries = 1024

var (
	regexCacheMu sync.RWMutex
	regexCache   = make(map[string]*regexp.Regexp, 256)
)

// CompileCachedRegex returns a compiled *regexp.Regexp for pattern, reusing a shared,
// bounded process-wide cache. Every dynamic (runtime-supplied) pattern in evaluation
// paths (~, ~*, !~, !~*, REGEXP_LIKE, PATINDEX, LIKE-to-regex) must go through this
// helper instead of calling regexp.Compile per row ([RULE:ZeroAllocation], HEUR-REGEX-CACHE-1).
// When the cache is full it is reset wholesale, which keeps memory bounded without LRU bookkeeping.
func CompileCachedRegex(pattern string) (*regexp.Regexp, error) {
	regexCacheMu.RLock()
	re, ok := regexCache[pattern]
	regexCacheMu.RUnlock()
	if ok {
		return re, nil
	}

	compiled, err := regexp.Compile(pattern)
	if err != nil {
		return nil, err
	}

	regexCacheMu.Lock()
	defer regexCacheMu.Unlock()
	if existing, exists := regexCache[pattern]; exists {
		return existing, nil
	}
	if len(regexCache) >= MaxRegexCacheEntries {
		regexCache = make(map[string]*regexp.Regexp, 256)
	}
	regexCache[pattern] = compiled
	return compiled, nil
}

// MatchPOSIXRegex evaluates a POSIX regular expression against text.
// If caseInsensitive is true, (?i) case folding is enabled.
func MatchPOSIXRegex(pattern, text string, caseInsensitive bool) (bool, error) {
	if caseInsensitive {
		pattern = "(?i)" + pattern
	}
	re, err := CompileCachedRegex(pattern)
	if err != nil {
		return false, err
	}
	return re.MatchString(text), nil
}
