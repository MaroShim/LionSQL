package proc

import (
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"hash/fnv"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

// SequenceHandlerFunc defines the callback for evaluating sequence operations (nextval, currval, lastval, setval).
type SequenceHandlerFunc func(sessID string, op string, seqName string, val int64, isCalled bool) (int64, error)

// RegclassHandlerFunc defines the callback for evaluating to_regclass.
type RegclassHandlerFunc func(sessID string, relName string) (string, bool)

// ViewDefHandlerFunc defines the callback for evaluating pg_get_viewdef.
type ViewDefHandlerFunc func(sessID string, viewNameOrOID string) (string, bool)

// SerialSeqHandlerFunc defines the callback for evaluating pg_get_serial_sequence.
type SerialSeqHandlerFunc func(sessID string, tableName string, colName string) (string, bool)

var (
	uuidv7Mu sync.Mutex
	lastV7Ms int64
	v7Seq    uint16

	globalSeqMu           sync.RWMutex
	globalSequenceHandler SequenceHandlerFunc

	globalRegclassMu      sync.RWMutex
	globalRegclassHandler RegclassHandlerFunc

	globalViewDefMu      sync.RWMutex
	globalViewDefHandler ViewDefHandlerFunc

	globalSerialSeqMu      sync.RWMutex
	globalSerialSeqHandler SerialSeqHandlerFunc
)

// RegisterGlobalSequenceHandler registers the engine's sequence handler callback.
func RegisterGlobalSequenceHandler(fn SequenceHandlerFunc) {
	globalSeqMu.Lock()
	globalSequenceHandler = fn
	globalSeqMu.Unlock()
}

func getGlobalSequenceHandler() SequenceHandlerFunc {
	globalSeqMu.RLock()
	fn := globalSequenceHandler
	globalSeqMu.RUnlock()
	return fn
}

// RegisterGlobalRegclassHandler registers the engine's to_regclass callback.
func RegisterGlobalRegclassHandler(fn RegclassHandlerFunc) {
	globalRegclassMu.Lock()
	globalRegclassHandler = fn
	globalRegclassMu.Unlock()
}

func getGlobalRegclassHandler() RegclassHandlerFunc {
	globalRegclassMu.RLock()
	fn := globalRegclassHandler
	globalRegclassMu.RUnlock()
	return fn
}

// RegisterGlobalViewDefHandler registers the engine's pg_get_viewdef callback.
func RegisterGlobalViewDefHandler(fn ViewDefHandlerFunc) {
	globalViewDefMu.Lock()
	globalViewDefHandler = fn
	globalViewDefMu.Unlock()
}

func getGlobalViewDefHandler() ViewDefHandlerFunc {
	globalViewDefMu.RLock()
	fn := globalViewDefHandler
	globalViewDefMu.RUnlock()
	return fn
}

// RegisterGlobalSerialSeqHandler registers the engine's pg_get_serial_sequence callback.
func RegisterGlobalSerialSeqHandler(fn SerialSeqHandlerFunc) {
	globalSerialSeqMu.Lock()
	globalSerialSeqHandler = fn
	globalSerialSeqMu.Unlock()
}

func getGlobalSerialSeqHandler() SerialSeqHandlerFunc {
	globalSerialSeqMu.RLock()
	fn := globalSerialSeqHandler
	globalSerialSeqMu.RUnlock()
	return fn
}

// GetCurrentDBTS returns the current database 8-byte rowversion/timestamp counter as a big-endian byte slice.
func GetCurrentDBTS() []byte {
	return storage.GetCurrentDBTS()
}

// AdvanceDBTS monotonically increments and returns the new global rowversion/timestamp counter.
func AdvanceDBTS() uint64 {
	return storage.AdvanceDBTS()
}

// NextRowVersion atomically increments the global rowversion counter and returns the new 8-byte big-endian binary.
func NextRowVersion() []byte {
	return storage.NextRowVersion()
}

// GenerateUUIDv7 generates an RFC 9562 Version 7 UUID string with 48-bit millisecond timestamp
// and sub-millisecond sequence counter to guarantee strict monotonic ordering for B+Tree primary keys.
func GenerateUUIDv7() string {
	return generateUUIDv7()
}

// GenerateUUIDv4 generates an RFC 4122 Version 4 random UUID string.
func GenerateUUIDv4() string {
	return generateUUIDv4()
}

func generateUUIDv4() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Sprintf("proc/builtins_sys: crypto/rand.Read failed: %v", err))
	}
	b[6] = (b[6] & 0x0f) | 0x40 // Version 4
	b[8] = (b[8] & 0x3f) | 0x80 // Variant 10
	return strings.ToUpper(fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]))
}

func generateUUIDv7() string {
	var b [16]byte
	nowMs := time.Now().UnixMilli()

	uuidv7Mu.Lock()
	if nowMs > lastV7Ms {
		lastV7Ms = nowMs
		// Seed 12-bit sequence randomly with headroom (0..0x7FF) to avoid early overflow
		var seed [2]byte
		if _, err := rand.Read(seed[:]); err != nil {
			uuidv7Mu.Unlock()
			panic(fmt.Sprintf("proc/builtins_sys: crypto/rand.Read failed: %v", err))
		}
		v7Seq = (uint16(seed[0]&0x07) << 8) | uint16(seed[1])
	} else {
		// Same millisecond or clock backwards: increment sequence counter for strict monotonicity
		v7Seq = (v7Seq + 1) & 0x0FFF
		if v7Seq == 0 {
			// Sequence counter rolled over within same millisecond; advance timestamp by 1ms
			lastV7Ms++
		}
		nowMs = lastV7Ms
	}
	seq := v7Seq
	uuidv7Mu.Unlock()

	// 48-bit timestamp (big-endian)
	b[0] = byte(nowMs >> 40)
	b[1] = byte(nowMs >> 32)
	b[2] = byte(nowMs >> 24)
	b[3] = byte(nowMs >> 16)
	b[4] = byte(nowMs >> 8)
	b[5] = byte(nowMs)

	// 4-bit version (0x7) + 12-bit sequence counter (rand_a)
	b[6] = 0x70 | byte((seq>>8)&0x0F)
	b[7] = byte(seq & 0xFF)

	// 62-bit rand_b: fill bytes 8..15 with cryptographically secure random bytes
	if _, err := rand.Read(b[8:]); err != nil {
		panic(fmt.Sprintf("proc/builtins_sys: crypto/rand.Read failed: %v", err))
	}
	// 2-bit variant (10xxxxxx)
	b[8] = (b[8] & 0x3F) | 0x80

	return strings.ToUpper(fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]))
}


func parseObjectPieces(s string) []string {
	var parts []string
	var current strings.Builder
	inBracket := false
	inQuote := false

	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch == '[' && !inQuote {
			inBracket = true
			continue
		} else if ch == ']' && inBracket {
			inBracket = false
			continue
		} else if ch == '"' && !inBracket {
			inQuote = !inQuote
			continue
		} else if ch == '.' && !inBracket && !inQuote {
			parts = append(parts, current.String())
			current.Reset()
			continue
		}
		current.WriteByte(ch)
	}
	parts = append(parts, current.String())

	if len(parts) > 4 {
		return nil
	}
	return parts
}



func isSysBuiltin(name string) bool {
	switch name {
	case "ISNULL", "COALESCE", "NULLIF", "IFNULL", "NVL", "ISNUMERIC", "IIF", "CHOOSE", "GREATEST", "LEAST",
		"NEWID", "NEWID7", "UUIDV7", "UUID_GENERATE_V7", "GEN_UUID_V7", "NEWSEQUENTIALID", "GEN_RANDOM_UUID", "SETVAL", "NEXTVAL", "CURRVAL", "LASTVAL", "TO_REGCLASS", "TO_REGPROC",
		"SCOPE_IDENTITY", "SERVERPROPERTY", "SESSIONPROPERTY", "CONNECTIONPROPERTY", "COLLATIONPROPERTY", "SESSION_CONTEXT",
		"ERROR_NUMBER", "ERROR_MESSAGE", "ERROR_LINE", "ERROR_SEVERITY", "ERROR_STATE", "ERROR_PROCEDURE", "@@ERROR",
		"XACT_STATE", "CONTEXT_INFO",
		"OBJECT_ID", "OBJECT_NAME", "COL_LENGTH", "COL_NAME", "SCHEMA_NAME", "SCHEMA_ID", "DB_NAME", "DB_ID", "APP_NAME", "IDENT_CURRENT", "IDENT_SEED", "IDENT_INCR",
		"DATABASEPROPERTYEX", "OBJECTPROPERTY", "COLUMNPROPERTY", "INDEXPROPERTY", "OBJECT_SCHEMA_NAME", "TYPE_ID", "TYPE_NAME", "PG_TYPEOF", "FORMAT_TYPE",
		"HOST_NAME", "HOST_ID", "CURRENT_USER", "USER_NAME", "SUSER_NAME", "SUSER_SNAME", "USER_ID", "SUSER_ID",
		"ORIGINAL_LOGIN", "SYSTEM_USER", "FILEPROPERTY", "FILEGROUPPROPERTY", "FULLTEXTSERVICEPROPERTY",
		"CURRENT_SCHEMA", "CURRENT_SCHEMAS", "CURRENT_DATABASE", "CURRENT_CATALOG", "CURRENT_SETTING", "SET_CONFIG",
		"IS_SRVROLEMEMBER", "IS_MEMBER", "HAS_PERMS_BY_NAME", "HAS_DBACCESS", "PERMISSIONS", "PWDENCRYPT", "PWDCOMPARE",
		"@@VERSION", "VERSION", "@@MICROSOFTVERSION", "@@SERVERNAME", "@@SPID", "SPID", "@@MAX_CONNECTIONS", "@@LANGUAGE",
		"@@MAX_PRECISION", "MAX_PRECISION",
		"@@TRANCOUNT", "TRANCOUNT", "@@LOCK_TIMEOUT", "LOCK_TIMEOUT", "@@OPTIONS", "OPTIONS", "@@NESTLEVEL", "NESTLEVEL",
		"@@FETCH_STATUS", "FETCH_STATUS", "@@CURSOR_ROWS", "CURSOR_ROWS",
		"@@DATEFIRST", "DATEFIRST", "@@DBTS", "DBTS",
		"@@CPU_BUSY", "@@IO_BUSY", "@@IDLE",
		"HASHBYTES", "CHECKSUM", "BINARY_CHECKSUM",
		"PG_TRY_ADVISORY_LOCK", "PG_TRY_ADVISORY_XACT_LOCK",
		"PG_ADVISORY_UNLOCK", "PG_ADVISORY_UNLOCK_ALL",
		"PG_ADVISORY_LOCK", "PG_ADVISORY_XACT_LOCK",
		"PG_GET_VIEWDEF", "PG_GET_SERIAL_SEQUENCE", "PG_TABLE_IS_VISIBLE", "PG_GET_USERBYID", "PG_GET_EXPR",
		"PG_DATABASE_SIZE", "PG_TABLE_SIZE", "PG_RELATION_SIZE", "PG_TOTAL_RELATION_SIZE":
		return true
	default:
		return false
	}
}

func evalSysBuiltinWithErrAndSession(upper string, args []storage.Value, sessID string) (storage.Value, error) {
	switch upper {
	case "TO_REGPROC":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar), nil
		}
		rawName := strings.TrimSpace(valToString(args[0]))
		if rawName != "" && IsBuiltinFunction(rawName) {
			return storage.StringValue(strings.ToLower(rawName)), nil
		}
		return storage.NullValue(storage.TypeVarChar), nil

	case "TO_REGCLASS":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar), nil
		}
		rawName := valToString(args[0])
		fn := getGlobalRegclassHandler()
		if fn == nil {
			return storage.NullValue(storage.TypeVarChar), nil
		}
		rel, ok := fn(sessID, rawName)
		if !ok || rel == "" {
			return storage.NullValue(storage.TypeVarChar), nil
		}
		return storage.StringValue(rel), nil

	case "PG_GET_EXPR":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar), nil
		}
		return storage.StringValue(valToString(args[0])), nil

	case "PG_DATABASE_SIZE":
		return storage.IntValue(8388608), nil

	case "PG_TABLE_SIZE", "PG_RELATION_SIZE", "PG_TOTAL_RELATION_SIZE":
		return storage.IntValue(16384), nil

	case "PG_TABLE_IS_VISIBLE":
		if len(args) == 0 || args[0].IsNull {
			return storage.BoolValue(false), nil
		}
		return storage.BoolValue(true), nil

	case "PG_GET_USERBYID":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar), nil
		}
		return storage.StringValue("postgres"), nil

	case "PG_GET_VIEWDEF":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar), nil
		}
		rawTarget := valToString(args[0])
		fn := getGlobalViewDefHandler()
		if fn == nil {
			return storage.NullValue(storage.TypeVarChar), nil
		}
		def, ok := fn(sessID, rawTarget)
		if !ok {
			return storage.NullValue(storage.TypeVarChar), nil
		}
		return storage.StringValue(def), nil

	case "PG_GET_SERIAL_SEQUENCE":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeVarChar), nil
		}
		fn := getGlobalSerialSeqHandler()
		if fn == nil {
			return storage.NullValue(storage.TypeVarChar), nil
		}
		seqName, ok := fn(sessID, valToString(args[0]), valToString(args[1]))
		if !ok {
			return storage.NullValue(storage.TypeVarChar), nil
		}
		return storage.StringValue(seqName), nil

	case "HASHBYTES":
		if len(args) >= 1 && !args[0].IsNull {
			algo := strings.ToUpper(strings.TrimSpace(valToString(args[0])))
			switch algo {
			case "MD5", "SHA", "SHA1", "SHA2_256", "SHA2_512":
			default:
				return storage.NullValue(storage.TypeVarChar), fmt.Errorf("Msg 8116, Level 16, State 1: The algorithm argument '%s' is invalid for function hashbytes.", algo)
			}
		}

	case "NEXTVAL":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeInt), fmt.Errorf("nextval: sequence name cannot be null")
		}
		seqName := sqlutil.NormalizeSequenceName(valToString(args[0]))
		fn := getGlobalSequenceHandler()
		if fn == nil {
			return storage.NullValue(storage.TypeInt), fmt.Errorf("sequence engine not initialized")
		}
		v, err := fn(sessID, "NEXTVAL", seqName, 0, true)
		if err != nil {
			return storage.NullValue(storage.TypeInt), err
		}
		return storage.IntValue(v), nil

	case "CURRVAL":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeInt), fmt.Errorf("currval: sequence name cannot be null")
		}
		seqName := sqlutil.NormalizeSequenceName(valToString(args[0]))
		fn := getGlobalSequenceHandler()
		if fn == nil {
			return storage.NullValue(storage.TypeInt), fmt.Errorf("sequence engine not initialized")
		}
		v, err := fn(sessID, "CURRVAL", seqName, 0, true)
		if err != nil {
			return storage.NullValue(storage.TypeInt), err
		}
		return storage.IntValue(v), nil

	case "LASTVAL":
		fn := getGlobalSequenceHandler()
		if fn == nil {
			return storage.NullValue(storage.TypeInt), fmt.Errorf("sequence engine not initialized")
		}
		v, err := fn(sessID, "LASTVAL", "", 0, true)
		if err != nil {
			return storage.NullValue(storage.TypeInt), err
		}
		return storage.IntValue(v), nil

	case "SETVAL":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeInt), fmt.Errorf("setval: invalid arguments")
		}
		seqName := sqlutil.NormalizeSequenceName(valToString(args[0]))
		val, ok := toIntNum(args[1])
		if !ok {
			return storage.NullValue(storage.TypeInt), fmt.Errorf("setval: value must be an integer")
		}
		isCalled := true
		if len(args) >= 3 && !args[2].IsNull {
			isCalled = isTruthyStorageValue(args[2])
		}
		fn := getGlobalSequenceHandler()
		if fn == nil {
			return storage.NullValue(storage.TypeInt), fmt.Errorf("sequence engine not initialized")
		}
		v, err := fn(sessID, "SETVAL", seqName, val, isCalled)
		if err != nil {
			return storage.NullValue(storage.TypeInt), err
		}
		return storage.IntValue(v), nil

	case "NULLIF":
		if len(args) >= 2 && !args[0].IsNull && !args[1].IsNull {
			if args[0].Type == storage.TypeVarChar && (args[1].Type == storage.TypeInt || args[1].Type == storage.TypeFloat || args[1].Type == storage.TypeDecimal) {
				if _, err := strconv.ParseFloat(strings.TrimSpace(args[0].SVal), 64); err != nil {
					return storage.NullValue(storage.TypeInt), fmt.Errorf("Msg 245, Level 16, State 1: Conversion failed when converting the varchar value %q to data type int.", args[0].SVal)
				}
			}
		}
	}
	return evalSysBuiltin(upper, args), nil
}

func evalSysBuiltinWithErr(upper string, args []storage.Value) (storage.Value, error) {
	return evalSysBuiltinWithErrAndSession(upper, args, "")
}

func evalSysBuiltin(upper string, args []storage.Value) storage.Value {
	switch upper {
	// 4. Conditional & Logical Functions
	// ----------------------------------------------------
	case "PG_TRY_ADVISORY_LOCK", "PG_TRY_ADVISORY_XACT_LOCK",
		"PG_ADVISORY_UNLOCK", "PG_ADVISORY_UNLOCK_ALL",
		"PG_ADVISORY_LOCK", "PG_ADVISORY_XACT_LOCK":
		return storage.BoolValue(true)

	case "XACT_STATE":
		return storage.IntValue(0)

	case "ISNULL":
		if len(args) < 2 {
			if len(args) == 1 {
				return args[0]
			}
			return storage.NullValue(storage.TypeUnknown)
		}
		if !args[0].IsNull {
			return args[0]
		}
		res := args[1]
		if !res.IsNull && args[0].Type != 0 && args[0].Type != storage.TypeUnknown && res.Type != args[0].Type {
			if castVal, err := EvalCast(res, args[0].Type, args[0].Precision, 0, 0, true); err == nil && !castVal.IsNull {
				res = castVal
			}
		}
		if !res.IsNull && args[0].Precision > 0 {
			if res.Type == storage.TypeVarChar {
				runes := []rune(res.SVal)
				if len(runes) > args[0].Precision {
					res.SVal = string(runes[:args[0].Precision])
				}
			}
		}
		return res

	case "COALESCE", "IFNULL", "NVL":
		for _, a := range args {
			if !a.IsNull {
				return a
			}
		}
		return storage.NullValue(storage.TypeUnknown)

	case "NULLIF":
		if len(args) < 2 {
			return storage.NullValue(storage.TypeUnknown)
		}
		if args[0].IsNull {
			return args[0]
		}
		if !args[1].IsNull {
			if args[0].Equal(args[1]) {
				return storage.NullValue(args[0].Type)
			}
			if (args[0].Type == storage.TypeDateTime || args[0].Type == storage.TypeDate) && args[1].Type == storage.TypeInt {
				target := time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, int(args[1].IVal))
				if args[0].TVal.UTC().Equal(target) {
					return storage.NullValue(args[0].Type)
				}
			} else if args[0].Type == storage.TypeInt && (args[1].Type == storage.TypeDateTime || args[1].Type == storage.TypeDate) {
				target := time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, int(args[0].IVal))
				if args[1].TVal.UTC().Equal(target) {
					return storage.NullValue(args[0].Type)
				}
			}
		}
		return args[0]

	case "ISNUMERIC":
		if len(args) == 0 || args[0].IsNull {
			return storage.IntValue(0)
		}
		switch args[0].Type {
		case storage.TypeInt, storage.TypeFloat, storage.TypeDecimal:
			return storage.IntValue(1)
		case storage.TypeVarChar:
			s := strings.TrimSpace(args[0].SVal)
			if s == "" || strings.EqualFold(s, "nan") || strings.EqualFold(s, "infinity") || strings.EqualFold(s, "+infinity") || strings.EqualFold(s, "-infinity") || strings.EqualFold(s, "inf") || strings.EqualFold(s, "+inf") || strings.EqualFold(s, "-inf") {
				return storage.IntValue(0)
			}
			if _, err := strconv.ParseFloat(s, 64); err == nil {
				return storage.IntValue(1)
			}
			return storage.IntValue(0)
		default:
			return storage.IntValue(0)
		}

	case "IIF":
		if len(args) < 3 {
			return storage.NullValue(storage.TypeUnknown)
		}
		cond := isTruthyStorageValue(args[0])
		if cond {
			return args[1]
		}
		return args[2]

	case "CHOOSE":
		if len(args) < 2 || args[0].IsNull {
			return storage.NullValue(storage.TypeUnknown)
		}
		idx := int(args[0].IVal)
		if idx >= 1 && idx < len(args) {
			return args[idx]
		}
		return storage.NullValue(storage.TypeUnknown)

	case "GREATEST":
		if len(args) == 0 {
			return storage.NullValue(storage.TypeUnknown)
		}
		var maxVal storage.Value
		hasVal := false
		for _, a := range args {
			if a.IsNull {
				continue
			}
			if !hasVal {
				maxVal = a
				hasVal = true
			} else if compareValues(a, maxVal) > 0 {
				maxVal = a
			}
		}
		if !hasVal {
			return storage.NullValue(storage.TypeUnknown)
		}
		return maxVal

	case "LEAST":
		if len(args) == 0 {
			return storage.NullValue(storage.TypeUnknown)
		}
		var minVal storage.Value
		hasVal := false
		for _, a := range args {
			if a.IsNull {
				continue
			}
			if !hasVal {
				minVal = a
				hasVal = true
			} else if compareValues(a, minVal) < 0 {
				minVal = a
			}
		}
		if !hasVal {
			return storage.NullValue(storage.TypeUnknown)
		}
		return minVal

	// ----------------------------------------------------

	// 6. System Functions & Metadata
	// ----------------------------------------------------
	case "NEWID":
		return storage.StringValue(generateUUIDv4())

	case "NEWID7", "UUIDV7", "UUID_GENERATE_V7", "GEN_UUID_V7", "NEWSEQUENTIALID":
		return storage.UUIDValue(generateUUIDv7())

	case "GEN_RANDOM_UUID":
		if len(args) > 0 && (args[0].IVal == 7 || args[0].SVal == "7") {
			return storage.UUIDValue(generateUUIDv7())
		}
		return storage.UUIDValue(generateUUIDv4())

	case "SETVAL", "NEXTVAL", "CURRVAL", "LASTVAL":
		if res, err := evalSysBuiltinWithErrAndSession(upper, args, ""); err == nil {
			return res
		}
		return storage.NullValue(storage.TypeInt)

	case "SERVERPROPERTY":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		prop := strings.ToUpper(strings.TrimSpace(valToString(args[0])))
		switch prop {
		case "PRODUCTVERSION":
			return storage.StringValue("15.0.2000.5")
		case "PRODUCTMAJORVERSION":
			return storage.StringValue("15")
		case "PRODUCTLEVEL":
			return storage.StringValue("RTM")
		case "EDITION":
			return storage.StringValue("Developer Edition (64-bit)")
		case "ENGINEEDITION":
			return storage.IntValue(3)
		case "DATABASEENGINETYPE":
			return storage.IntValue(1)
		case "EDITIONID":
			return storage.IntValue(-2117995310)
		case "INSTANCENAME":
			return storage.StringValue("MSSQLSERVER")
		case "MACHINENAME", "SERVERNAME":
			return storage.StringValue("MSSQLSERVER")
		case "COLLATION":
			return storage.StringValue("SQL_Latin1_General_CP1_CI_AS")
		case "COLLATIONID":
			return storage.IntValue(8732)
		case "ISCLUSTERED", "ISHADRENABLED", "ISINTEGRATEDSECURITYONLY":
			return storage.IntValue(0)
		default:
			return storage.NullValue(storage.TypeVarChar)
		}

	case "SESSIONPROPERTY":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		prop := strings.ToUpper(strings.Trim(strings.TrimSpace(valToString(args[0])), "'\""))
		switch prop {
		case "ANSI_NULLS", "ANSI_PADDING", "ANSI_WARNINGS", "ARITHABORT", "CONCAT_NULL_YIELDS_NULL", "QUOTED_IDENTIFIER":
			return storage.IntValue(1)
		case "NUMERIC_ROUNDABORT":
			return storage.IntValue(0)
		default:
			return storage.NullValue(storage.TypeInt)
		}

	case "CONTEXT_INFO":
		return storage.NullValue(storage.TypeBinary)

	case "SESSION_CONTEXT":
		return storage.NullValue(storage.TypeVarChar)

	case "COLLATIONPROPERTY":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		prop := strings.ToUpper(strings.Trim(strings.TrimSpace(valToString(args[1])), "'\""))
		switch prop {
		case "LCID":
			return storage.IntValue(1033)
		case "COMPARISONSTYLE":
			return storage.IntValue(196609)
		case "CODEPAGE":
			return storage.IntValue(1252)
		case "VERSION":
			return storage.IntValue(0)
		default:
			return storage.IntValue(0)
		}

	case "CONNECTIONPROPERTY":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		prop := strings.ToLower(strings.Trim(strings.TrimSpace(valToString(args[0])), "'\""))
		switch prop {
		case "net_transport":
			return storage.StringValue("TCP")
		case "protocol_type":
			return storage.StringValue("TSQL")
		case "auth_scheme":
			return storage.StringValue("SQL")
		case "local_net_address":
			return storage.StringValue("127.0.0.1")
		case "local_tcp_port":
			return storage.IntValue(1433)
		case "client_net_address":
			return storage.StringValue("127.0.0.1")
		default:
			return storage.StringValue("")
		}

	case "@@MICROSOFTVERSION":
		return storage.IntValue(251660240)

	// ----------------------------------------------------
	// 7. Error Handling & Execution Context (Group A)
	// ----------------------------------------------------
	case "ERROR_NUMBER", "@@ERROR":
		return storage.IntValue(0)

	case "ERROR_MESSAGE":
		return storage.StringValue("")

	case "ERROR_LINE":
		return storage.IntValue(0)

	case "ERROR_SEVERITY":
		return storage.IntValue(16)

	case "ERROR_STATE":
		return storage.IntValue(1)

	case "ERROR_PROCEDURE":
		return storage.NullValue(storage.TypeVarChar)

	// ----------------------------------------------------
	// 8. Metadata & Schema Introspection (Group D)
	// ----------------------------------------------------
	case "OBJECT_ID":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		objName := strings.TrimSpace(valToString(args[0]))
		if objName == "" {
			return storage.NullValue(storage.TypeInt)
		}
		clean := strings.ToLower(cleanBuiltinName(objName))
		if fn := getGlobalRegclassHandler(); fn != nil {
			lookup := clean
			if idx := strings.Index(lookup, ".."); idx != -1 {
				lookup = lookup[idx+2:]
			}
			if strings.HasPrefix(lookup, "##") {
				if _, ok := fn("", lookup); !ok {
					return storage.NullValue(storage.TypeInt)
				}
			}
		}
		id := int64(crc32.ChecksumIEEE([]byte(clean)))
		if id <= 0 {
			id = 1
		}
		return storage.IntValue(id)

	case "OBJECT_NAME":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		return storage.NullValue(storage.TypeVarChar)

	case "COL_LENGTH":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		return storage.IntValue(50)

	case "SCHEMA_NAME":
		schemaID := int64(1)
		if len(args) > 0 && !args[0].IsNull {
			schemaID = args[0].IVal
		}
		if schemaID == 1 {
			return storage.StringValue("dbo")
		}
		return storage.StringValue("dbo")

	case "SCHEMA_ID":
		sName := "dbo"
		if len(args) > 0 && !args[0].IsNull {
			sName = valToString(args[0])
		}
		if strings.EqualFold(cleanBuiltinName(sName), "dbo") {
			return storage.IntValue(1)
		}
		return storage.IntValue(1)

	case "DB_NAME", "CURRENT_DATABASE", "CURRENT_CATALOG":
		return storage.StringValue("LionSQL")

	case "CURRENT_SCHEMA":
		return storage.StringValue("public")

	case "PG_TYPEOF":
		if len(args) == 0 {
			return storage.StringValue("unknown")
		}
		return storage.StringValue(pgTypeOfValue(args[0]))

	case "FORMAT_TYPE":
		if len(args) < 2 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		return storage.StringValue(formatPgTypeOID(args[0], args[1]))

	case "CURRENT_SCHEMAS":
		return storage.StringValue("{public}")

	case "CURRENT_SETTING":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		setting := strings.ToLower(strings.Trim(strings.TrimSpace(valToString(args[0])), "'\""))
		switch setting {
		case "server_version":
			return storage.StringValue("15.0")
		case "server_version_num":
			return storage.StringValue("150000")
		case "max_identifier_length":
			return storage.StringValue("63")
		case "search_path":
			return storage.StringValue("public")
		case "standard_conforming_strings":
			return storage.StringValue("on")
		case "transaction_isolation":
			return storage.StringValue("read committed")
		default:
			return storage.StringValue("")
		}

	case "SET_CONFIG":
		if len(args) < 2 || args[1].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		newVal := valToString(args[1])
		return storage.StringValue(newVal)

	case "DB_ID":
		return storage.IntValue(1)

	case "APP_NAME":
		return storage.StringValue("LionSQL")

	case "IDENT_CURRENT", "IDENT_SEED", "IDENT_INCR":
		return storage.IntValue(1)

	case "COL_NAME":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		colID := args[1].IVal
		if colID == 1 {
			return storage.StringValue("id")
		}
		return storage.StringValue(fmt.Sprintf("col%d", colID))

	case "HOST_NAME":
		h, err := os.Hostname()
		if err != nil || h == "" {
			return storage.StringValue("localhost")
		}
		return storage.StringValue(h)

	case "HOST_ID":
		return storage.IntValue(int64(os.Getpid()))

	case "CURRENT_USER", "USER_NAME":
		return storage.StringValue("dbo")

	case "SUSER_NAME", "SUSER_SNAME":
		return storage.StringValue("sa")

	case "USER_ID":
		return storage.IntValue(1)

	case "SUSER_ID":
		return storage.IntValue(1)

	case "@@VERSION", "VERSION":
		return storage.StringValue("Microsoft SQL Server 2019 (RTM) - 15.0.2000.5 (X64) / LionSQL Embedded Engine")

	case "@@SERVERNAME":
		return storage.StringValue("MSSQLSERVER")

	case "@@SPID", "SPID":
		return storage.IntValue(51)

	case "@@MAX_CONNECTIONS":
		return storage.IntValue(32767)

	case "@@MAX_PRECISION", "MAX_PRECISION":
		return storage.IntValue(38)

	case "@@LANGUAGE":
		return storage.StringValue("us_english")

	case "@@TRANCOUNT", "TRANCOUNT":
		return storage.IntValue(0)

	case "@@FETCH_STATUS", "FETCH_STATUS":
		return storage.IntValue(-1)

	case "@@CURSOR_ROWS", "CURSOR_ROWS":
		return storage.IntValue(0)

	case "@@DATEFIRST", "DATEFIRST":
		return storage.IntValue(7)

	case "@@DBTS", "DBTS":
		return storage.BinaryValue(GetCurrentDBTS())

	case "@@LOCK_TIMEOUT", "LOCK_TIMEOUT":
		return storage.IntValue(-1)

	case "@@OPTIONS", "OPTIONS":
		return storage.IntValue(5496)

	case "@@NESTLEVEL", "NESTLEVEL":
		return storage.IntValue(0)

	case "@@CPU_BUSY":
		return storage.IntValue(100)

	case "@@IO_BUSY":
		return storage.IntValue(50)

	case "@@IDLE":
		return storage.IntValue(1000)

	case "DATABASEPROPERTYEX":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		prop := strings.ToUpper(strings.TrimSpace(valToString(args[1])))
		switch prop {
		case "STATUS":
			return storage.StringValue("ONLINE")
		case "COLLATION":
			return storage.StringValue("SQL_Latin1_General_CP1_CI_AS")
		case "COLLATIONID":
			return storage.IntValue(8732)
		case "COMPARISONSTYLE":
			return storage.IntValue(196609)
		case "EDITION":
			return storage.StringValue("Developer")
		case "RECOVERY":
			return storage.StringValue("SIMPLE")
		case "VERSION":
			return storage.IntValue(904)
		case "USERACCESS":
			return storage.StringValue("MULTI_USER")
		case "ISAUTOCLOSE", "ISAUTOSHRINK", "ISINMEMCAPABLE":
			return storage.IntValue(0)
		default:
			return storage.StringValue("")
		}

	case "OBJECTPROPERTY":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		prop := strings.ToUpper(strings.TrimSpace(valToString(args[1])))
		switch prop {
		case "ISTABLE", "ISUSERTABLE", "ISPROCEDURE", "ISVIEW", "ISTRIGGER", "ISQUOTEDIDON", "ISANSINULLSON":
			return storage.IntValue(1)
		case "ISMSSHIPPED", "ISREPLICATED":
			return storage.IntValue(0)
		default:
			return storage.IntValue(0)
		}

	case "COLUMNPROPERTY":
		if len(args) < 3 || args[0].IsNull || args[1].IsNull || args[2].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		colName := strings.ToLower(strings.TrimSpace(valToString(args[1])))
		prop := strings.ToUpper(strings.TrimSpace(valToString(args[2])))
		switch prop {
		case "ISIDENTITY":
			if colName == "id" {
				return storage.IntValue(1)
			}
			return storage.IntValue(0)
		case "ALLOWSNULL", "PRECISION", "SCALE":
			return storage.IntValue(1)
		default:
			return storage.IntValue(0)
		}

	case "INDEXPROPERTY":
		if len(args) < 3 || args[0].IsNull || args[1].IsNull || args[2].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		prop := strings.ToUpper(strings.TrimSpace(valToString(args[2])))
		switch prop {
		case "ISUNIQUE", "ISCLUSTERED":
			return storage.IntValue(1)
		default:
			return storage.IntValue(0)
		}

	case "OBJECT_SCHEMA_NAME":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		return storage.StringValue("dbo")

	case "TYPE_ID":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		tName := strings.ToLower(strings.TrimSpace(valToString(args[0])))
		switch tName {
		case "int":
			return storage.IntValue(56)
		case "bigint":
			return storage.IntValue(127)
		case "smallint":
			return storage.IntValue(52)
		case "tinyint":
			return storage.IntValue(48)
		case "varchar":
			return storage.IntValue(167)
		case "nvarchar":
			return storage.IntValue(231)
		case "datetime":
			return storage.IntValue(61)
		case "bit":
			return storage.IntValue(104)
		case "decimal", "numeric":
			return storage.IntValue(106)
		case "float":
			return storage.IntValue(62)
		case "uniqueidentifier":
			return storage.IntValue(36)
		default:
			return storage.NullValue(storage.TypeInt)
		}

	case "TYPE_NAME":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		tID := args[0].IVal
		switch tID {
		case 56:
			return storage.StringValue("int")
		case 127:
			return storage.StringValue("bigint")
		case 52:
			return storage.StringValue("smallint")
		case 48:
			return storage.StringValue("tinyint")
		case 167:
			return storage.StringValue("varchar")
		case 231:
			return storage.StringValue("nvarchar")
		case 61:
			return storage.StringValue("datetime")
		case 104:
			return storage.StringValue("bit")
		case 106:
			return storage.StringValue("decimal")
		case 62:
			return storage.StringValue("float")
		case 36:
			return storage.StringValue("uniqueidentifier")
		default:
			return storage.NullValue(storage.TypeVarChar)
		}

	case "IS_SRVROLEMEMBER":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		role := strings.ToLower(strings.TrimSpace(valToString(args[0])))
		if role == "sysadmin" || role == "serveradmin" || role == "setupadmin" || role == "securityadmin" {
			return storage.IntValue(1)
		}
		return storage.IntValue(0)

	case "IS_MEMBER":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		role := strings.ToLower(strings.TrimSpace(valToString(args[0])))
		if role == "db_owner" || role == "db_datareader" || role == "db_datawriter" {
			return storage.IntValue(1)
		}
		return storage.IntValue(0)

	case "HAS_PERMS_BY_NAME":
		return storage.IntValue(1)

	case "HAS_DBACCESS":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		// Return 1 (accessible) for all system and user databases in LionSQL
		return storage.IntValue(1)

	case "PERMISSIONS":
		return storage.IntValue(0x0FFFFFFF)

	case "ORIGINAL_LOGIN", "SYSTEM_USER":
		return storage.StringValue("sa")

	case "FILEPROPERTY", "FILEGROUPPROPERTY", "FULLTEXTSERVICEPROPERTY":
		return storage.IntValue(1)

	case "PWDENCRYPT":
		if len(args) == 0 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		pw := valToString(args[0])
		h := sha512.Sum512([]byte(pw))
		return storage.StringValue("0x0200" + strings.ToUpper(hex.EncodeToString(h[:])))

	case "PWDCOMPARE":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeInt)
		}
		pw := valToString(args[0])
		hashStr := strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(valToString(args[1]))), "0X")
		if strings.HasPrefix(hashStr, "0200") {
			h := sha512.Sum512([]byte(pw))
			expected := "0200" + strings.ToUpper(hex.EncodeToString(h[:]))
			if hashStr == expected {
				return storage.IntValue(1)
			}
			return storage.IntValue(0)
		}
		h256 := sha256.Sum256([]byte(pw))
		if strings.EqualFold(hashStr, hex.EncodeToString(h256[:])) {
			return storage.IntValue(1)
		}
		return storage.IntValue(0)

	// ----------------------------------------------------
	// 9. Cryptography & Checksum (Group E)
	// ----------------------------------------------------
	case "HASHBYTES":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.NullValue(storage.TypeVarChar)
		}
		algo := strings.ToUpper(strings.TrimSpace(valToString(args[0])))
		data := []byte(valToString(args[1]))
		var hashBytes []byte
		switch algo {
		case "MD5":
			h := md5.Sum(data)
			hashBytes = h[:]
		case "SHA", "SHA1":
			h := sha1.Sum(data)
			hashBytes = h[:]
		case "SHA2_256":
			h := sha256.Sum256(data)
			hashBytes = h[:]
		case "SHA2_512":
			h := sha512.Sum512(data)
			hashBytes = h[:]
		default:
			return storage.NullValue(storage.TypeVarChar)
		}
		return storage.StringValue("0x" + strings.ToUpper(hex.EncodeToString(hashBytes)))

	case "CHECKSUM":
		if len(args) == 0 {
			return storage.NullValue(storage.TypeInt)
		}
		h := fnv.New32a()
		for _, a := range args {
			if !a.IsNull {
				h.Write([]byte(valToString(a)))
			}
		}
		return storage.IntValue(int64(int32(h.Sum32())))

	case "BINARY_CHECKSUM":
		if len(args) == 0 {
			return storage.NullValue(storage.TypeInt)
		}
		var buf []byte
		for _, a := range args {
			if !a.IsNull {
				buf = append(buf, []byte(valToString(a))...)
			}
		}
		crc := crc32.ChecksumIEEE(buf)
		return storage.IntValue(int64(int32(crc)))

	default:
		return storage.NullValue(storage.TypeUnknown)
	}
}

func pgTypeOfValue(v storage.Value) string {
	switch v.Type {
	case storage.TypeUnknown:
		return "unknown"
	case storage.TypeInt:
		switch v.Precision {
		case 2:
			return "smallint"
		case 8:
			return "bigint"
		default:
			return "integer"
		}
	case storage.TypeFloat:
		return "double precision"
	case storage.TypeReal:
		return "real"
	case storage.TypeDecimal:
		return "numeric"
	case storage.TypeBool:
		return "boolean"
	case storage.TypeVarChar:
		return "text"
	case storage.TypeDate:
		return "date"
	case storage.TypeTime:
		return "time without time zone"
	case storage.TypeDateTime:
		return "timestamp without time zone"
	case storage.TypeUUID:
		return "uuid"
	case storage.TypeJSON:
		return "jsonb"
	case storage.TypeBinary:
		return "bytea"
	default:
		return "unknown"
	}
}

func parseStorageInt64(v storage.Value) int64 {
	if v.IsNull {
		return 0
	}
	n, _ := strconv.ParseInt(strings.TrimSpace(valToString(v)), 10, 64)
	return n
}

// formatPgTypeOID formats a PostgreSQL type OID and typemod into its canonical SQL type name.
func formatPgTypeOID(oidVal, typmodVal storage.Value) string {
	oidNum := parseStorageInt64(oidVal)
	typmod := int64(-1)
	if !typmodVal.IsNull {
		typmod = parseStorageInt64(typmodVal)
	}
	switch oidNum {
	case 16:
		return "boolean"
	case 17:
		return "bytea"
	case 20:
		return "bigint"
	case 21:
		return "smallint"
	case 23:
		return "integer"
	case 25:
		return "text"
	case 26:
		return "oid"
	case 114:
		return "json"
	case 700:
		return "real"
	case 701:
		return "double precision"
	case 1042:
		if typmod > 4 {
			return fmt.Sprintf("character(%d)", typmod-4)
		}
		return "character"
	case 1043:
		if typmod > 4 {
			return fmt.Sprintf("character varying(%d)", typmod-4)
		}
		return "character varying"
	case 1082:
		return "date"
	case 1083:
		return "time without time zone"
	case 1114:
		return "timestamp without time zone"
	case 1184:
		return "timestamp with time zone"
	case 1700:
		if typmod > 4 {
			prec := ((typmod - 4) >> 16) & 0xffff
			scale := (typmod - 4) & 0xffff
			return fmt.Sprintf("numeric(%d,%d)", prec, scale)
		}
		return "numeric"
	case 2950:
		return "uuid"
	case 3802:
		return "jsonb"
	case 1007:
		return "integer[]"
	case 1009:
		return "text[]"
	case 1015:
		return "character varying[]"
	case 1016:
		return "bigint[]"
	default:
		return fmt.Sprintf("unknown(%d)", oidNum)
	}
}
