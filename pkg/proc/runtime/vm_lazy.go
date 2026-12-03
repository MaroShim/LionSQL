package runtime

import (
	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
)

type directEqCheck struct {
	colIdx int
	target storage.Value
}

// extractFastEqConditions prepares single/composite column direct equality checks for lazy tuple decoding.
func (f *VMFrame) extractFastEqConditions(schema *storage.TableSchema, where proc.Expr) []directEqCheck {
	if schema == nil || where == nil {
		return nil
	}
	f.syncEvalCtx()
	evalCtx := f.buildRowEvalMap(nil)
	eqMap := extractAllEqConditions(where)
	if len(eqMap) == 0 {
		return nil
	}

	var fast []directEqCheck
	for colIdent, expr := range eqMap {
		if colSchema, cIdx, found := schema.FindColumn(colIdent); found {
			if vAny, err := proc.EvalRowExpr(expr, evalCtx, nil); err == nil {
				target := toStorageValue(vAny)
				if colSchema != nil && colSchema.Type == storage.TypeBool && target.Type != storage.TypeBool {
					if b, ok := storage.ToBoolValue(target); ok {
						target = storage.BoolValue(b)
					}
				}
				fast = append(fast, directEqCheck{
					colIdx: cIdx,
					target: target,
				})
			}
		}
	}
	return fast
}

// canSkipRawTuple reports whether the raw tuple fails fast equality checks.
func canSkipRawTuple(rawCur storage.RawTupleCursor, schema *storage.TableSchema, checks []directEqCheck) bool {
	if rawCur == nil || schema == nil || len(checks) == 0 {
		return false
	}
	rawBytes, ok := rawCur.RawTuple()
	if !ok || len(rawBytes) == 0 {
		return false
	}
	for _, chk := range checks {
		val, err := storage.ExtractColumnFromTuple(schema, rawBytes, chk.colIdx)
		if err != nil || !val.Equal(chk.target) {
			return true // skip because condition failed
		}
	}
	return false
}
