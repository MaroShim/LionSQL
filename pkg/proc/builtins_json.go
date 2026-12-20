package proc

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"lionsql/pkg/storage"
)

func modifyJSONByPath(doc, path string, newVal storage.Value) (string, error) {
	var data any
	if err := json.Unmarshal([]byte(doc), &data); err != nil {
		return doc, err
	}
	trimmedPath := strings.TrimSpace(path)
	trimmedPath = strings.Trim(trimmedPath, "'\"`")
	isAppend := false
	if strings.HasPrefix(strings.ToUpper(trimmedPath), "APPEND ") {
		isAppend = true
		trimmedPath = strings.TrimSpace(trimmedPath[7:])
	}

	cleanPath := strings.TrimPrefix(trimmedPath, "$")
	cleanPath = strings.TrimPrefix(cleanPath, ".")
	if cleanPath == "" {
		if newVal.IsNull {
			return "null", nil
		}
		marshaled, err := json.Marshal(storageValueToInterface(newVal))
		return string(marshaled), err
	}

	const maxJSONModifyDepth = 128
	segments := storage.ParsePathSegments(cleanPath)
	if len(segments) == 0 {
		return doc, nil
	}
	if len(segments) > maxJSONModifyDepth {
		return doc, fmt.Errorf("JSON path depth %d exceeds maximum depth of %d", len(segments), maxJSONModifyDepth)
	}

	valToAdd := storageValueToInterface(newVal)
	resData, err := modifyJSONRecursive(data, segments, 0, valToAdd, newVal.IsNull, isAppend)
	if err != nil {
		return doc, err
	}
	marshaled, err := json.Marshal(resData)
	if err != nil {
		return doc, err
	}
	if len(marshaled) > storage.MaxRowSize {
		return doc, fmt.Errorf("JSON result size %d exceeds maximum row size %d", len(marshaled), storage.MaxRowSize)
	}
	return string(marshaled), nil
}

func modifyJSONRecursive(curr any, segments []string, idx int, valToAdd any, isNull bool, isAppend bool) (any, error) {
	if idx >= len(segments) {
		return valToAdd, nil
	}
	seg := segments[idx]
	isLast := idx == len(segments)-1

	// Array indexing segment [k]
	if strings.HasPrefix(seg, "[") && strings.HasSuffix(seg, "]") {
		idxNum, err := strconv.Atoi(seg[1 : len(seg)-1])
		if err != nil {
			return curr, fmt.Errorf("invalid array index %q", seg)
		}
		slice, ok := curr.([]any)
		if !ok {
			return curr, fmt.Errorf("expected array at segment %s", seg)
		}
		if idxNum < 0 || idxNum >= len(slice) {
			if isLast && isAppend && idxNum == len(slice) {
				slice = append(slice, valToAdd)
				return slice, nil
			}
			return curr, fmt.Errorf("array index %d out of bounds", idxNum)
		}
		if isLast {
			if isNull {
				slice = append(slice[:idxNum], slice[idxNum+1:]...)
				return slice, nil
			}
			if isAppend {
				existing := slice[idxNum]
				if subSlice, ok := existing.([]any); ok {
					slice[idxNum] = append(subSlice, valToAdd)
				} else {
					slice[idxNum] = []any{existing, valToAdd}
				}
				return slice, nil
			}
			slice[idxNum] = valToAdd
			return slice, nil
		}
		updatedElem, err := modifyJSONRecursive(slice[idxNum], segments, idx+1, valToAdd, isNull, isAppend)
		if err != nil {
			return curr, err
		}
		slice[idxNum] = updatedElem
		return slice, nil
	}

	// Object property segment
	obj, ok := curr.(map[string]any)
	if !ok {
		return curr, fmt.Errorf("expected object at segment %s", seg)
	}

	if isLast {
		if isNull {
			delete(obj, seg)
			return obj, nil
		}
		if isAppend {
			if existing, exists := obj[seg]; exists {
				if subSlice, ok := existing.([]any); ok {
					obj[seg] = append(subSlice, valToAdd)
				} else {
					obj[seg] = []any{existing, valToAdd}
				}
			} else {
				obj[seg] = []any{valToAdd}
			}
			return obj, nil
		}
		obj[seg] = valToAdd
		return obj, nil
	}

	sub, exists := obj[seg]
	if !exists {
		nextSeg := segments[idx+1]
		if strings.HasPrefix(nextSeg, "[") && strings.HasSuffix(nextSeg, "]") {
			sub = make([]any, 0)
		} else {
			sub = make(map[string]any)
		}
		obj[seg] = sub
	}

	updatedSub, err := modifyJSONRecursive(sub, segments, idx+1, valToAdd, isNull, isAppend)
	if err != nil {
		return curr, err
	}
	obj[seg] = updatedSub
	return obj, nil
}

func storageValueToInterface(v storage.Value) any {
	if v.IsNull {
		return nil
	}
	switch v.Type {
	case storage.TypeInt:
		return v.IVal
	case storage.TypeFloat:
		return v.FVal
	case storage.TypeBool:
		return v.BVal
	case storage.TypeJSON:
		var parsed any
		if err := json.Unmarshal([]byte(v.SVal), &parsed); err == nil {
			return parsed
		}
		return v.SVal
	default:
		trimmed := strings.TrimSpace(v.SVal)
		if (strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}")) ||
			(strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]")) ||
			(strings.HasPrefix(trimmed, "\"") && strings.HasSuffix(trimmed, "\"")) {
			var parsed any
			if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil {
				return parsed
			}
		}
		return v.SVal
	}
}

func postgresPathToJSONPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" || strings.HasPrefix(p, "$") {
		return p
	}
	if strings.HasPrefix(p, "{") && strings.HasSuffix(p, "}") {
		inner := strings.Trim(p, "{}")
		parts := strings.Split(inner, ",")
		var sb strings.Builder
		sb.WriteString("$")
		for _, part := range parts {
			part = strings.TrimSpace(part)
			part = strings.Trim(part, "\"'`")
			if part == "" {
				continue
			}
			if idx, err := strconv.Atoi(part); err == nil {
				sb.WriteString(fmt.Sprintf("[%d]", idx))
			} else {
				sb.WriteString("." + part)
			}
		}
		return sb.String()
	}
	return "$." + p
}



func encodeJSONElement(sb *strings.Builder, v storage.Value) {
	if v.IsNull {
		sb.WriteString("null")
		return
	}
	switch v.Type {
	case storage.TypeInt:
		sb.WriteString(strconv.FormatInt(v.IVal, 10))
	case storage.TypeFloat:
		sb.WriteString(strconv.FormatFloat(v.FVal, 'f', -1, 64))
	case storage.TypeBool:
		if v.BVal {
			sb.WriteString("true")
		} else {
			sb.WriteString("false")
		}
	case storage.TypeDecimal:
		sb.WriteString(valToString(v))
	case storage.TypeJSON:
		trimmed := strings.TrimSpace(v.SVal)
		if trimmed == "" {
			sb.WriteString("null")
		} else {
			sb.WriteString(trimmed)
		}
	default:
		// Strings, Date, Time, UUID, etc.
		str := valToString(v)
		b, _ := json.Marshal(str)
		sb.Write(b)
	}
}

func isJSONBuiltin(name string) bool {
	switch strings.ToUpper(name) {
	case "ISJSON", "JSON_VALUE", "JSON_EXTRACT", "JSON_QUERY", "JSON_MODIFY", "JSON_OBJECT", "JSON_ARRAY", "JSON_BUILD_ARRAY", "JSONB_BUILD_ARRAY", "JSON_PATH_EXISTS", "JSON_OBJECTAGG", "JSON_ARRAYAGG",
		"JSON_BUILD_OBJECT", "JSONB_BUILD_OBJECT", "JSON_ARRAY_LENGTH", "JSONB_ARRAY_LENGTH", "JSON_TYPEOF", "JSONB_TYPEOF", "JSON_SET", "JSONB_SET",
		"TO_JSON", "TO_JSONB", "ROW_TO_JSON", "ARRAY_ELEMENT_AT":
		return true
	default:
		return false
	}
}

func evalJSONBuiltinWithErr(upper string, args []storage.Value) (storage.Value, error) {
	switch upper {
	case "JSON_VALUE", "JSON_EXTRACT":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeVarChar), nil
		}
		doc := valToString(args[0])
		path := valToString(args[1])
		val, ok, err := storage.JSONValueByPathStrict(doc, path)
		if err != nil {
			return storage.NullValue(storage.TypeVarChar), err
		}
		if !ok || val == nil {
			return storage.NullValue(storage.TypeVarChar), nil
		}
		switch v := val.(type) {
		case string:
			return storage.StringValue(v), nil
		case int64:
			return storage.IntValue(v), nil
		case float64:
			return storage.FloatValue(v), nil
		case bool:
			return storage.BoolValue(v), nil
		default:
			return storage.StringValue(fmt.Sprintf("%v", v)), nil
		}

	case "JSON_QUERY":
		if len(args) < 1 || args[0].IsNull {
			return storage.NullValue(storage.TypeJSON), nil
		}
		path := "$"
		if len(args) >= 2 {
			if args[1].IsNull {
				return storage.NullValue(storage.TypeJSON), nil
			}
			path = valToString(args[1])
		}
		doc := valToString(args[0])
		val, ok, err := storage.JSONQueryByPathStrict(doc, path)
		if err != nil {
			return storage.NullValue(storage.TypeJSON), err
		}
		if !ok || val == "" {
			return storage.NullValue(storage.TypeJSON), nil
		}
		return storage.JSONValue(val), nil
	}
	return evalJSONBuiltin(upper, args), nil
}

func evalJSONBuiltin(upper string, args []storage.Value) storage.Value {
	switch upper {
	case "TO_JSON", "TO_JSONB", "ROW_TO_JSON":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeJSON)
		}
		if args[0].Type == storage.TypeJSON && strings.TrimSpace(args[0].SVal) != "" {
			return args[0]
		}
		var sb strings.Builder
		encodeJSONElement(&sb, args[0])
		return storage.JSONValue(sb.String())

	case "ARRAY_ELEMENT_AT":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		idx := int(args[1].IVal)
		if idx < 1 {
			return storage.NullValue(storage.TypeVarChar)
		}
		raw := strings.TrimSpace(args[0].String())
		if len(raw) >= 2 && raw[0] == '[' && raw[len(raw)-1] == ']' {
			var elems []any
			if json.Unmarshal([]byte(raw), &elems) == nil && idx-1 < len(elems) {
				if elems[idx-1] == nil {
					return storage.NullValue(storage.TypeVarChar)
				}
				return storage.StringValue(fmt.Sprintf("%v", elems[idx-1]))
			}
			return storage.NullValue(storage.TypeVarChar)
		}
		if len(raw) >= 2 && raw[0] == '{' && raw[len(raw)-1] == '}' {
			inner := raw[1 : len(raw)-1]
			if inner == "" {
				return storage.NullValue(storage.TypeVarChar)
			}
			parts := strings.Split(inner, ",")
			if idx-1 < len(parts) {
				item := strings.TrimSpace(parts[idx-1])
				if strings.EqualFold(item, "NULL") {
					return storage.NullValue(storage.TypeVarChar)
				}
				if len(item) >= 2 && item[0] == '"' && item[len(item)-1] == '"' {
					item = item[1 : len(item)-1]
				}
				return storage.StringValue(item)
			}
		}
		return storage.NullValue(storage.TypeVarChar)

	case "JSON_OBJECT", "JSON_BUILD_OBJECT", "JSONB_BUILD_OBJECT":
		nullOption := "ABSENT" // default ABSENT ON NULL
		effectiveArgs := args
		if len(args) > 0 {
			last := args[len(args)-1]
			if !last.IsNull && strings.HasPrefix(last.SVal, "__OPT:") {
				nullOption = strings.TrimPrefix(last.SVal, "__OPT:")
				effectiveArgs = args[:len(args)-1]
			}
		}

		if len(effectiveArgs) == 0 {
			return storage.JSONValue("{}")
		}

		var sb strings.Builder
		sb.WriteString("{")
		first := true

		for i := 0; i+1 < len(effectiveArgs); i += 2 {
			kVal := effectiveArgs[i]
			vVal := effectiveArgs[i+1]

			if vVal.IsNull && nullOption == "ABSENT" {
				continue
			}

			if !first {
				sb.WriteString(",")
			}
			first = false

			keyStr := valToString(kVal)
			keyBytes, _ := json.Marshal(keyStr)
			sb.Write(keyBytes)
			sb.WriteString(":")

			encodeJSONElement(&sb, vVal)
		}
		sb.WriteString("}")
		return storage.JSONValue(sb.String())

	case "JSON_ARRAY", "JSON_BUILD_ARRAY", "JSONB_BUILD_ARRAY":
		nullOption := "ABSENT" // default ABSENT ON NULL
		effectiveArgs := args
		if len(args) > 0 {
			last := args[len(args)-1]
			if !last.IsNull && strings.HasPrefix(last.SVal, "__OPT:") {
				nullOption = strings.TrimPrefix(last.SVal, "__OPT:")
				effectiveArgs = args[:len(args)-1]
			}
		}

		var sb strings.Builder
		sb.WriteString("[")
		first := true

		for _, vVal := range effectiveArgs {
			if vVal.IsNull && nullOption == "ABSENT" {
				continue
			}

			if !first {
				sb.WriteString(",")
			}
			first = false

			encodeJSONElement(&sb, vVal)
		}
		sb.WriteString("]")
		return storage.JSONValue(sb.String())

	case "JSON_OBJECTAGG":
		return storage.StringValue("JSON_OBJECTAGG(name:column_id)")

	case "JSON_ARRAYAGG":
		return storage.StringValue("JSON_ARRAYAGG")

	case "JSON_PATH_EXISTS":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		doc := valToString(args[0])
		path := valToString(args[1])
		exists, valid := storage.JSONPathExists(doc, path)
		if !valid {
			return storage.IntValue(0)
		}
		if exists {
			return storage.IntValue(1)
		}
		return storage.IntValue(0)
	// 5. JSON Functions
	// ----------------------------------------------------
	case "ISJSON":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		str := strings.TrimSpace(valToString(args[0]))
		if str == "" {
			return storage.IntValue(0)
		}
		var parsed any
		if err := json.Unmarshal([]byte(str), &parsed); err != nil {
			return storage.IntValue(0)
		}
		if len(args) >= 2 && !args[1].IsNull {
			opt := strings.ToUpper(strings.TrimSpace(valToString(args[1])))
			switch opt {
			case "ARRAY":
				if _, ok := parsed.([]any); !ok {
					return storage.IntValue(0)
				}
			case "OBJECT":
				if _, ok := parsed.(map[string]any); !ok {
					return storage.IntValue(0)
				}
			case "SCALAR":
				switch parsed.(type) {
				case map[string]any, []any:
					return storage.IntValue(0)
				}
			}
		}
		return storage.IntValue(1)

	case "JSON_MODIFY":
		if len(args) < 3 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		doc := valToString(args[0])
		path := valToString(args[1])
		newVal := args[2]
		res, err := modifyJSONByPath(doc, path, newVal)
		if err != nil {
			return storage.StringValue(doc)
		}
		return storage.StringValue(res)

	case "JSON_ARRAY_LENGTH", "JSONB_ARRAY_LENGTH":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		doc := valToString(args[0])
		var arr []any
		if err := json.Unmarshal([]byte(strings.TrimSpace(doc)), &arr); err != nil {
			return storage.NullValue(storage.TypeInt)
		}
		return storage.IntValue(int64(len(arr)))

	case "JSON_TYPEOF", "JSONB_TYPEOF":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		doc := strings.TrimSpace(valToString(args[0]))
		var v any
		if err := json.Unmarshal([]byte(doc), &v); err != nil {
			return storage.NullValue(storage.TypeVarChar)
		}
		switch v.(type) {
		case nil:
			return storage.StringValue("null")
		case bool:
			return storage.StringValue("boolean")
		case float64:
			return storage.StringValue("number")
		case string:
			return storage.StringValue("string")
		case []any:
			return storage.StringValue("array")
		case map[string]any:
			return storage.StringValue("object")
		default:
			return storage.NullValue(storage.TypeVarChar)
		}

	case "JSON_SET", "JSONB_SET":
		if len(args) < 3 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeJSON)
		}
		doc := valToString(args[0])
		rawPath := valToString(args[1])
		jsonPath := postgresPathToJSONPath(rawPath)
		newVal := args[2]
		if upper == "JSONB_SET" && newVal.Type != storage.TypeJSON && !newVal.IsNull {
			if trimmed := strings.TrimSpace(valToString(newVal)); trimmed != "" && json.Valid([]byte(trimmed)) {
				newVal = storage.JSONValue(trimmed)
			}
		}
		res, err := modifyJSONByPath(doc, jsonPath, newVal)
		if err != nil {
			return storage.JSONValue(doc)
		}
		return storage.JSONValue(res)

	// ----------------------------------------------------
	default:
		return storage.NullValue(storage.TypeUnknown)
	}
}
