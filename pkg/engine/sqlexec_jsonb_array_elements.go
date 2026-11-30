package engine

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"lionsql/pkg/proc"
	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

func isJsonbArrayElementsSelect(query string) bool {
	trimmed := strings.TrimSpace(query)
	if !sqlutil.HasPrefixKeyword(trimmed, "SELECT") {
		return false
	}
	fromIdx := sqlutil.FindTopLevelKeyword(trimmed, "FROM")
	if fromIdx == -1 {
		return false
	}
	afterFrom := strings.TrimSpace(trimmed[fromIdx+4:])
	return sqlutil.HasPrefixKeyword(afterFrom, "jsonb_array_elements") ||
		sqlutil.HasPrefixKeyword(afterFrom, "json_array_elements")
}

func (s *Coordinator) execJsonbArrayElementsSelect(query string, start time.Time, cs *ClientSession) (*QueryResult, error) {
	cleaned := strings.TrimSpace(query)

	fromIdx := sqlutil.FindTopLevelKeyword(cleaned, "FROM")
	if fromIdx == -1 {
		return nil, fmt.Errorf("invalid jsonb_array_elements query: missing FROM")
	}
	projStr := strings.TrimSpace(cleaned[6:fromIdx])

	fnIdx := sqlutil.FindKeyword(cleaned[fromIdx:], "jsonb_array_elements", false)
	fnName := "jsonb_array_elements"
	if fnIdx == -1 {
		fnIdx = sqlutil.FindKeyword(cleaned[fromIdx:], "json_array_elements", false)
		fnName = "json_array_elements"
	}
	if fnIdx == -1 {
		return nil, fmt.Errorf("invalid jsonb_array_elements query")
	}

	openParen := fromIdx + fnIdx + len(fnName)
	for openParen < len(cleaned) && cleaned[openParen] != '(' {
		openParen++
	}
	if openParen >= len(cleaned) {
		return nil, fmt.Errorf("invalid jsonb_array_elements query: missing opening parenthesis")
	}

	closeParen := sqlutil.FindMatchingParen(cleaned, openParen)
	if closeParen == -1 {
		return nil, fmt.Errorf("invalid jsonb_array_elements query: unclosed parenthesis")
	}

	argRaw := strings.TrimSpace(cleaned[openParen+1 : closeParen])
	rest := strings.TrimSpace(cleaned[closeParen+1:])

	// Parse tail: [AS alias] [WHERE ...]
	alias := ""
	whereClause := ""
	whereIdx := sqlutil.FindTopLevelKeyword(rest, "WHERE")
	aliasPart := rest
	if whereIdx != -1 {
		aliasPart = strings.TrimSpace(rest[:whereIdx])
		whereClause = strings.TrimSpace(rest[whereIdx+5:])
	}
	if rem, ok := sqlutil.TrimPrefixKeyword(aliasPart, "AS"); ok {
		alias = cleanIdentifier(strings.TrimSpace(rem))
	} else if aliasPart != "" {
		alias = cleanIdentifier(strings.TrimSpace(aliasPart))
	}
	colName := "value"
	if alias != "" {
		colName = alias
	}

	// Evaluate argRaw
	var jsonDoc string
	if argRaw != "" {
		parser := proc.NewParser(proc.NewLexer(argRaw))
		expr := parser.ParseExpr()
		if expr != nil && len(parser.Errors()) == 0 {
			val, _ := proc.EvalRowExpr(expr, nil, nil)
			if val != nil {
				if sv, ok := val.(storage.Value); ok {
					if !sv.IsNull {
						jsonDoc = sv.SVal
					}
				} else {
					jsonDoc = fmt.Sprintf("%v", val)
				}
			}
		} else {
			jsonDoc = strings.Trim(argRaw, "'\"`")
		}
	}

	var rawElements []any
	if trimmedDoc := strings.TrimSpace(jsonDoc); trimmedDoc != "" && strings.HasPrefix(trimmedDoc, "[") && strings.HasSuffix(trimmedDoc, "]") {
		_ = json.Unmarshal([]byte(trimmedDoc), &rawElements)
	}

	var rows []map[string]any
	for _, item := range rawElements {
		b, _ := json.Marshal(item)
		itemStr := string(b)
		row := map[string]any{
			"value":                itemStr,
			colName:                itemStr,
			"elem":                 itemStr,
			"step":                 itemStr,
			"jsonb_array_elements": itemStr,
		}
		if alias != "" {
			row[alias+".value"] = itemStr
			row[alias+"."+colName] = itemStr
			row[alias] = itemStr
		}

		if whereClause != "" {
			wParser := proc.NewParser(proc.NewLexer(whereClause))
			wExpr := wParser.ParseExpr()
			if wExpr != nil && len(wParser.Errors()) == 0 {
				res, _ := proc.EvalRowExpr(wExpr, row, nil)
				matched := false
				if b, ok := res.(bool); ok && b {
					matched = true
				} else if iv, ok := res.(int64); ok && iv != 0 {
					matched = true
				} else if sv, ok := res.(storage.Value); ok && !sv.IsNull && sv.BVal {
					matched = true
				}
				if !matched {
					continue
				}
			}
		}

		rows = append(rows, row)
	}

	// Check if projection is an aggregate (e.g. jsonb_agg(...))
	upperProj := strings.ToUpper(strings.TrimSpace(projStr))
	if strings.HasPrefix(upperProj, "JSONB_AGG(") || strings.HasPrefix(upperProj, "JSON_AGG(") {
		openP := strings.Index(projStr, "(")
		closeP := strings.LastIndex(projStr, ")")
		var aggArg string
		if openP != -1 && closeP > openP {
			aggArg = strings.TrimSpace(projStr[openP+1 : closeP])
		}

		if len(rows) == 0 {
			resRow := map[string]any{
				"jsonb_agg": nil,
			}
			return &QueryResult{
				Columns:    []string{"jsonb_agg"},
				Rows:       []map[string]any{resRow},
				Success:    true,
				DurationUS: time.Since(start).Microseconds(),
			}, nil
		}

		var collected []any
		for _, r := range rows {
			if aggArg == "" || aggArg == "*" {
				collected = append(collected, r[colName])
				continue
			}
			pParser := proc.NewParser(proc.NewLexer(aggArg))
			pExpr := pParser.ParseExpr()
			if pExpr != nil && len(pParser.Errors()) == 0 {
				val, _ := proc.EvalRowExpr(pExpr, r, nil)
				if val != nil {
					valStr := fmt.Sprintf("%v", val)
					if sv, ok := val.(storage.Value); ok {
						valStr = sv.SVal
					}
					var parsed any
					if err := json.Unmarshal([]byte(valStr), &parsed); err == nil {
						collected = append(collected, parsed)
					} else {
						collected = append(collected, valStr)
					}
				} else {
					collected = append(collected, nil)
				}
			}
		}
		aggBytes, _ := json.Marshal(collected)
		resRow := map[string]any{
			"jsonb_agg": string(aggBytes),
		}
		return &QueryResult{
			Columns:    []string{"jsonb_agg"},
			Rows:       []map[string]any{resRow},
			Success:    true,
			DurationUS: time.Since(start).Microseconds(),
		}, nil
	}

	// Normal projection
	if projStr == "*" || projStr == colName {
		resRows := make([]map[string]any, len(rows))
		for i, r := range rows {
			resRows[i] = map[string]any{colName: r[colName]}
		}
		return &QueryResult{
			Columns:    []string{colName},
			Rows:       resRows,
			Success:    true,
			DurationUS: time.Since(start).Microseconds(),
		}, nil
	}

	// Project expressions
	projParts := sqlutil.SplitTopLevel(projStr, ',')
	var resCols []string
	for _, p := range projParts {
		p = strings.TrimSpace(p)
		alias := p
		if rem, ok := sqlutil.TrimPrefixKeyword(p, "AS"); ok {
			alias = cleanIdentifier(strings.TrimSpace(rem))
		}
		resCols = append(resCols, alias)
	}

	var resRows []map[string]any
	for _, r := range rows {
		rowMap := make(map[string]any, len(projParts))
		for idx, p := range projParts {
			p = strings.TrimSpace(p)
			cName := resCols[idx]
			pParser := proc.NewParser(proc.NewLexer(p))
			pExpr := pParser.ParseExpr()
			if pExpr != nil && len(pParser.Errors()) == 0 {
				v, _ := proc.EvalRowExpr(pExpr, r, nil)
				rowMap[cName] = v
			} else if val, ok := r[p]; ok {
				rowMap[cName] = val
			} else {
				rowMap[cName] = nil
			}
		}
		resRows = append(resRows, rowMap)
	}

	return &QueryResult{
		Columns:    resCols,
		Rows:       resRows,
		Success:    true,
		DurationUS: time.Since(start).Microseconds(),
	}, nil
}
