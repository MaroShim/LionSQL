package sqlutil

import (
	"regexp"
	"sync"
)

var (
	regexCacheMu sync.RWMutex
	regexCache   = make(map[string]*regexp.Regexp, 256)
)

// MatchPOSIXRegex evaluates a POSIX regular expression against text.
// If caseInsensitive is true, (?i) case folding is enabled.
// Caches compiled patterns up to 256 entries ([RULE:ZeroAllocation], [RULE:BoundedBuffers]).
func MatchPOSIXRegex(pattern, text string, caseInsensitive bool) (bool, error) {
	key := pattern
	if caseInsensitive {
		key = "(?i)" + pattern
	}

	regexCacheMu.RLock()
	re, exists := regexCache[key]
	regexCacheMu.RUnlock()

	if !exists {
		compiled, err := regexp.Compile(key)
		if err != nil {
			return false, err
		}
		regexCacheMu.Lock()
		if len(regexCache) >= 256 {
			regexCache = make(map[string]*regexp.Regexp, 256)
		}
		regexCache[key] = compiled
		re = compiled
		regexCacheMu.Unlock()
	}

	return re.MatchString(text), nil
}
