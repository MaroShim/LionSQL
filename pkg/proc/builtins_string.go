package proc

import (
	"bytes"
	"compress/gzip"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

func computeSoundex(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if len(s) == 0 {
		return "0000"
	}
	runes := []rune(s)
	var filtered []rune
	for _, r := range runes {
		if r >= 'A' && r <= 'Z' {
			filtered = append(filtered, r)
		}
	}
	if len(filtered) == 0 {
		return "0000"
	}
	firstChar := filtered[0]
	getDigit := func(r rune) byte {
		switch r {
		case 'B', 'F', 'P', 'V':
			return '1'
		case 'C', 'G', 'J', 'K', 'Q', 'S', 'X', 'Z':
			return '2'
		case 'D', 'T':
			return '3'
		case 'L':
			return '4'
		case 'M', 'N':
			return '5'
		case 'R':
			return '6'
		default:
			return '0'
		}
	}

	var digits []byte
	lastDigit := getDigit(firstChar)
	for i := 1; i < len(filtered); i++ {
		d := getDigit(filtered[i])
		if d != '0' && d != lastDigit {
			digits = append(digits, d)
		}
		if filtered[i] != 'H' && filtered[i] != 'W' {
			lastDigit = d
		}
		if len(digits) == 3 {
			break
		}
	}
	for len(digits) < 3 {
		digits = append(digits, '0')
	}
	return string(firstChar) + string(digits[:3])
}

func ComputePatindex(pattern, text string) int64 {
	if pattern == "" || text == "" {
		return 0
	}
	leadingPercent := strings.HasPrefix(pattern, "%")
	trailingPercent := strings.HasSuffix(pattern, "%")

	sub := pattern
	if leadingPercent {
		sub = sub[1:]
	}
	if trailingPercent && len(sub) > 0 {
		sub = sub[:len(sub)-1]
	}
	if sub == "" {
		return 1
	}

	var rx strings.Builder
	if !leadingPercent {
		rx.WriteString("^")
	}

	runes := []rune(sub)
	for i := 0; i < len(runes); i++ {
		ch := runes[i]
		switch ch {
		case '%':
			rx.WriteString(".*?")
		case '_':
			rx.WriteString(".")
		case '[':
			j := i + 1
			if j < len(runes) && runes[j] == '^' {
				j++
			}
			if j < len(runes) && runes[j] == ']' {
				j++
			}
			for j < len(runes) && runes[j] != ']' {
				j++
			}
			if j < len(runes) && runes[j] == ']' {
				bracketContent := string(runes[i : j+1])
				rx.WriteString(bracketContent)
				i = j
			} else {
				rx.WriteString(regexp.QuoteMeta(string(ch)))
			}
		default:
			rx.WriteString(regexp.QuoteMeta(string(ch)))
		}
	}

	if !trailingPercent {
		rx.WriteString("$")
	}

	re, err := sqlutil.CompileCachedRegex("(?i)" + rx.String())
	if err != nil {
		return 0
	}

	loc := re.FindStringIndex(text)
	if loc == nil {
		return 0
	}
	matchedRunes := []rune(text[:loc[0]])
	return int64(len(matchedRunes) + 1)
}


func formatNumberCustom(num float64, format string) string {
	f := strings.TrimSpace(format)
	upper := strings.ToUpper(f)
	if strings.HasPrefix(upper, "N") {
		dec := 2
		if len(upper) > 1 {
			if d, err := strconv.Atoi(upper[1:]); err == nil {
				dec = d
			}
		}
		return formatWithCommas(num, dec)
	}
	if strings.HasPrefix(upper, "C") {
		dec := 2
		if len(upper) > 1 {
			if d, err := strconv.Atoi(upper[1:]); err == nil {
				dec = d
			}
		}
		return "$" + formatWithCommas(num, dec)
	}
	if strings.HasPrefix(upper, "P") {
		dec := 2
		if len(upper) > 1 {
			if d, err := strconv.Atoi(upper[1:]); err == nil {
				dec = d
			}
		}
		return formatWithCommas(num*100, dec) + "%"
	}
	if strings.HasPrefix(upper, "D") {
		width := 1
		if len(upper) > 1 {
			if w, err := strconv.Atoi(upper[1:]); err == nil {
				width = w
			}
		}
		return fmt.Sprintf("%0*d", width, int64(num))
	}
	if strings.Count(f, "0") == len(f) && len(f) > 0 {
		return fmt.Sprintf("%0*d", len(f), int64(num))
	}
	return strconv.FormatFloat(num, 'f', -1, 64)
}

func formatWithCommas(n float64, decimals int) string {
	str := strconv.FormatFloat(n, 'f', decimals, 64)
	parts := strings.Split(str, ".")
	intPart := parts[0]
	isNeg := false
	if strings.HasPrefix(intPart, "-") {
		isNeg = true
		intPart = intPart[1:]
	}
	var res []byte
	for i, c := range intPart {
		if i > 0 && (len(intPart)-i)%3 == 0 {
			res = append(res, ',')
		}
		res = append(res, byte(c))
	}
	out := string(res)
	if isNeg {
		out = "-" + out
	}
	if len(parts) > 1 {
		out += "." + parts[1]
	}
	return out
}



func isStringBuiltin(name string) bool {
	switch name {
	case "CONCAT", "CONCAT_WS", "QUOTENAME", "QUOTE_IDENT", "QUOTE_LITERAL", "ASCII", "CHAR", "CHR", "LEN", "LENGTH", "CHAR_LENGTH", "CHARACTER_LENGTH", "DATALENGTH", "UPPER", "LOWER", "TRIM", "BTRIM", "LTRIM", "RTRIM",
		"LEFT", "RIGHT", "SUBSTRING", "SUBSTR", "REPLACE", "REVERSE", "CHARINDEX", "SPACE", "REPLICATE", "REPEAT", "STUFF",
		"PARSENAME", "STRING_ESCAPE", "FORMATMESSAGE", "STR",
		"PATINDEX", "UNICODE", "NCHAR", "SOUNDEX", "DIFFERENCE", "TRANSLATE", "FORMAT",
		"STRPOS", "INSTR", "MD5", "SHA256", "HEX", "UNHEX", "ENCODE", "LPAD", "RPAD", "OCTET_LENGTH", "BIT_LENGTH", "INITCAP", "TO_CHAR",
		"GREP", "REGEXP_LIKE", "AWK", "SPLIT_PART",
		"COMPRESS", "DECOMPRESS", "FN_VARBINTOHEXSTR", "FN_VARBINTOHEXSUBSTRING":
		return true
	default:
		return false
	}
}

func evalStringBuiltinWithErr(upper string, args []storage.Value) (storage.Value, error) {
	switch upper {
	case "LEFT", "RIGHT":
		if len(args) >= 2 && !args[1].IsNull {
			if n64, ok := toIntNum(args[1]); ok && n64 < 0 {
				return storage.NullValue(storage.TypeVarChar), fmt.Errorf("Msg 536, Level 16, State 5: Invalid length parameter passed to the LEFT or SUBSTRING function.")
			}
		}
	case "SUBSTRING", "SUBSTR":
		if len(args) >= 3 && !args[2].IsNull {
			if n64, ok := toIntNum(args[2]); ok && n64 < 0 {
				return storage.NullValue(storage.TypeVarChar), fmt.Errorf("Msg 536, Level 16, State 5: Invalid length parameter passed to the LEFT or SUBSTRING function.")
			}
		}
	case "FORMAT", "TO_CHAR":
		if len(args) >= 2 && !args[0].IsNull && !args[1].IsNull {
			if _, isDate := parseDateValue(args[0]); !isDate {
				if _, isNum := toFloatNum(args[0]); isNum {
					if err := validateNumericFormatBounds(valToString(args[1])); err != nil {
						return storage.NullValue(storage.TypeVarChar), err
					}
				}
			}
		}
	case "REPLACE":
		if len(args) >= 3 && !args[0].IsNull && !args[1].IsNull && !args[2].IsNull {
			str := valToString(args[0])
			oldSub := valToString(args[1])
			newSub := valToString(args[2])
			if oldSub != "" && len(newSub) > len(oldSub) {
				cnt := strings.Count(str, oldSub)
				extra := int64(cnt) * int64(len(newSub)-len(oldSub))
				if int64(len(str))+extra > int64(storage.MaxRowSize) {
					return storage.NullValue(storage.TypeVarChar), fmt.Errorf("REPLACE result exceeds maximum row size %d", storage.MaxRowSize)
				}
			}
		}
	case "CONCAT":
		var total int64
		for _, a := range args {
			if !a.IsNull {
				total += int64(len(valToString(a)))
				if total > int64(storage.MaxRowSize) {
					return storage.NullValue(storage.TypeVarChar), fmt.Errorf("CONCAT result exceeds maximum row size %d", storage.MaxRowSize)
				}
			}
		}
	case "CONCAT_WS":
		if len(args) >= 2 && !args[0].IsNull {
			sepLen := int64(len(valToString(args[0])))
			var total int64
			var nonNull int64
			for _, a := range args[1:] {
				if !a.IsNull {
					if nonNull > 0 {
						total += sepLen
					}
					total += int64(len(valToString(a)))
					nonNull++
					if total > int64(storage.MaxRowSize) {
						return storage.NullValue(storage.TypeVarChar), fmt.Errorf("CONCAT_WS result exceeds maximum row size %d", storage.MaxRowSize)
					}
				}
			}
		}
	case "QUOTENAME", "QUOTE_IDENT", "QUOTE_LITERAL":
		if len(args) >= 1 && !args[0].IsNull {
			str := valToString(args[0])
			if int64(len(str)) > int64(storage.MaxRowSize) {
				return storage.NullValue(storage.TypeVarChar), fmt.Errorf("%s result exceeds maximum row size %d", upper, storage.MaxRowSize)
			}
			// Worst-case doubling of closeChar plus 2 outer quote chars
			if int64(len(str))*2+2 > int64(storage.MaxRowSize) {
				// Exact check using default/explicit quote char
				q := "]"
				switch upper {
				case "QUOTE_IDENT":
					q = "\""
				case "QUOTE_LITERAL":
					q = "'"
				}
				if len(args) >= 2 && !args[1].IsNull {
					if qs := valToString(args[1]); len(qs) > 0 {
						q = string([]rune(qs)[0])
						switch q {
						case "[":
							q = "]"
						case "(":
							q = ")"
						case "{":
							q = "}"
						case "<":
							q = ">"
						}
					}
				}
				outLen := int64(len(str)) + int64(strings.Count(str, q))*int64(len(q)) + 2
				if outLen > int64(storage.MaxRowSize) {
					return storage.NullValue(storage.TypeVarChar), fmt.Errorf("%s result exceeds maximum row size %d", upper, storage.MaxRowSize)
				}
			}
		}
	case "STRING_ESCAPE":
		if len(args) >= 1 && !args[0].IsNull {
			str := valToString(args[0])
			var est int64
			for _, r := range str {
				switch r {
				case '\\', '"', '\b', '\f', '\n', '\r', '\t':
					est += 2
				default:
					if r < 0x20 {
						est += 6
					} else {
						est += int64(len(string(r)))
					}
				}
				if est > int64(storage.MaxRowSize) {
					return storage.NullValue(storage.TypeVarChar), fmt.Errorf("STRING_ESCAPE result exceeds maximum row size %d", storage.MaxRowSize)
				}
			}
		}
	case "ENCODE":
		if len(args) >= 2 && !args[0].IsNull && !args[1].IsNull {
			var rawLen int64
			if args[0].Type == storage.TypeBinary {
				rawLen = int64(len(args[0].Bytes()))
			} else {
				rawLen = int64(len(valToString(args[0])))
			}
			fmtType := strings.ToLower(strings.TrimSpace(valToString(args[1])))
			if fmtType == "hex" && rawLen*2 > int64(storage.MaxRowSize) {
				return storage.NullValue(storage.TypeVarChar), fmt.Errorf("ENCODE(hex) result exceeds maximum row size %d", storage.MaxRowSize)
			}
			if fmtType == "base64" && ((rawLen+2)/3)*4 > int64(storage.MaxRowSize) {
				return storage.NullValue(storage.TypeVarChar), fmt.Errorf("ENCODE(base64) result exceeds maximum row size %d", storage.MaxRowSize)
			}
		}
	case "HEX":
		if len(args) >= 1 && !args[0].IsNull && args[0].Type != storage.TypeInt {
			if int64(len(valToString(args[0])))*2 > int64(storage.MaxRowSize) {
				return storage.NullValue(storage.TypeVarChar), fmt.Errorf("HEX result exceeds maximum row size %d", storage.MaxRowSize)
			}
		}
	case "FN_VARBINTOHEXSTR":
		if len(args) >= 1 && !args[0].IsNull {
			var rawLen int64
			if args[0].Type == storage.TypeBinary {
				rawLen = int64(len(args[0].Bytes()))
			} else {
				rawLen = int64(len(valToString(args[0])))
			}
			if 2+rawLen*2 > int64(storage.MaxRowSize) {
				return storage.NullValue(storage.TypeVarChar), fmt.Errorf("FN_VARBINTOHEXSTR result exceeds maximum row size %d", storage.MaxRowSize)
			}
		}
	case "STUFF":
		if len(args) >= 4 && !args[0].IsNull && !args[3].IsNull {
			if int64(len(valToString(args[0])))+int64(len(valToString(args[3]))) > int64(storage.MaxRowSize) {
				return storage.NullValue(storage.TypeVarChar), fmt.Errorf("STUFF result exceeds maximum row size %d", storage.MaxRowSize)
			}
		}
	case "TRANSLATE":
		if len(args) >= 3 && !args[0].IsNull && !args[1].IsNull && !args[2].IsNull {
			if len([]rune(valToString(args[1]))) != len([]rune(valToString(args[2]))) {
				return storage.NullValue(storage.TypeVarChar), fmt.Errorf("Msg 9828, Level 16, State 1: The second and third arguments of the TRANSLATE built-in function must contain an equal number of characters.") //nolint:staticcheck // SQL Server canonical Msg format
			}
		}
	case "AWK", "SPLIT_PART":
		if len(args) >= 2 && !args[0].IsNull {
			const maxSplitElements = 100000
			text := valToString(args[0])
			delim := ""
			if len(args) >= 3 && !args[1].IsNull {
				delim = valToString(args[1])
			}
			if delim != "" && delim != " " && strings.Count(text, delim) >= maxSplitElements {
				return storage.NullValue(storage.TypeVarChar), fmt.Errorf("%s split element count exceeds maximum %d", upper, maxSplitElements)
			}
		}
	}
	return evalStringBuiltin(upper, args), nil
}

const (
	maxFormatNumericWidth    = 1024
	maxFormatNumericDecimals = 128
)

func validateNumericFormatBounds(format string) error {
	f := strings.TrimSpace(format)
	upper := strings.ToUpper(f)
	switch {
	case strings.HasPrefix(upper, "N"), strings.HasPrefix(upper, "C"), strings.HasPrefix(upper, "P"):
		if len(upper) > 1 {
			if d, err := strconv.Atoi(upper[1:]); err == nil && d > maxFormatNumericDecimals {
				return fmt.Errorf("FORMAT numeric decimal precision %d exceeds maximum %d", d, maxFormatNumericDecimals)
			}
		}
	case strings.HasPrefix(upper, "D"):
		if len(upper) > 1 {
			if w, err := strconv.Atoi(upper[1:]); err == nil && (w > maxFormatNumericWidth || w < -maxFormatNumericWidth) {
				return fmt.Errorf("FORMAT numeric width %d exceeds maximum %d", w, maxFormatNumericWidth)
			}
		}
	default:
		if len(f) > maxFormatNumericWidth && strings.Count(f, "0") == len(f) {
			return fmt.Errorf("FORMAT zero-padding width %d exceeds maximum %d", len(f), maxFormatNumericWidth)
		}
	}
	return nil
}

func equalFoldRunes(a, b []rune) bool {
	if len(a) != len(b) {
		return false
	}
	for i, ra := range a {
		rb := b[i]
		if ra == rb {
			continue
		}
		if unicode.ToLower(ra) != unicode.ToLower(rb) {
			return false
		}
	}
	return true
}

func evalStringBuiltin(upper string, args []storage.Value) storage.Value {
	switch upper {
	// 2. String Functions
	// ----------------------------------------------------
	case "CONCAT":
		var b strings.Builder
		for _, a := range args {
			if !a.IsNull {
				b.WriteString(valToString(a))
			}
		}
		return storage.StringValue(b.String())

	case "CONCAT_WS":
		if len(args) < 2 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		sep := valToString(args[0])
		var parts []string
		for _, a := range args[1:] {
			if !a.IsNull {
				parts = append(parts, valToString(a))
			}
		}
		return storage.StringValue(strings.Join(parts, sep))

	case "QUOTENAME", "QUOTE_IDENT", "QUOTE_LITERAL":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		str := valToString(args[0])
		quoteChar := "["
		if upper == "QUOTE_IDENT" {
			quoteChar = "\""
		} else if upper == "QUOTE_LITERAL" {
			quoteChar = "'"
		}
		if len(args) >= 2 && !args[1].IsNull {
			q := valToString(args[1])
			if len(q) > 0 {
				quoteChar = string([]rune(q)[0])
			}
		}
		var openChar, closeChar string
		switch quoteChar {
		case "[", "]":
			openChar, closeChar = "[", "]"
		case "'":
			openChar, closeChar = "'", "'"
		case "\"":
			openChar, closeChar = "\"", "\""
		case "(", ")":
			openChar, closeChar = "(", ")"
		case "{", "}":
			openChar, closeChar = "{", "}"
		case "<", ">":
			openChar, closeChar = "<", ">"
		default:
			return storage.NullValue(storage.TypeVarChar)
		}
		escaped := strings.ReplaceAll(str, closeChar, closeChar+closeChar)
		return storage.StringValue(openChar + escaped + closeChar)

	case "ASCII":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		str := valToString(args[0])
		if len(str) == 0 {
			return storage.NullValue(storage.TypeInt)
		}
		return storage.IntValue(int64(str[0]))

	case "CHAR", "CHR":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		code := int(args[0].IVal)
		if args[0].Type == storage.TypeFloat || args[0].Type == storage.TypeReal {
			code = int(args[0].FVal)
		}
		if code < 0 || code > 255 {
			return storage.NullValue(storage.TypeVarChar)
		}
		return storage.StringValue(string([]byte{byte(code)}))

	case "LEN":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		s := strings.TrimRight(valToString(args[0]), " ")
		return storage.IntValue(int64(len([]rune(s))))

	case "LENGTH", "CHAR_LENGTH", "CHARACTER_LENGTH":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		return storage.IntValue(int64(len([]rune(valToString(args[0])))))

	case "DATALENGTH":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		switch args[0].Type {
		case storage.TypeVarChar, storage.TypeJSON:
			return storage.IntValue(int64(len(args[0].SVal)))
		case storage.TypeBinary:
			return storage.IntValue(int64(len(args[0].BinVal)))
		case storage.TypeInt, storage.TypeFloat, storage.TypeReal, storage.TypeDateTime:
			return storage.IntValue(8)
		case storage.TypeDecimal, storage.TypeUUID:
			return storage.IntValue(16)
		case storage.TypeBool:
			return storage.IntValue(1)
		default:
			return storage.IntValue(int64(len(valToString(args[0]))))
		}

	case "UPPER":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		return storage.StringValue(strings.ToUpper(valToString(args[0])))

	case "LOWER":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		return storage.StringValue(strings.ToLower(valToString(args[0])))

	case "TRIM":
		if len(args) == 0 || args[0].IsNull || (len(args) >= 2 && args[1].IsNull) {
			return storage.NullValue(storage.TypeVarChar)
		}
		if len(args) == 1 {
			return storage.StringValue(strings.TrimSpace(valToString(args[0])))
		}
		// TRIM(cutset, target) or TRIM(target, cutset)
		arg0 := valToString(args[0])
		arg1 := valToString(args[1])
		// Check if first arg is cutset (e.g. TRIM('.,! ' FROM target))
		return storage.StringValue(strings.Trim(arg1, arg0))

	case "BTRIM":
		if len(args) == 0 || args[0].IsNull || (len(args) >= 2 && args[1].IsNull) {
			return storage.NullValue(storage.TypeVarChar)
		}
		if len(args) == 1 {
			return storage.StringValue(strings.TrimSpace(valToString(args[0])))
		}
		return storage.StringValue(strings.Trim(valToString(args[0]), valToString(args[1])))

	case "STR":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		num, ok := toFloatNum(args[0])
		if !ok {
			return storage.NullValue(storage.TypeVarChar)
		}
		length := 10
		if len(args) >= 2 {
			if args[1].IsNull {
				return storage.NullValue(storage.TypeVarChar)
			}
			l, okL := toIntNum(args[1])
			if !okL || l <= 0 || l > 8000 {
				return storage.NullValue(storage.TypeVarChar)
			}
			length = int(l)
		}
		decimals := 0
		if len(args) >= 3 {
			if args[2].IsNull {
				return storage.NullValue(storage.TypeVarChar)
			}
			d, okD := toIntNum(args[2])
			if !okD || d < 0 {
				return storage.NullValue(storage.TypeVarChar)
			}
			decimals = int(d)
			if decimals > 16 {
				decimals = 16
			}
		}
		formatted := strconv.FormatFloat(num, 'f', decimals, 64)
		if len(formatted) > length {
			intOnly := strconv.FormatFloat(num, 'f', 0, 64)
			if len(intOnly) > length {
				return storage.StringValue(strings.Repeat("*", length))
			}
			formatted = formatted[:length]
		}
		if len(formatted) < length {
			formatted = strings.Repeat(" ", length-len(formatted)) + formatted
		}
		return storage.StringValue(formatted)

	case "LTRIM":
		if len(args) == 0 || args[0].IsNull || (len(args) >= 2 && args[1].IsNull) {
			return storage.NullValue(storage.TypeVarChar)
		}
		if len(args) == 1 {
			return storage.StringValue(strings.TrimLeft(valToString(args[0]), " \t\r\n"))
		}
		return storage.StringValue(strings.TrimLeft(valToString(args[0]), valToString(args[1])))

	case "RTRIM":
		if len(args) == 0 || args[0].IsNull || (len(args) >= 2 && args[1].IsNull) {
			return storage.NullValue(storage.TypeVarChar)
		}
		if len(args) == 1 {
			return storage.StringValue(strings.TrimRight(valToString(args[0]), " \t\r\n"))
		}
		return storage.StringValue(strings.TrimRight(valToString(args[0]), valToString(args[1])))

	case "LEFT":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		runes := []rune(valToString(args[0]))
		iv, _ := toIntNum(args[1])
		n := int(iv)
		if n <= 0 {
			return storage.StringValue("")
		}
		if n > len(runes) {
			n = len(runes)
		}
		return storage.StringValue(string(runes[:n]))

	case "RIGHT":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		runes := []rune(valToString(args[0]))
		iv, _ := toIntNum(args[1])
		n := int(iv)
		if n <= 0 {
			return storage.StringValue("")
		}
		if n > len(runes) {
			n = len(runes)
		}
		return storage.StringValue(string(runes[len(runes)-n:]))

	case "SUBSTRING", "SUBSTR":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		if len(args) >= 3 && args[2].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		isBin := args[0].Type == storage.TypeBinary
		ivStart, _ := toIntNum(args[1])
		rawStart := int(ivStart) // 1-indexed
		if isBin {
			b := args[0].Bytes()
			if len(args) == 2 {
				if rawStart < 1 {
					cp := append([]byte(nil), b...)
					return storage.BinaryValue(cp)
				}
				start := rawStart - 1
				if start >= len(b) {
					return storage.BinaryValue(nil)
				}
				cp := append([]byte(nil), b[start:]...)
				return storage.BinaryValue(cp)
			}
			ivLen, _ := toIntNum(args[2])
			length := int(ivLen)
			if length <= 0 || rawStart+length-1 < 1 {
				return storage.BinaryValue(nil)
			}
			start := 0
			count := length
			if rawStart < 1 {
				start = 0
				count = rawStart + length - 1
			} else {
				start = rawStart - 1
			}
			if start >= len(b) {
				return storage.BinaryValue(nil)
			}
			end := start + count
			if end > len(b) {
				end = len(b)
			}
			cp := append([]byte(nil), b[start:end]...)
			return storage.BinaryValue(cp)
		}
		runes := []rune(valToString(args[0]))
		if len(args) == 2 {
			if rawStart < 1 {
				return storage.StringValue(string(runes))
			}
			start := rawStart - 1
			if start >= len(runes) {
				return storage.StringValue("")
			}
			return storage.StringValue(string(runes[start:]))
		}
		ivLen2, _ := toIntNum(args[2])
		length := int(ivLen2)
		if length <= 0 || rawStart+length-1 < 1 {
			return storage.StringValue("")
		}
		start := 0
		count := length
		if rawStart < 1 {
			start = 0
			count = rawStart + length - 1
		} else {
			start = rawStart - 1
		}
		if start >= len(runes) {
			return storage.StringValue("")
		}
		end := start + count
		if end > len(runes) {
			end = len(runes)
		}
		return storage.StringValue(string(runes[start:end]))

	case "REPLACE":
		if len(args) < 3 || args[0].IsNull || args[1].IsNull || args[2].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		str := valToString(args[0])
		oldSub := valToString(args[1])
		if oldSub == "" {
			return storage.StringValue(str)
		}
		newSub := valToString(args[2])
		return storage.StringValue(strings.ReplaceAll(str, oldSub, newSub))

	case "REVERSE":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		runes := []rune(valToString(args[0]))
		for i, j := 0, len(runes)-1; i < j; i, j = i+1, j-1 {
			runes[i], runes[j] = runes[j], runes[i]
		}
		return storage.StringValue(string(runes))

	case "CHARINDEX":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull || (len(args) >= 3 && args[2].IsNull) {
			return storage.NullValue(storage.TypeInt)
		}
		sub := valToString(args[0])
		target := valToString(args[1])
		start := 1
		if len(args) >= 3 && !args[2].IsNull {
			if args[2].IVal <= 0 {
				return storage.IntValue(0)
			}
			start = int(args[2].IVal)
		}
		runes := []rune(target)
		if start > len(runes) {
			return storage.IntValue(0)
		}
		subRunes := runes[start-1:]
		needleRunes := []rune(sub)
		if len(needleRunes) == 0 {
			return storage.IntValue(0)
		}
		for i := 0; i <= len(subRunes)-len(needleRunes); i++ {
			if equalFoldRunes(subRunes[i:i+len(needleRunes)], needleRunes) {
				return storage.IntValue(int64(start + i))
			}
		}
		return storage.IntValue(0)

	case "STUFF":
		if len(args) < 4 || args[0].IsNull || args[1].IsNull || args[2].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		runes := []rune(valToString(args[0]))
		start := int(args[1].IVal)
		if args[1].Type == storage.TypeFloat || args[1].Type == storage.TypeReal {
			start = int(args[1].FVal)
		}
		length := int(args[2].IVal)
		if args[2].Type == storage.TypeFloat || args[2].Type == storage.TypeReal {
			length = int(args[2].FVal)
		}
		replacement := ""
		if !args[3].IsNull {
			replacement = valToString(args[3])
		}

		if start < 1 || start > len(runes)+1 || length < 0 {
			return storage.NullValue(storage.TypeVarChar)
		}

		deleteStart := start - 1
		deleteEnd := deleteStart + length
		if deleteEnd > len(runes) {
			deleteEnd = len(runes)
		}

		var b strings.Builder
		b.WriteString(string(runes[:deleteStart]))
		b.WriteString(replacement)
		b.WriteString(string(runes[deleteEnd:]))
		return storage.StringValue(b.String())

	case "SPACE":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		if args[0].IVal < 0 {
			return storage.NullValue(storage.TypeVarChar)
		}
		if args[0].IVal == 0 {
			return storage.StringValue("")
		}
		n := int(args[0].IVal)
		if n > 8000 {
			n = 8000 // defensive upper bound
		}
		return storage.StringValue(strings.Repeat(" ", n))

	case "REPLICATE", "REPEAT":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			if len(args) > 0 && args[0].Type == storage.TypeBinary {
				return storage.NullValue(storage.TypeBinary)
			}
			return storage.NullValue(storage.TypeVarChar)
		}
		if args[1].IVal < 0 {
			if args[0].Type == storage.TypeBinary {
				return storage.NullValue(storage.TypeBinary)
			}
			return storage.NullValue(storage.TypeVarChar)
		}
		if args[1].IVal == 0 {
			if args[0].Type == storage.TypeBinary {
				return storage.BinaryValue([]byte{})
			}
			return storage.StringValue("")
		}
		n := int(args[1].IVal)
		if args[0].Type == storage.TypeBinary {
			raw := args[0].Bytes()
			if len(raw) == 0 {
				return storage.BinaryValue([]byte{})
			}
			// Guard total byte output against OOM and bytes.Repeat overflow ([RULE:BoundedBuffers]).
			if n > storage.MaxRowSize/len(raw) {
				return storage.NullValue(storage.TypeBinary)
			}
			return storage.BinaryValue(bytes.Repeat(raw, n))
		}
		str := valToString(args[0])
		if len(str) == 0 {
			return storage.StringValue("")
		}
		if n > storage.MaxRowSize/len(str) {
			return storage.NullValue(storage.TypeVarChar)
		}
		return storage.StringValue(strings.Repeat(str, n))

	case "GREP", "REGEXP_LIKE":
		// GREP(text, pattern) or REGEXP_LIKE(text, pattern): returns true if pattern matches text.
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.BoolValue(false)
		}
		text := valToString(args[0])
		pattern := valToString(args[1])
		if pattern == "" {
			return storage.BoolValue(true)
		}
		matched, err := sqlutil.MatchPOSIXRegex(pattern, text, false)
		if err != nil {
			return storage.BoolValue(false)
		}
		return storage.BoolValue(matched)

	case "AWK", "SPLIT_PART":
		// AWK(text, delimiter, field_index) or AWK(text, field_index):
		// 1-based indexing ($1, $2, ...). If delimiter is omitted or empty, splits on whitespace.
		if len(args) < 2 || args[0].IsNull {
			return storage.StringValue("")
		}
		text := valToString(args[0])
		var delim string
		var fieldIdx int

		if len(args) == 2 {
			// AWK(text, field_index) -> default whitespace delimiter
			delim = ""
			fieldIdx = int(args[1].IVal)
		} else {
			// AWK(text, delimiter, field_index)
			delim = valToString(args[1])
			fieldIdx = int(args[2].IVal)
		}

		if fieldIdx <= 0 {
			return storage.StringValue("")
		}

		var fields []string
		if delim == "" || delim == " " {
			fields = strings.Fields(text)
		} else {
			fields = strings.Split(text, delim)
		}

		if fieldIdx > len(fields) {
			return storage.StringValue("")
		}
		return storage.StringValue(fields[fieldIdx-1])

	case "PATINDEX":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		pattern := valToString(args[0])
		target := valToString(args[1])
		return storage.IntValue(ComputePatindex(pattern, target))

	case "UNICODE":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		s := valToString(args[0])
		if len(s) == 0 {
			return storage.NullValue(storage.TypeInt)
		}
		runes := []rune(s)
		return storage.IntValue(int64(runes[0]))

	case "NCHAR":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		code := args[0].IVal
		if args[0].Type == storage.TypeFloat || args[0].Type == storage.TypeReal {
			code = int64(args[0].FVal)
		}
		if code < 0 || code > unicode.MaxRune {
			return storage.NullValue(storage.TypeVarChar)
		}
		return storage.StringValue(string(rune(code)))

	case "SOUNDEX":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		return storage.StringValue(computeSoundex(valToString(args[0])))

	case "DIFFERENCE":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		s1 := computeSoundex(valToString(args[0]))
		s2 := computeSoundex(valToString(args[1]))
		score := 0
		for i := 0; i < 4 && i < len(s1) && i < len(s2); i++ {
			if s1[i] == s2[i] {
				score++
			}
		}
		return storage.IntValue(int64(score))

	case "TRANSLATE":
		if len(args) < 3 || args[0].IsNull || args[1].IsNull || args[2].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		input := valToString(args[0])
		fromChars := []rune(valToString(args[1]))
		toChars := []rune(valToString(args[2]))
		if len(fromChars) != len(toChars) {
			return storage.NullValue(storage.TypeVarChar)
		}
		mapping := make(map[rune]rune, len(fromChars))
		for i, r := range fromChars {
			mapping[r] = toChars[i]
		}
		var sb strings.Builder
		for _, r := range input {
			if tr, ok := mapping[r]; ok {
				sb.WriteRune(tr)
			} else {
				sb.WriteRune(r)
			}
		}
		return storage.StringValue(sb.String())

	case "FORMAT":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		fmtStr := valToString(args[1])
		if t, ok := parseDateValue(args[0]); ok {
			return storage.StringValue(formatDateCustom(t, fmtStr))
		}
		if num, ok := toFloatNum(args[0]); ok {
			return storage.StringValue(formatNumberCustom(num, fmtStr))
		}
		return storage.StringValue(valToString(args[0]))

	case "STRPOS", "INSTR":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		target := valToString(args[0])
		sub := valToString(args[1])
		if sub == "" {
			return storage.IntValue(1)
		}
		idx := strings.Index(target, sub)
		if idx == -1 {
			return storage.IntValue(0)
		}
		runeOffset := len([]rune(target[:idx]))
		return storage.IntValue(int64(runeOffset + 1))

	case "MD5":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		data := []byte(valToString(args[0]))
		h := md5.Sum(data)
		return storage.StringValue(hex.EncodeToString(h[:]))

	case "SHA256":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		data := []byte(valToString(args[0]))
		h := sha256.Sum256(data)
		return storage.StringValue(hex.EncodeToString(h[:]))

	case "ENCODE":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		var data []byte
		if args[0].Type == storage.TypeBinary {
			data = args[0].Bytes()
		} else {
			data = []byte(valToString(args[0]))
		}
		fmtType := strings.ToLower(strings.TrimSpace(valToString(args[1])))
		switch fmtType {
		case "hex":
			return storage.StringValue(hex.EncodeToString(data))
		case "base64":
			return storage.StringValue(base64.StdEncoding.EncodeToString(data))
		default:
			return storage.StringValue(string(data))
		}

	case "HEX":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		if args[0].Type == storage.TypeInt {
			return storage.StringValue(strings.ToUpper(strconv.FormatInt(args[0].IVal, 16)))
		}
		str := valToString(args[0])
		return storage.StringValue(strings.ToUpper(hex.EncodeToString([]byte(str))))

	case "FN_VARBINTOHEXSTR":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		var rawBytes []byte
		if args[0].Type == storage.TypeBinary {
			rawBytes = args[0].Bytes()
		} else {
			rawBytes = []byte(valToString(args[0]))
		}
		return storage.StringValue("0x" + hex.EncodeToString(rawBytes))

	case "FN_VARBINTOHEXSUBSTRING":
		if len(args) < 4 || args[1].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		setPrefix := args[0].IVal != 0 || (args[0].Type == storage.TypeBool && args[0].BVal)
		var rawBytes []byte
		if args[1].Type == storage.TypeBinary {
			rawBytes = args[1].Bytes()
		} else {
			rawBytes = []byte(valToString(args[1]))
		}
		hexStr := hex.EncodeToString(rawBytes)
		startOff := int(args[2].IVal)
		if startOff < 1 {
			startOff = 1
		}
		subLen := int(args[3].IVal)
		startIdx := startOff - 1
		var sub string
		if startIdx >= len(hexStr) {
			sub = ""
		} else if subLen <= 0 || startIdx+subLen > len(hexStr) {
			sub = hexStr[startIdx:]
		} else {
			sub = hexStr[startIdx : startIdx+subLen]
		}
		if setPrefix {
			return storage.StringValue("0x" + sub)
		}
		return storage.StringValue(sub)

	case "UNHEX":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		str := strings.TrimSpace(valToString(args[0]))
		b, err := hex.DecodeString(str)
		if err != nil {
			return storage.NullValue(storage.TypeVarChar)
		}
		return storage.StringValue(string(b))

	case "LPAD":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		str := valToString(args[0])
		targetLen := int(args[1].IVal)
		if args[1].Type == storage.TypeFloat || args[1].Type == storage.TypeReal {
			targetLen = int(args[1].FVal)
		}
		if targetLen <= 0 {
			return storage.StringValue("")
		}
		// Guard against unbounded padding allocations ([RULE:BoundedBuffers]).
		if targetLen > storage.MaxRowSize/4 {
			return storage.NullValue(storage.TypeVarChar)
		}
		pad := " "
		if len(args) >= 3 && !args[2].IsNull {
			pad = valToString(args[2])
			if pad == "" {
				pad = " "
			}
		}
		runes := []rune(str)
		if len(runes) >= targetLen {
			return storage.StringValue(string(runes[:targetLen]))
		}
		padRunes := []rune(pad)
		needed := targetLen - len(runes)
		var sb strings.Builder
		for i := 0; i < needed; i++ {
			sb.WriteRune(padRunes[i%len(padRunes)])
		}
		sb.WriteString(str)
		return storage.StringValue(sb.String())

	case "RPAD":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		str := valToString(args[0])
		targetLen := int(args[1].IVal)
		if args[1].Type == storage.TypeFloat || args[1].Type == storage.TypeReal {
			targetLen = int(args[1].FVal)
		}
		if targetLen <= 0 {
			return storage.StringValue("")
		}
		// Guard against unbounded padding allocations ([RULE:BoundedBuffers]).
		if targetLen > storage.MaxRowSize/4 {
			return storage.NullValue(storage.TypeVarChar)
		}
		pad := " "
		if len(args) >= 3 && !args[2].IsNull {
			pad = valToString(args[2])
			if pad == "" {
				pad = " "
			}
		}
		runes := []rune(str)
		if len(runes) >= targetLen {
			return storage.StringValue(string(runes[:targetLen]))
		}
		padRunes := []rune(pad)
		needed := targetLen - len(runes)
		var sb strings.Builder
		sb.WriteString(str)
		for i := 0; i < needed; i++ {
			sb.WriteRune(padRunes[i%len(padRunes)])
		}
		return storage.StringValue(sb.String())

	case "OCTET_LENGTH":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		if args[0].Type == storage.TypeBinary {
			return storage.IntValue(int64(len(args[0].Bytes())))
		}
		return storage.IntValue(int64(len([]byte(valToString(args[0])))))

	case "BIT_LENGTH":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		if args[0].Type == storage.TypeBinary {
			return storage.IntValue(int64(len(args[0].Bytes()) * 8))
		}
		return storage.IntValue(int64(len([]byte(valToString(args[0]))) * 8))

	case "INITCAP":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		s := valToString(args[0])
		var sb strings.Builder
		newWord := true
		for _, r := range s {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				if newWord {
					sb.WriteRune(unicode.ToUpper(r))
					newWord = false
				} else {
					sb.WriteRune(unicode.ToLower(r))
				}
			} else {
				sb.WriteRune(r)
				newWord = true
			}
		}
		return storage.StringValue(sb.String())

	case "TO_CHAR":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		fmtStr := valToString(args[1])
		// Normalize PostgreSQL TO_CHAR date/time format tokens to T-SQL/Go FORMAT tokens
		fmtNorm := strings.NewReplacer(
			"YYYY", "yyyy",
			"YY", "yy",
			"DD", "dd",
			"HH24", "HH",
			"HH12", "hh",
			"MI", "mm",
			"SS", "ss",
		).Replace(fmtStr)
		return EvalBuiltin("FORMAT", []storage.Value{args[0], storage.StringValue(fmtNorm)})

	case "PARSENAME":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		piece := args[1].IVal
		if piece < 1 || piece > 4 {
			return storage.NullValue(storage.TypeVarChar)
		}
		objStr := strings.TrimSpace(valToString(args[0]))
		parts := parseObjectPieces(objStr)
		if parts == nil {
			return storage.NullValue(storage.TypeVarChar)
		}
		idx := len(parts) - int(piece)
		if idx < 0 || idx >= len(parts) {
			return storage.NullValue(storage.TypeVarChar)
		}
		return storage.StringValue(parts[idx])

	case "STRING_ESCAPE":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		escapeType := "json"
		if len(args) >= 2 && !args[1].IsNull {
			escapeType = strings.ToLower(strings.TrimSpace(valToString(args[1])))
		}
		str := valToString(args[0])
		if escapeType != "json" {
			return storage.StringValue(str)
		}
		var b strings.Builder
		for _, r := range str {
			switch r {
			case '\\':
				b.WriteString(`\\`)
			case '"':
				b.WriteString(`\"`)
			case '\b':
				b.WriteString(`\b`)
			case '\f':
				b.WriteString(`\f`)
			case '\n':
				b.WriteString(`\n`)
			case '\r':
				b.WriteString(`\r`)
			case '\t':
				b.WriteString(`\t`)
			default:
				if r < 0x20 {
					b.WriteString(fmt.Sprintf(`\u%04x`, r))
				} else {
					b.WriteRune(r)
				}
			}
		}
		return storage.StringValue(b.String())

	case "COMPRESS":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeBinary)
		}
		var raw []byte
		if args[0].Type == storage.TypeBinary {
			raw = args[0].Bytes()
		} else {
			raw = []byte(valToString(args[0]))
		}
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		if _, err := zw.Write(raw); err != nil {
			return storage.NullValue(storage.TypeBinary)
		}
		if err := zw.Close(); err != nil {
			return storage.NullValue(storage.TypeBinary)
		}
		return storage.BinaryValue(buf.Bytes())

	case "DECOMPRESS":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeBinary)
		}
		var raw []byte
		if args[0].Type == storage.TypeBinary {
			raw = args[0].Bytes()
		} else if len(args[0].BinVal) > 0 {
			raw = []byte(args[0].BinVal)
		} else {
			s := args[0].SVal
			if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
				if b, err := storage.ParseBinaryBytes(s); err == nil {
					raw = b
				} else {
					raw = []byte(s)
				}
			} else {
				raw = []byte(s)
			}
		}
		if len(raw) == 0 {
			return storage.NullValue(storage.TypeBinary)
		}
		zr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return storage.NullValue(storage.TypeBinary)
		}
		defer func() { _ = zr.Close() }()
		// Bound decompression output to MaxRowSize to prevent gzip-bomb OOM ([RULE:BoundedBuffers]).
		decompressed, err := io.ReadAll(io.LimitReader(zr, int64(storage.MaxRowSize)+1))
		if err != nil || len(decompressed) > storage.MaxRowSize {
			return storage.NullValue(storage.TypeBinary)
		}
		return storage.BinaryValue(decompressed)

	case "FORMATMESSAGE":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		fmtStr := valToString(args[0])
		paramIdx := 1
		var sb strings.Builder
		for i := 0; i < len(fmtStr); i++ {
			if fmtStr[i] == '%' && i+1 < len(fmtStr) {
				spec := fmtStr[i+1]
				if spec == '%' {
					sb.WriteByte('%')
					i++
					continue
				}
				if paramIdx < len(args) {
					argVal := args[paramIdx]
					paramIdx++
					if argVal.IsNull {
						sb.WriteString("(null)")
					} else {
						sb.WriteString(valToString(argVal))
					}
					i++
					continue
				}
			}
			sb.WriteByte(fmtStr[i])
		}
		return storage.StringValue(sb.String())

	// ----------------------------------------------------
	default:
		return storage.NullValue(storage.TypeUnknown)
	}
}
