package storage

import (
	"context"
	"errors"
)

// ErrorCodeSpec maps a canonical storage or context sentinel error to both
// PostgreSQL SQLSTATE and Microsoft SQL Server (TDS) error metadata.
type ErrorCodeSpec struct {
	Target      error
	PGSQLState  string
	MSSQLNumber int32
	MSSQLState  byte
	MSSQLClass  byte
}

// ErrorCodeMappings is the single source of truth for sentinel error classification
// across PGWire and TDS wire protocols.
var ErrorCodeMappings = []ErrorCodeSpec{
	{Target: ErrKeyExists, PGSQLState: "23505", MSSQLNumber: 2627, MSSQLState: 1, MSSQLClass: 14},
	{Target: ErrUniqueViolation, PGSQLState: "23505", MSSQLNumber: 2601, MSSQLState: 1, MSSQLClass: 14},
	{Target: ErrForeignKeyViolation, PGSQLState: "23503", MSSQLNumber: 547, MSSQLState: 0, MSSQLClass: 16},
	{Target: ErrCheckViolation, PGSQLState: "23514", MSSQLNumber: 547, MSSQLState: 0, MSSQLClass: 16},
	{Target: ErrNotNullViolation, PGSQLState: "23502", MSSQLNumber: 515, MSSQLState: 2, MSSQLClass: 16},
	{Target: ErrTableNotFound, PGSQLState: "42P01", MSSQLNumber: 208, MSSQLState: 1, MSSQLClass: 16},
	{Target: ErrColumnNotFound, PGSQLState: "42703", MSSQLNumber: 207, MSSQLState: 1, MSSQLClass: 16},
	{Target: ErrTableExists, PGSQLState: "42P07", MSSQLNumber: 2714, MSSQLState: 6, MSSQLClass: 16},
	{Target: ErrIndexExists, PGSQLState: "42P07", MSSQLNumber: 1913, MSSQLState: 1, MSSQLClass: 16},
	{Target: ErrDependentObjectsExist, PGSQLState: "2BP01", MSSQLNumber: 3726, MSSQLState: 1, MSSQLClass: 16},
	{Target: ErrSerializationFailure, PGSQLState: "40001", MSSQLNumber: 1205, MSSQLState: 51, MSSQLClass: 13},
	{Target: ErrReadOnlyTransaction, PGSQLState: "25006", MSSQLNumber: 3906, MSSQLState: 1, MSSQLClass: 16},
	{Target: ErrReadOnlyReplica, PGSQLState: "25006", MSSQLNumber: 3906, MSSQLState: 1, MSSQLClass: 16},
	{Target: ErrDivisionByZero, PGSQLState: "22012", MSSQLNumber: 8134, MSSQLState: 1, MSSQLClass: 16},
	{Target: ErrTableFull, PGSQLState: "53200", MSSQLNumber: 1105, MSSQLState: 2, MSSQLClass: 17},
	{Target: ErrTooManyColumns, PGSQLState: "54011", MSSQLNumber: 1702, MSSQLState: 1, MSSQLClass: 16},
	{Target: ErrTooManyPartitions, PGSQLState: "54011", MSSQLNumber: 7719, MSSQLState: 1, MSSQLClass: 16},
	{Target: ErrTooManyIndexColumns, PGSQLState: "54011", MSSQLNumber: 1904, MSSQLState: 1, MSSQLClass: 16},
	{Target: ErrIdentifierTooLong, PGSQLState: "42622", MSSQLNumber: 103, MSSQLState: 4, MSSQLClass: 15},
	{Target: ErrIndexKeyTooLarge, PGSQLState: "54000", MSSQLNumber: 1946, MSSQLState: 1, MSSQLClass: 16},
	{Target: ErrTooManyIndexes, PGSQLState: "54000", MSSQLNumber: 1910, MSSQLState: 1, MSSQLClass: 16},
	{Target: ErrTooManySavepoints, PGSQLState: "54000", MSSQLNumber: 50000, MSSQLState: 1, MSSQLClass: 16},
	{Target: ErrSavepointNotFound, PGSQLState: "3B001", MSSQLNumber: 6401, MSSQLState: 1, MSSQLClass: 16},
	{Target: ErrDuplicateColumn, PGSQLState: "42701", MSSQLNumber: 2705, MSSQLState: 4, MSSQLClass: 16},
	{Target: ErrInvalidDataType, PGSQLState: "42704", MSSQLNumber: 245, MSSQLState: 1, MSSQLClass: 16},
	{Target: ErrInvalidJSON, PGSQLState: "22P02", MSSQLNumber: 13609, MSSQLState: 4, MSSQLClass: 16},
	{Target: context.DeadlineExceeded, PGSQLState: "57014", MSSQLNumber: 50000, MSSQLState: 1, MSSQLClass: 16},
	{Target: context.Canceled, PGSQLState: "57014", MSSQLNumber: 50000, MSSQLState: 1, MSSQLClass: 16},
}

// LookupErrorCode resolves err against ErrorCodeMappings using errors.Is.
func LookupErrorCode(err error) (ErrorCodeSpec, bool) {
	if err == nil {
		return ErrorCodeSpec{}, false
	}
	for _, entry := range ErrorCodeMappings {
		if errors.Is(err, entry.Target) {
			return entry, true
		}
	}
	return ErrorCodeSpec{}, false
}
