package oracle

import (
	"fmt"
	"strings"

	"lionsql/pkg/engine"
	"lionsql/pkg/speckit/grammar"
)

// DiscrepancyType classifies the oracle that detected the divergence.
type DiscrepancyType string

const (
	DiscrepancyNoREC      DiscrepancyType = "NoREC"
	DiscrepancyDualEngine DiscrepancyType = "DualEngine"
	DiscrepancyErrorDiff  DiscrepancyType = "ErrorDifferential"
	DiscrepancyTLP        DiscrepancyType = "TLP"
	DiscrepancyPQS        DiscrepancyType = "PQS"
	DiscrepancyAlgebraic  DiscrepancyType = "Algebraic"
	DiscrepancyProtocol   DiscrepancyType = "ProtocolParity"
)

// Discrepancy represents a detected behavioral anomaly between expected and actual results.
type Discrepancy struct {
	Type            DiscrepancyType
	Table           grammar.TableSchema
	TableDDL        string
	InsertDMLs      []string
	Query           string
	EquivalentQuery string
	Partitions      []string // For TLP: [TrueSQL, FalseSQL, NullSQL]
	PivotID         int64    // For PQS
	Engine1         string   // For DualEngine: Name of engine 1 (e.g. "MemEngine")
	Engine2         string   // For DualEngine: Name of engine 2 (e.g. "WiredTiger")
	Engine1DDL      string   // For DualEngine: Asymmetric DDL executed on engine 1
	Engine2DDL      string   // For DualEngine: Asymmetric DDL executed on engine 2
	Expected        string
	Actual          string
	Details         string
}

func (d *Discrepancy) String() string {
	return fmt.Sprintf("[%s Discrepancy]\nQuery: %s\nEquivalent: %s\nExpected: %s\nActual: %s\nDetails: %s",
		d.Type, d.Query, d.EquivalentQuery, d.Expected, d.Actual, d.Details)
}

// GenerateReproSQL generates a self-contained SQL script to reproduce the discrepancy.
func (d *Discrepancy) GenerateReproSQL() string {
	var sb stringsBuilder
	sb.WriteString(fmt.Sprintf("-- [DISCREPANCY: %s]\n", d.Type))
	sb.WriteString(fmt.Sprintf("-- Details: %s\n\n", d.Details))
	sb.WriteString(d.TableDDL + "\n")
	if d.Engine1DDL != "" {
		sb.WriteString(fmt.Sprintf("-- Asymmetric Engine1 DDL:\n%s\n", d.Engine1DDL))
	}
	if d.Engine2DDL != "" {
		sb.WriteString(fmt.Sprintf("-- Asymmetric Engine2 DDL:\n%s\n", d.Engine2DDL))
	}
	for _, dml := range d.InsertDMLs {
		sb.WriteString(dml + "\n")
	}
	sb.WriteString("\n-- Primary Query:\n" + d.Query + "\n")
	if d.EquivalentQuery != "" {
		sb.WriteString("\n-- Equivalent Query:\n" + d.EquivalentQuery + "\n")
	}
	return sb.String()
}

type stringsBuilder struct {
	buf []byte
}

func (b *stringsBuilder) WriteString(s string) {
	b.buf = append(b.buf, s...)
}

func (b *stringsBuilder) String() string {
	return string(b.buf)
}

// IsDataDomainError returns true if the error is an expected data-domain runtime evaluation error
// (e.g. arithmetic overflow Msg 8115, division by zero Msg 8134, type conversion Msg 245).
// When generating adversarial expressions across extreme boundary values, data domain errors are
// expected and should be skipped rather than reported as logic discrepancies.
// However, system-level errors (syntax errors, panics, nil pointers, unexpected engine failures)
// return false and must be caught and reported by oracles.
func IsDataDomainError(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	if strings.Contains(s, "8115") || strings.Contains(s, "overflow") {
		return true
	}
	if strings.Contains(s, "8134") || strings.Contains(s, "divide by zero") || strings.Contains(s, "division by zero") {
		return true
	}
	if strings.Contains(s, "conversion failed") || strings.Contains(s, "245") || strings.Contains(s, "invalid datetime") || strings.Contains(s, "out of range") || strings.Contains(s, "42883") || strings.Contains(s, "cannot be matched") {
		return true
	}
	return false
}

// ExtractCount extracts an integer count from QueryResult safely.
func ExtractCount(res *engine.QueryResult) (int64, error) {
	if res == nil || len(res.Rows) == 0 {
		return 0, fmt.Errorf("empty result")
	}
	row := res.Rows[0]
	for _, v := range row {
		if v == nil {
			return 0, nil
		}
		switch val := v.(type) {
		case int64:
			return val, nil
		case int:
			return int64(val), nil
		case int32:
			return int64(val), nil
		case float64:
			return int64(val), nil
		default:
			var n int64
			if _, err := fmt.Sscanf(fmt.Sprintf("%v", v), "%d", &n); err == nil {
				return n, nil
			}
		}
	}
	return 0, fmt.Errorf("no numeric value in row: %+v", row)
}
