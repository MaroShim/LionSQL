package wire

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"sync"

	"lionsql/pkg/storage"
)

// PostgreSQL Wire Protocol v3 backend message types
const (
	MsgAuth                 byte = 'R'
	MsgParameterStatus      byte = 'S'
	MsgReadyForQuery        byte = 'Z'
	MsgRowDescription       byte = 'T'
	MsgDataRow              byte = 'D'
	MsgCommandComplete      byte = 'C'
	MsgErrorResponse        byte = 'E'
	MsgParseComplete        byte = '1'
	MsgBindComplete         byte = '2'
	MsgCloseComplete        byte = '3'
	MsgNoData               byte = 'n'
	MsgEmptyQueryResponse   byte = 'I'
	MsgParameterDescription byte = 't'
	MsgCopyInResponse       byte = 'G'
	MsgCopyOutResponse      byte = 'H'
	MsgCopyData             byte = 'd'
	MsgCopyDone             byte = 'c'
	MsgCopyFail             byte = 'f'
	MsgBackendKeyData       byte = 'K'
	MsgSimpleQuery          byte = 'Q'
	MsgPortalSuspended      byte = 's'
)

// WritePortalSuspended sends PortalSuspended ('s') message when portal execution is suspended due to maxRows limit.
func WritePortalSuspended(w io.Writer) error {
	buf := []byte{MsgPortalSuspended, 0, 0, 0, 4}
	_, err := w.Write(buf)
	return err
}

// WriteBackendKeyData sends BackendKeyData ('K') with process ID and cancellation secret key.
func WriteBackendKeyData(w io.Writer, pid, secretKey uint32) error {
	buf := make([]byte, 13)
	buf[0] = MsgBackendKeyData
	binary.BigEndian.PutUint32(buf[1:5], 12)
	binary.BigEndian.PutUint32(buf[5:9], pid)
	binary.BigEndian.PutUint32(buf[9:13], secretKey)
	_, err := w.Write(buf)
	return err
}

// WriteParseComplete sends ParseComplete ('1') message.
func WriteParseComplete(w io.Writer) error {
	buf := []byte{MsgParseComplete, 0, 0, 0, 4}
	_, err := w.Write(buf)
	return err
}

// WriteBindComplete sends BindComplete ('2') message.
func WriteBindComplete(w io.Writer) error {
	buf := []byte{MsgBindComplete, 0, 0, 0, 4}
	_, err := w.Write(buf)
	return err
}

// WriteCloseComplete sends CloseComplete ('3') message.
func WriteCloseComplete(w io.Writer) error {
	buf := []byte{MsgCloseComplete, 0, 0, 0, 4}
	_, err := w.Write(buf)
	return err
}

// WriteNoData sends NoData ('n') message.
func WriteNoData(w io.Writer) error {
	buf := []byte{MsgNoData, 0, 0, 0, 4}
	_, err := w.Write(buf)
	return err
}

// WriteEmptyQueryResponse sends EmptyQueryResponse ('I') message for empty queries per PG wire spec.
func WriteEmptyQueryResponse(w io.Writer) error {
	buf := []byte{MsgEmptyQueryResponse, 0, 0, 0, 4}
	_, err := w.Write(buf)
	return err
}

// WriteParameterDescription sends ParameterDescription ('t') with parameter OIDs.
func WriteParameterDescription(w io.Writer, oids []int32) error {
	payloadLen := 4 + 2 + len(oids)*4
	buf := make([]byte, 1+payloadLen)
	buf[0] = MsgParameterDescription
	binary.BigEndian.PutUint32(buf[1:5], uint32(payloadLen))
	binary.BigEndian.PutUint16(buf[5:7], uint16(len(oids)))

	offset := 7
	for _, oid := range oids {
		binary.BigEndian.PutUint32(buf[offset:], uint32(oid))
		offset += 4
	}
	_, err := w.Write(buf)
	return err
}

// WriteAuthOK sends AuthenticationOk message.
func WriteAuthOK(w io.Writer) error {
	buf := make([]byte, 9)
	buf[0] = MsgAuth
	binary.BigEndian.PutUint32(buf[1:5], 8)
	binary.BigEndian.PutUint32(buf[5:9], 0) // Auth OK
	_, err := w.Write(buf)
	return err
}

// WriteAuthCleartextPassword sends AuthenticationCleartextPassword message (code 3).
func WriteAuthCleartextPassword(w io.Writer) error {
	buf := make([]byte, 9)
	buf[0] = MsgAuth
	binary.BigEndian.PutUint32(buf[1:5], 8)
	binary.BigEndian.PutUint32(buf[5:9], 3) // CleartextPassword
	_, err := w.Write(buf)
	return err
}

// WriteAuthMD5Password sends AuthenticationMD5Password message (code 5) with a 4-byte random salt.
func WriteAuthMD5Password(w io.Writer, salt [4]byte) error {
	buf := make([]byte, 13)
	buf[0] = MsgAuth
	binary.BigEndian.PutUint32(buf[1:5], 12)
	binary.BigEndian.PutUint32(buf[5:9], 5) // MD5Password
	copy(buf[9:13], salt[:])
	_, err := w.Write(buf)
	return err
}

// WriteParameterStatus sends a ParameterStatus key-value pair.
func WriteParameterStatus(w io.Writer, key, val string) error {
	payloadLen := 4 + len(key) + 1 + len(val) + 1
	buf := make([]byte, 1+payloadLen)
	buf[0] = MsgParameterStatus
	binary.BigEndian.PutUint32(buf[1:5], uint32(payloadLen))

	idx := 5
	copy(buf[idx:], key)
	idx += len(key)
	buf[idx] = 0
	idx++
	copy(buf[idx:], val)
	idx += len(val)
	buf[idx] = 0

	_, err := w.Write(buf)
	return err
}

// WriteReadyForQueryStatus sends ReadyForQuery message with explicit transaction status:
// 'I' = Idle (outside transaction)
// 'T' = In active transaction block
// 'E' = In failed transaction block
func WriteReadyForQueryStatus(w io.Writer, status byte) error {
	if status != 'I' && status != 'T' && status != 'E' {
		status = 'I'
	}
	buf := []byte{MsgReadyForQuery, 0, 0, 0, 5, status}
	_, err := w.Write(buf)
	return err
}

// WriteReadyForQuery sends ReadyForQuery status ('I' idle).
func WriteReadyForQuery(w io.Writer) error {
	return WriteReadyForQueryStatus(w, 'I')
}

// ColumnMeta holds metadata for a row column in RowDescription.
type ColumnMeta struct {
	Name     string
	DataType int32 // pg oid
	Format   int16 // 0 = text, 1 = binary
}

// WriteRowDescription sends RowDescription message.
func WriteRowDescription(w io.Writer, cols []ColumnMeta) error {
	payloadLen := 4 + 2
	for _, c := range cols {
		payloadLen += len(c.Name) + 1 + 4 + 2 + 4 + 2 + 4 + 2
	}

	buf := make([]byte, 1+payloadLen)
	buf[0] = MsgRowDescription
	binary.BigEndian.PutUint32(buf[1:5], uint32(payloadLen))
	binary.BigEndian.PutUint16(buf[5:7], uint16(len(cols)))

	offset := 7
	for _, c := range cols {
		copy(buf[offset:], c.Name)
		offset += len(c.Name)
		buf[offset] = 0
		offset++

		binary.BigEndian.PutUint32(buf[offset:], 0) // table oid
		offset += 4
		binary.BigEndian.PutUint16(buf[offset:], 0) // column attr
		offset += 2
		binary.BigEndian.PutUint32(buf[offset:], uint32(c.DataType)) // type oid
		offset += 4

		// Standard PostgreSQL typlen: fixed-size types have positive lengths,
		// variable-length types (varchar, text, json, bytea, numeric) MUST have -1 (0xFFFF).
		var typeSize int16 = -1
		switch c.DataType {
		case 16: // BOOL
			typeSize = 1
		case 21: // INT2
			typeSize = 2
		case 23: // INT4
			typeSize = 4
		case 20: // INT8
			typeSize = 8
		case 700: // FLOAT4
			typeSize = 4
		case 701: // FLOAT8
			typeSize = 8
		case 1082: // DATE
			typeSize = 4
		case 1083: // TIME
			typeSize = 8
		case 1114, 1184: // TIMESTAMP, TIMESTAMPTZ
			typeSize = 8
		case 2950: // UUID
			typeSize = 16
		default:
			typeSize = -1 // varlena (text, varchar, bytea, json, numeric)
		}
		binary.BigEndian.PutUint16(buf[offset:], uint16(typeSize)) // type size
		offset += 2
		binary.BigEndian.PutUint32(buf[offset:], 0xFFFFFFFF)       // type modifier (-1: no modifier)
		offset += 4
		binary.BigEndian.PutUint16(buf[offset:], uint16(c.Format)) // format (0 = text, 1 = binary)
		offset += 2
	}

	_, err := w.Write(buf)
	return err
}

// appendRowDescription appends a RowDescription ('T') message to dst slice.
func appendRowDescription(dst []byte, cols []ColumnMeta) []byte {
	payloadLen := 4 + 2
	for _, c := range cols {
		payloadLen += len(c.Name) + 1 + 18
	}

	start := len(dst)
	dst = append(dst, MsgRowDescription, 0, 0, 0, 0, 0, 0)
	binary.BigEndian.PutUint32(dst[start+1:start+5], uint32(payloadLen))
	binary.BigEndian.PutUint16(dst[start+5:start+7], uint16(len(cols)))

	for _, c := range cols {
		dst = append(dst, c.Name...)
		dst = append(dst, 0)

		colStart := len(dst)
		dst = append(dst, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)
		binary.BigEndian.PutUint32(dst[colStart+6:colStart+10], uint32(c.DataType))

		var typeSize int16 = -1
		switch c.DataType {
		case 16: // BOOL
			typeSize = 1
		case 21: // INT2
			typeSize = 2
		case 23: // INT4
			typeSize = 4
		case 20: // INT8
			typeSize = 8
		case 700: // FLOAT4
			typeSize = 4
		case 701: // FLOAT8
			typeSize = 8
		case 1082: // DATE
			typeSize = 4
		case 1083: // TIME
			typeSize = 8
		case 1114, 1184: // TIMESTAMP, TIMESTAMPTZ
			typeSize = 8
		case 2950: // UUID
			typeSize = 16
		default:
			typeSize = -1
		}
		tsStart := len(dst)
		dst = append(dst, 0, 0, 0xFF, 0xFF, 0xFF, 0xFF, 0, 0)
		binary.BigEndian.PutUint16(dst[tsStart:tsStart+2], uint16(typeSize))
		binary.BigEndian.PutUint16(dst[tsStart+6:tsStart+8], uint16(c.Format))
	}
	return dst
}

// appendCommandComplete appends a CommandComplete ('C') message to dst slice.
func appendCommandComplete(dst []byte, tag string) []byte {
	switch tag {
	case "SELECT 1":
		return append(dst, tagCompleteSelect1...)
	case "SELECT 0":
		return append(dst, tagCompleteSelect0...)
	case "EXEC":
		return append(dst, tagCompleteExec...)
	case "COMMIT":
		return append(dst, tagCompleteCommit...)
	case "BEGIN":
		return append(dst, tagCompleteBegin...)
	case "UPDATE 1":
		return append(dst, tagCompleteUpdate1...)
	case "INSERT 0 1":
		return append(dst, tagCompleteInsert1...)
	default:
		start := len(dst)
		payloadLen := 4 + len(tag) + 1
		dst = append(dst, MsgCommandComplete, 0, 0, 0, 0)
		binary.BigEndian.PutUint32(dst[start+1:start+5], uint32(payloadLen))
		dst = append(dst, tag...)
		dst = append(dst, 0)
		return dst
	}
}

// appendReadyForQuery appends a ReadyForQuery ('Z') message to dst slice.
func appendReadyForQuery(dst []byte, status byte) []byte {
	if status != 'I' && status != 'T' && status != 'E' {
		status = 'I'
	}
	return append(dst, MsgReadyForQuery, 0, 0, 0, 5, status)
}

var packetBufferPool = sync.Pool{
	New: func() any {
		b := make([]byte, 4096)
		return &b
	},
}

// WriteDataRow sends a single DataRow with string values, reusing pooled byte buffers.
func WriteDataRow(w io.Writer, values []string) error {
	payloadLen := 4 + 2
	for _, v := range values {
		payloadLen += 4 + len(v)
	}

	totalLen := 1 + payloadLen
	bp := packetBufferPool.Get().(*[]byte)
	var buf []byte
	if cap(*bp) >= totalLen {
		buf = (*bp)[:totalLen]
	} else {
		buf = make([]byte, totalLen)
	}

	buf[0] = MsgDataRow
	binary.BigEndian.PutUint32(buf[1:5], uint32(payloadLen))
	binary.BigEndian.PutUint16(buf[5:7], uint16(len(values)))

	offset := 7
	for _, v := range values {
		binary.BigEndian.PutUint32(buf[offset:], uint32(len(v)))
		offset += 4
		copy(buf[offset:], v)
		offset += len(v)
	}

	_, err := w.Write(buf)
	if cap(buf) <= 65536 {
		*bp = buf[:0]
		packetBufferPool.Put(bp)
	}
	return err
}

// WriteDataRowBytes sends a single DataRow with raw byte slices or nil (for NULL).
func WriteDataRowBytes(w io.Writer, values [][]byte) error {
	payloadLen := 4 + 2
	for _, v := range values {
		if v == nil {
			payloadLen += 4
		} else {
			payloadLen += 4 + len(v)
		}
	}

	totalLen := 1 + payloadLen
	bp := packetBufferPool.Get().(*[]byte)
	var buf []byte
	if cap(*bp) >= totalLen {
		buf = (*bp)[:totalLen]
	} else {
		buf = make([]byte, totalLen)
	}

	buf[0] = MsgDataRow
	binary.BigEndian.PutUint32(buf[1:5], uint32(payloadLen))
	binary.BigEndian.PutUint16(buf[5:7], uint16(len(values)))

	offset := 7
	for _, v := range values {
		if v == nil {
			binary.BigEndian.PutUint32(buf[offset:], 0xFFFFFFFF)
			offset += 4
		} else {
			binary.BigEndian.PutUint32(buf[offset:], uint32(len(v)))
			offset += 4
			copy(buf[offset:], v)
			offset += len(v)
		}
	}

	_, err := w.Write(buf)
	if cap(buf) <= 65536 {
		*bp = buf[:0]
		packetBufferPool.Put(bp)
	}
	return err
}

var (
	tagCompleteExec    = []byte{MsgCommandComplete, 0, 0, 0, 9, 'E', 'X', 'E', 'C', 0}
	tagCompleteCommit  = []byte{MsgCommandComplete, 0, 0, 0, 11, 'C', 'O', 'M', 'M', 'I', 'T', 0}
	tagCompleteBegin   = []byte{MsgCommandComplete, 0, 0, 0, 10, 'B', 'E', 'G', 'I', 'N', 0}
	tagCompleteSelect0 = []byte{MsgCommandComplete, 0, 0, 0, 13, 'S', 'E', 'L', 'E', 'C', 'T', ' ', '0', 0}
	tagCompleteSelect1 = []byte{MsgCommandComplete, 0, 0, 0, 13, 'S', 'E', 'L', 'E', 'C', 'T', ' ', '1', 0}
	tagCompleteUpdate1 = []byte{MsgCommandComplete, 0, 0, 0, 13, 'U', 'P', 'D', 'A', 'T', 'E', ' ', '1', 0}
	tagCompleteInsert1 = []byte{MsgCommandComplete, 0, 0, 0, 15, 'I', 'N', 'S', 'E', 'R', 'T', ' ', '0', ' ', '1', 0}
)

// WriteCommandComplete sends CommandComplete tag with zero allocations for common tags.
func WriteCommandComplete(w io.Writer, tag string) error {
	switch tag {
	case "EXEC":
		_, err := w.Write(tagCompleteExec)
		return err
	case "COMMIT":
		_, err := w.Write(tagCompleteCommit)
		return err
	case "BEGIN":
		_, err := w.Write(tagCompleteBegin)
		return err
	case "SELECT 0":
		_, err := w.Write(tagCompleteSelect0)
		return err
	case "SELECT 1":
		_, err := w.Write(tagCompleteSelect1)
		return err
	case "UPDATE 1":
		_, err := w.Write(tagCompleteUpdate1)
		return err
	case "INSERT 0 1":
		_, err := w.Write(tagCompleteInsert1)
		return err
	}

	payloadLen := 4 + len(tag) + 1
	var stackBuf [64]byte
	var buf []byte
	if 1+payloadLen <= len(stackBuf) {
		buf = stackBuf[:1+payloadLen]
	} else {
		buf = make([]byte, 1+payloadLen)
	}
	buf[0] = MsgCommandComplete
	binary.BigEndian.PutUint32(buf[1:5], uint32(payloadLen))
	copy(buf[5:], tag)
	buf[1+payloadLen-1] = 0
	_, err := w.Write(buf)
	return err
}

// WriteErrorWithCode sends an ErrorResponse with Severity ('S'), SQLSTATE Code ('C'), and Message ('M').
func WriteErrorWithCode(w io.Writer, message string, code string) error {
	if code == "" {
		code = "XX000" // internal_error
	}
	// S: Severity (ERROR\0) + C: Code (code\0) + M: Message (message\0) + null terminator
	payloadLen := 4 + 1 + 5 + 1 + 1 + len(code) + 1 + 1 + len(message) + 1 + 1
	buf := make([]byte, 1+payloadLen)
	buf[0] = MsgErrorResponse
	binary.BigEndian.PutUint32(buf[1:5], uint32(payloadLen))

	idx := 5
	buf[idx] = 'S'
	idx++
	copy(buf[idx:], "ERROR")
	idx += 5
	buf[idx] = 0
	idx++

	buf[idx] = 'C'
	idx++
	copy(buf[idx:], code)
	idx += len(code)
	buf[idx] = 0
	idx++

	buf[idx] = 'M'
	idx++
	copy(buf[idx:], message)
	idx += len(message)
	buf[idx] = 0
	idx++

	buf[idx] = 0 // terminating zero

	_, err := w.Write(buf)
	return err
}

// WriteError sends an ErrorResponse with automatic standard PostgreSQL SQLSTATE code.
var sentinelSQLStates = []struct {
	target error
	code   string
}{
	{storage.ErrSerializationFailure, "40001"},
	{storage.ErrCheckViolation, "23514"},
	{storage.ErrForeignKeyViolation, "23503"},
	{storage.ErrNotNullViolation, "23502"},
	{storage.ErrDivisionByZero, "22012"},
	{storage.ErrUniqueViolation, "23505"},
	{storage.ErrReadOnlyTransaction, "25006"},
	{storage.ErrReadOnlyReplica, "25006"},
	{storage.ErrTableFull, "53200"},
	{storage.ErrTooManyColumns, "54011"},
	{storage.ErrTooManyPartitions, "54011"},
	{storage.ErrTooManyIndexColumns, "54011"},
	{storage.ErrIdentifierTooLong, "42622"},
	{storage.ErrIndexKeyTooLarge, "54000"},
	{storage.ErrTooManyIndexes, "54000"},
	{storage.ErrTooManySavepoints, "54000"},
	{storage.ErrSavepointNotFound, "3B001"},
	{storage.ErrDuplicateColumn, "42701"},
	{storage.ErrInvalidDataType, "42704"},
	{storage.ErrInvalidJSON, "22P02"},
	{context.DeadlineExceeded, "57014"},
	{context.Canceled, "57014"},
}

func sqlstateFromErr(err error) (string, bool) {
	if err == nil {
		return "", false
	}
	for _, entry := range sentinelSQLStates {
		if errors.Is(err, entry.target) {
			return entry.code, true
		}
	}
	return "", false
}

// WriteErrorFromErr sends an ErrorResponse message using sentinel error classification first
// and falling back to string matching only for uncategorized errors.
func WriteErrorFromErr(w io.Writer, err error) error {
	if err == nil {
		return nil
	}
	if code, ok := sqlstateFromErr(err); ok {
		return WriteErrorWithCode(w, err.Error(), code)
	}
	return WriteError(w, err.Error())
}

func WriteError(w io.Writer, message string) error {
	code := "XX000"
	upper := strings.ToUpper(message)
	if strings.Contains(upper, "SERIALIZATION FAILURE") {
		code = "40001" // serialization_failure (retryable)
	} else if strings.Contains(upper, "CHECK CONSTRAINT VIOLATION") || strings.Contains(upper, "VIOLATES CHECK CONSTRAINT") {
		code = "23514" // check_violation
	} else if strings.Contains(upper, "FOREIGN KEY CONSTRAINT VIOLATION") || strings.Contains(upper, "VIOLATES FOREIGN KEY CONSTRAINT") {
		code = "23503" // foreign_key_violation
	} else if strings.Contains(upper, "NOT NULL CONSTRAINT VIOLATION") || strings.Contains(upper, "VIOLATES NOT-NULL CONSTRAINT") || strings.Contains(upper, "COLUMN DOES NOT ALLOW NULLS") {
		code = "23502" // not_null_violation
	} else if strings.Contains(upper, "DIVISION BY ZERO") || strings.Contains(upper, "DIVIDE BY ZERO") {
		code = "22012" // division_by_zero
	} else if strings.Contains(upper, "OUT OF RANGE") {
		code = "22008" // datetime_field_overflow
	} else if strings.Contains(upper, "INVALID INPUT SYNTAX") {
		code = "22007" // invalid_datetime_format
	} else if strings.Contains(upper, "IS AMBIGUOUS") {
		code = "42702" // ambiguous_column
	} else if strings.Contains(upper, "COLUMN") && (strings.Contains(upper, "DOES NOT EXIST") || strings.Contains(upper, "NOT FOUND")) {
		code = "42703" // undefined_column
	} else if strings.Contains(upper, "INDEX") && (strings.Contains(upper, "DOES NOT EXIST") || strings.Contains(upper, "NOT FOUND")) {
		code = "42704" // undefined_object (standard PostgreSQL error code for non-existent index)
	} else if strings.Contains(upper, "NOT FOUND") || strings.Contains(upper, "DOES NOT EXIST") {
		code = "42P01" // undefined_table / undefined_relation
	} else if strings.Contains(upper, "MUST APPEAR IN THE GROUP BY CLAUSE") || strings.Contains(upper, "ARE NOT ALLOWED IN") {
		code = "42803" // grouping_error
	} else if strings.Contains(upper, "SUBQUERY MUST RETURN ONLY ONE COLUMN") || strings.Contains(upper, "SUBQUERY HAS TOO MANY COLUMNS") || strings.Contains(upper, "SUBQUERY IN FROM MUST HAVE AN ALIAS") || strings.Contains(upper, "INSERT HAS MORE") || strings.Contains(upper, "COLUMN COUNT MISMATCH") {
		code = "42601" // syntax_error / subquery error
	} else if strings.Contains(upper, "SYNTAX") {
		code = "42601" // syntax_error
	} else if strings.Contains(upper, "PERMISSION DENIED") {
		code = "42501" // insufficient_privilege
	} else if strings.Contains(upper, "CURRENT TRANSACTION IS ABORTED") {
		code = "25P02" // in_failed_sql_transaction
	} else if strings.Contains(upper, "TIMEOUT") || strings.Contains(upper, "CANCEL") {
		code = "57014" // query_canceled
	} else if strings.Contains(upper, "DUPLICATE KEY") || strings.Contains(upper, "UNIQUE CONSTRAINT") || strings.Contains(upper, "PRIMARY KEY") || strings.Contains(upper, "KEY ALREADY EXISTS") {
		code = "23505" // unique_violation
	} else if strings.Contains(upper, "TABLE ALREADY EXISTS") || strings.Contains(upper, "INDEX ALREADY EXISTS") || (strings.Contains(upper, "RELATION") && strings.Contains(upper, "ALREADY EXISTS")) {
		code = "42P07" // duplicate_table
	} else if strings.Contains(upper, "DUPLICATE") || strings.Contains(upper, "UNIQUE") || strings.Contains(upper, "ALREADY EXISTS") {
		code = "23505" // unique_violation
	}
	return WriteErrorWithCode(w, message, code)
}

// WriteCopyInResponse sends CopyInResponse ('G') message.
func WriteCopyInResponse(w io.Writer, numCols int, format byte) error {
	payloadLen := 4 + 1 + 2 + numCols*2
	buf := make([]byte, 1+payloadLen)
	buf[0] = MsgCopyInResponse
	binary.BigEndian.PutUint32(buf[1:5], uint32(payloadLen))
	buf[5] = format
	binary.BigEndian.PutUint16(buf[6:8], uint16(numCols))
	offset := 8
	for i := 0; i < numCols; i++ {
		binary.BigEndian.PutUint16(buf[offset:offset+2], uint16(format))
		offset += 2
	}
	_, err := w.Write(buf)
	return err
}

// WriteCopyOutResponse sends CopyOutResponse ('H') message.
func WriteCopyOutResponse(w io.Writer, numCols int, format byte) error {
	payloadLen := 4 + 1 + 2 + numCols*2
	buf := make([]byte, 1+payloadLen)
	buf[0] = MsgCopyOutResponse
	binary.BigEndian.PutUint32(buf[1:5], uint32(payloadLen))
	buf[5] = format
	binary.BigEndian.PutUint16(buf[6:8], uint16(numCols))
	offset := 8
	for i := 0; i < numCols; i++ {
		binary.BigEndian.PutUint16(buf[offset:offset+2], uint16(format))
		offset += 2
	}
	_, err := w.Write(buf)
	return err
}

// WriteCopyData sends a CopyData ('d') chunk.
func WriteCopyData(w io.Writer, data []byte) error {
	payloadLen := 4 + len(data)
	buf := make([]byte, 1+payloadLen)
	buf[0] = MsgCopyData
	binary.BigEndian.PutUint32(buf[1:5], uint32(payloadLen))
	copy(buf[5:], data)
	_, err := w.Write(buf)
	return err
}

// WriteCopyDone sends a CopyDone ('c') message.
func WriteCopyDone(w io.Writer) error {
	buf := []byte{MsgCopyDone, 0, 0, 0, 4}
	_, err := w.Write(buf)
	return err
}
