package storage

import (
	"errors"
	"fmt"
)

// Error classes (HEUR-ERR-SENTINEL-1).
//
// Callers must classify errors with errors.Is against these sentinels instead of
// matching substrings of err.Error() ([RULE:ExplicitError]). Producers keep their exact,
// client-visible message text (SQL Server / PostgreSQL oracle parity) and attach the
// class via ClassErrorf or NewClassSentinel.
var (
	// ErrArithmeticOverflow classifies arithmetic / range overflow (SQL Server Msg 8115, SQLSTATE 22003).
	ErrArithmeticOverflow = errors.New("arithmetic overflow")
	// ErrObjectAlreadyExists classifies duplicate object creation (tables, indexes, columns, procedures, ...).
	ErrObjectAlreadyExists = errors.New("object already exists")
)

// classifiedError carries a verbatim message plus an error class and an optional wrapped cause.
type classifiedError struct {
	msg   string
	class error
	cause error
}

func (e *classifiedError) Error() string { return e.msg }

// Unwrap exposes both the class sentinel and the wrapped cause (if any) to errors.Is / errors.As.
func (e *classifiedError) Unwrap() []error {
	if e.cause != nil {
		return []error{e.class, e.cause}
	}
	return []error{e.class}
}

// ClassErrorf formats an error exactly like fmt.Errorf (including %w wrapping) and tags it
// with class so that errors.Is(err, class) reports true. The rendered message is unchanged.
func ClassErrorf(class error, format string, args ...any) error {
	formatted := fmt.Errorf(format, args...)
	return &classifiedError{msg: formatted.Error(), class: class, cause: errors.Unwrap(formatted)}
}

// NewClassSentinel builds a package-level sentinel with message msg that also matches class.
// errors.Is(x, sentinel) keeps pointer identity semantics; errors.Is(sentinel, class) is true.
func NewClassSentinel(class error, msg string) error {
	return &classifiedError{msg: msg, class: class}
}

// IsArithmeticError reports whether err is a division-by-zero or arithmetic overflow error.
func IsArithmeticError(err error) bool {
	return errors.Is(err, ErrDivisionByZero) || errors.Is(err, ErrArithmeticOverflow)
}
