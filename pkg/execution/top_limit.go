package execution

import (
	"math"
	"strings"

	"lionsql/pkg/sqlutil"
)

// ApplyTopLimit truncates rows and values for TOP (N) PERCENT and TOP (N) WITH TIES
// after sorting, expanding the limit when WITH TIES matches trailing ORDER BY keys.
func ApplyTopLimit(
	rows []map[string]any,
	values [][]any,
	colsSchema []string,
	limitCount int64,
	isTopPercent bool,
	isTopWithTies bool,
	orderByClause string,
) ([]map[string]any, [][]any) {
	if (!isTopPercent && !isTopWithTies) || limitCount < 0 {
		return rows, values
	}
	rowCount := max(len(rows), len(values))
	effectiveLimit := limitCount
	if isTopPercent {
		if limitCount >= 100 {
			effectiveLimit = int64(rowCount)
		} else {
			fLimit := math.Ceil(float64(rowCount) * float64(limitCount) / 100.0)
			if math.IsNaN(fLimit) || math.IsInf(fLimit, 0) || fLimit >= float64(rowCount) {
				effectiveLimit = int64(rowCount)
			} else if fLimit < 0 {
				effectiveLimit = 0
			} else {
				effectiveLimit = int64(fLimit)
			}
		}
	}
	if isTopWithTies && effectiveLimit > 0 && effectiveLimit < int64(rowCount) && orderByClause != "" {
		orderItems := sqlutil.ParseOrderBy(orderByClause)
		orderColIndices := make([]int, len(orderItems))
		for oi, item := range orderItems {
			orderColIndices[oi] = -1
			colKey := sqlutil.CleanIdentifier(item.Column)
			if dot := strings.LastIndexByte(colKey, '.'); dot != -1 {
				colKey = colKey[dot+1:]
			}
			for ci, cname := range colsSchema {
				if strings.EqualFold(cname, colKey) || strings.EqualFold(cname, item.Column) {
					orderColIndices[oi] = ci
					break
				}
			}
		}
		baseIdx := int(effectiveLimit) - 1
		for effectiveLimit < int64(rowCount) {
			candIdx := int(effectiveLimit)
			tied := len(orderItems) > 0
			for oi, ci := range orderColIndices {
				var vA, vB any
				if ci >= 0 && baseIdx < len(values) && candIdx < len(values) && ci < len(values[baseIdx]) && ci < len(values[candIdx]) {
					vA = values[baseIdx][ci]
					vB = values[candIdx][ci]
				} else if baseIdx < len(rows) && candIdx < len(rows) {
					colKey := sqlutil.CleanIdentifier(orderItems[oi].Column)
					vA = rows[baseIdx][colKey]
					vB = rows[candIdx][colKey]
				} else {
					tied = false
					break
				}
				if CompareValues(vA, vB) != 0 {
					tied = false
					break
				}
			}
			if !tied {
				break
			}
			effectiveLimit++
		}
	}
	if effectiveLimit < int64(rowCount) {
		if len(rows) >= int(effectiveLimit) {
			rows = rows[:effectiveLimit]
		}
		if len(values) >= int(effectiveLimit) {
			values = values[:effectiveLimit]
		}
	}
	return rows, values
}
