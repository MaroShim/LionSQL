package proc

import (
	"strings"

	"lionsql/pkg/storage"
)

// ParseLiteralDefault parses a literal SQL expression or default value string into a storage.Value.
// It delegates to storage.ParseLiteralDefault first and falls back to expression evaluation
// (e.g. NOW() + INTERVAL '30 days') when a non-null default expression is provided.
func ParseLiteralDefault(s string, targetType storage.DataType) storage.Value {
	v := storage.ParseLiteralDefault(s, targetType)
	if !v.IsNull {
		return v
	}
	trimmed := strings.TrimSpace(s)
	if trimmed == "" || strings.EqualFold(trimmed, "NULL") || strings.EqualFold(trimmed, "DEFAULT") {
		return v
	}
	if expr := ParseExprLowest(trimmed); expr != nil {
		if res, err := EvalRowExpr(expr, nil, nil); err == nil && res != nil {
			return storage.ValueFromAny(res, targetType)
		}
	}
	return v
}
