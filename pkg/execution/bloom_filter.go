package execution

import (
	"hash/fnv"
	"strconv"
	"strings"

	"lionsql/pkg/storage"
)

// RuntimeBloomFilter binds a FastBloomFilter to a specific column ordinal on a scan iterator.
type RuntimeBloomFilter struct {
	ColIdx int
	Filter *FastBloomFilter
}

// FastBloomFilter is an L1/L2 cache-friendly bitset filter optimized for Hash Join
// runtime key pruning and scan pushdown. It uses two 64-bit hash values to mark bits.
type FastBloomFilter struct {
	bits []uint64
	mask uint64
}

// NewFastBloomFilter creates a new FastBloomFilter with capacity aligned to a power of two.
// expectedEntries: estimated number of distinct keys in the build table.
func NewFastBloomFilter(expectedEntries int) *FastBloomFilter {
	if expectedEntries < 16 {
		expectedEntries = 16
	}
	// Aim for ~10 bits per item (approx. 1% false positive rate with 2-hash functions)
	totalBits := expectedEntries * 10
	if totalBits < 1024 {
		totalBits = 1024 // Minimum 128 bytes
	}
	// Round up to next power of 2
	nBits := nextPowerOf2(totalBits)
	numWords := nBits / 64
	if numWords < 16 {
		numWords = 16
	}
	return &FastBloomFilter{
		bits: make([]uint64, numWords),
		mask: uint64(nBits - 1),
	}
}

// AddInt adds an int64 key into the filter.
func (bf *FastBloomFilter) AddInt(key int64) {
	if bf == nil || len(bf.bits) == 0 {
		return
	}
	h1 := splitmix64(uint64(key))
	h2 := splitmix64(h1 ^ 0x9e3779b97f4a7c15)

	bit1 := h1 & bf.mask
	bit2 := h2 & bf.mask

	bf.bits[bit1/64] |= (1 << (bit1 % 64))
	bf.bits[bit2/64] |= (1 << (bit2 % 64))
}

// MayContainInt tests whether an int64 key might be in the filter.
func (bf *FastBloomFilter) MayContainInt(key int64) bool {
	if bf == nil || len(bf.bits) == 0 {
		return true // Fail-open if no filter
	}
	h1 := splitmix64(uint64(key))
	bit1 := h1 & bf.mask
	if (bf.bits[bit1/64] & (1 << (bit1 % 64))) == 0 {
		return false
	}

	h2 := splitmix64(h1 ^ 0x9e3779b97f4a7c15)
	bit2 := h2 & bf.mask
	return (bf.bits[bit2/64] & (1 << (bit2 % 64))) != 0
}

// AddString adds a string key into the filter.
func (bf *FastBloomFilter) AddString(key string) {
	if bf == nil || len(bf.bits) == 0 {
		return
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(key))
	h1 := h.Sum64()
	h2 := splitmix64(h1 ^ 0x9e3779b97f4a7c15)

	bit1 := h1 & bf.mask
	bit2 := h2 & bf.mask

	bf.bits[bit1/64] |= (1 << (bit1 % 64))
	bf.bits[bit2/64] |= (1 << (bit2 % 64))
}

// MayContainString tests whether a string key might be in the filter.
func (bf *FastBloomFilter) MayContainString(key string) bool {
	if bf == nil || len(bf.bits) == 0 {
		return true // Fail-open
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(key))
	h1 := h.Sum64()

	bit1 := h1 & bf.mask
	if (bf.bits[bit1/64] & (1 << (bit1 % 64))) == 0 {
		return false
	}

	h2 := splitmix64(h1 ^ 0x9e3779b97f4a7c15)
	bit2 := h2 & bf.mask
	return (bf.bits[bit2/64] & (1 << (bit2 % 64))) != 0
}

// MayContainStorageValue tests whether a storage.Value might be present in the filter.
// NULL values always return false because equi-joins never match NULL.
// Key formatting matches HashJoinIterator's formatKeyVal(formatStorageVal(v)) so
// float64, case-insensitive strings, and cross-type numeric keys never false-negative.
func (bf *FastBloomFilter) MayContainStorageValue(v storage.Value) bool {
	if bf == nil || len(bf.bits) == 0 {
		return true
	}
	if v.IsNull {
		return false
	}
	if v.Type == storage.TypeInt {
		return bf.MayContainInt(v.IVal) || bf.MayContainString(strconv.FormatInt(v.IVal, 10))
	}
	if v.Type == storage.TypeFloat {
		if bf.MayContainString(formatKeyVal(v.FVal)) {
			return true
		}
		if v.FVal == 0 {
			return bf.MayContainInt(0) || bf.MayContainString("0")
		}
		if i := int64(v.FVal); float64(i) == v.FVal {
			return bf.MayContainInt(i)
		}
		return false
	}
	return bf.MayContainString(formatKeyVal(formatStorageVal(v)))
}

func resolveRuntimeFilterColIdx(schema *storage.TableSchema, alias, colName string) int {
	if schema == nil || colName == "" {
		return -1
	}
	bare := strings.TrimSpace(colName)
	if dot := strings.LastIndex(bare, "."); dot != -1 {
		prefix := strings.Trim(bare[:dot], "[]\"'` ")
		if prefix != "" && !strings.EqualFold(prefix, alias) && !strings.EqualFold(prefix, schema.Name) {
			return -1
		}
		bare = bare[dot+1:]
	}
	bare = strings.Trim(bare, "[]\"'`")
	if _, idx, ok := schema.FindColumn(bare); ok {
		return idx
	}
	return -1
}

func matchRuntimeFiltersRaw(schema *storage.TableSchema, raw []byte, filters []RuntimeBloomFilter) bool {
	for _, rf := range filters {
		if rf.Filter == nil || rf.ColIdx < 0 {
			continue
		}
		v, err := storage.ExtractColumnFromTuple(schema, raw, rf.ColIdx)
		if err != nil {
			continue // Fail-open on decode mismatch
		}
		if !rf.Filter.MayContainStorageValue(v) {
			return false
		}
	}
	return true
}

func matchRuntimeFiltersRow(row storage.Row, filters []RuntimeBloomFilter) bool {
	for _, rf := range filters {
		if rf.Filter == nil || rf.ColIdx < 0 {
			continue
		}
		if rf.ColIdx >= len(row.Values) {
			return false
		}
		if !rf.Filter.MayContainStorageValue(row.Values[rf.ColIdx]) {
			return false
		}
	}
	return true
}
