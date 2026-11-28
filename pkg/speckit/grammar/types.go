package grammar

import (
	"fmt"
	"math/rand"
	"strings"
)

// SQLType represents a SQL data type for fuzzing and generative testing.
type SQLType string

const (
	TypeInt      SQLType = "INT"
	TypeBigInt   SQLType = "BIGINT"
	TypeSmallInt SQLType = "SMALLINT"
	TypeTinyInt  SQLType = "TINYINT"
	TypeFloat    SQLType = "FLOAT"
	TypeDecimal  SQLType = "DECIMAL(10,2)"
	TypeVarChar    SQLType = "VARCHAR(50)"
	TypeVarCharMax SQLType = "VARCHAR(MAX)"
	TypeBit        SQLType = "BIT"
	TypeDateTime   SQLType = "DATETIME"
)

// AllSQLTypes lists all supported types for spec fuzzing.
var AllSQLTypes = []SQLType{
	TypeInt,
	TypeBigInt,
	TypeSmallInt,
	TypeTinyInt,
	TypeFloat,
	TypeDecimal,
	TypeVarChar,
	TypeVarCharMax,
	TypeBit,
	TypeDateTime,
}

// ColumnDef defines a column in a generated table.
type ColumnDef struct {
	Name     string
	Type     SQLType
	IsPK     bool
	Nullable bool
}

// TableSchema defines a generated table schema.
type TableSchema struct {
	Name    string
	Columns []ColumnDef
}

// PKColumn returns the primary key column.
func (t TableSchema) PKColumn() ColumnDef {
	for _, c := range t.Columns {
		if c.IsPK {
			return c
		}
	}
	return t.Columns[0]
}

// NonPKColumns returns all columns except primary key.
func (t TableSchema) NonPKColumns() []ColumnDef {
	var res []ColumnDef
	for _, c := range t.Columns {
		if !c.IsPK {
			res = append(res, c)
		}
	}
	return res
}

// GenerateTableSchema generates a randomized TableSchema.
func GenerateTableSchema(rng *rand.Rand, tableName string, numCols int) TableSchema {
	if numCols < 2 {
		numCols = 2
	}
	ts := TableSchema{
		Name: tableName,
		Columns: []ColumnDef{
			{Name: "id", Type: TypeInt, IsPK: true, Nullable: false},
		},
	}

	for i := 1; i < numCols; i++ {
		t := AllSQLTypes[rng.Intn(len(AllSQLTypes))]
		ts.Columns = append(ts.Columns, ColumnDef{
			Name:     fmt.Sprintf("c%d", i),
			Type:     t,
			IsPK:     false,
			Nullable: rng.Float64() < 0.7, // 70% nullable to stress 3VL
		})
	}
	return ts
}

// GenerateCreateTableDDL generates the CREATE TABLE DDL string.
func (t TableSchema) GenerateCreateTableDDL() string {
	var cols []string
	for _, c := range t.Columns {
		s := fmt.Sprintf("%s %s", c.Name, c.Type)
		if c.IsPK {
			s += " PRIMARY KEY"
		} else if !c.Nullable {
			s += " NOT NULL"
		}
		cols = append(cols, s)
	}
	return fmt.Sprintf("CREATE TABLE %s (%s);", t.Name, strings.Join(cols, ", "))
}

// SampleValues returns a slice of boundary and representative values for a given type.
func SampleValues(t SQLType, rng *rand.Rand, nullable bool) string {
	if nullable && rng.Float64() < 0.35 {
		return "NULL"
	}
	switch t {
	case TypeInt:
		vals := []string{
			"0", "1", "-1", "42", "100",
			"2147483647", "-2147483648", "2147483646", "-2147483647",
		}
		return vals[rng.Intn(len(vals))]
	case TypeBigInt:
		vals := []string{
			"0", "1", "-1", "1000000",
			"9223372036854775807", "-9223372036854775808",
			"9223372036854775806", "-9223372036854775807",
		}
		return vals[rng.Intn(len(vals))]
	case TypeSmallInt:
		vals := []string{"0", "1", "-1", "32767", "-32768", "255", "32766", "-32767"}
		return vals[rng.Intn(len(vals))]
	case TypeTinyInt:
		vals := []string{"0", "1", "42", "255", "128", "254"}
		return vals[rng.Intn(len(vals))]
	case TypeFloat:
		vals := []string{
			"0.0", "1.0", "-1.0", "3.14159", "0.00001", "-999.99",
			"1e-20", "-1e-20", "1e20", "-1e20", "-0.0",
		}
		return vals[rng.Intn(len(vals))]
	case TypeDecimal:
		vals := []string{
			"0.00", "1.00", "-1.00", "99.99", "0.01", "-0.01", "1234.56",
			"99999999.99", "-99999999.99", "0.10", "-0.10",
		}
		return vals[rng.Intn(len(vals))]
	case TypeVarChar:
		vals := []string{
			"''", "' '", "'a'", "'A'", "''''", "'''--'",
			"'-- comment'", "'/* block */'", "'SELECT * FROM t'",
			"'null'", "'NULL'", "'foo'", "'123'", "'hello world'",
			"'한글_UTF8_테스트_🚀'", "'O''Reilly'",
		}
		return vals[rng.Intn(len(vals))]
	case TypeVarCharMax:
		if rng.Float64() < 0.20 {
			// Large LOB crossing 8,060B boundary (8,200 bytes)
			return fmt.Sprintf("'%s'", strings.Repeat("A", 8200))
		} else if rng.Float64() < 0.40 {
			// Medium LOB (2,048 bytes)
			return fmt.Sprintf("'%s'", strings.Repeat("B", 2048))
		}
		return "'LOB_테스트_🚀'"
	case TypeBit:
		vals := []string{"0", "1"}
		return vals[rng.Intn(len(vals))]
	case TypeDateTime:
		vals := []string{
			"'2026-01-01 00:00:00'",
			"'2020-02-29 12:00:00'", // Leap year
			"'2024-02-29 23:59:59'", // Leap year 2024
			"'1900-01-01 00:00:00'",
			"'2030-12-31 23:59:59'",
			"'1753-01-01 00:00:00'", // SQL Server min datetime
			"'9999-12-31 23:59:59'", // SQL Server max datetime
		}
		return vals[rng.Intn(len(vals))]
	default:
		return "NULL"
	}
}

// MultiTableSchema defines a pair of relational tables for JOIN and subquery fuzzing.
type MultiTableSchema struct {
	Primary          TableSchema
	Secondary        TableSchema
	JoinColPrimary   string // Primary key column name on Primary table (e.g. "id")
	JoinColSecondary string // Foreign key column name on Secondary table (e.g. "t1_id")
}

// GenerateMultiTableSchema generates a relational pair of tables.
func GenerateMultiTableSchema(rng *rand.Rand, baseName string, numCols int) MultiTableSchema {
	t1 := GenerateTableSchema(rng, baseName+"_p", numCols)
	t2 := GenerateTableSchema(rng, baseName+"_s", numCols)

	// Ensure Secondary table has a foreign key column matching t1.id (INT)
	joinCol := "t1_id"
	replaced := false
	for i := range t2.Columns {
		if !t2.Columns[i].IsPK && t2.Columns[i].Type == TypeInt {
			t2.Columns[i].Name = joinCol
			t2.Columns[i].Nullable = rng.Float64() < 0.3
			replaced = true
			break
		}
	}
	if !replaced {
		t2.Columns = append(t2.Columns, ColumnDef{
			Name:     joinCol,
			Type:     TypeInt,
			Nullable: rng.Float64() < 0.3,
		})
	}

	return MultiTableSchema{
		Primary:          t1,
		Secondary:        t2,
		JoinColPrimary:   "id",
		JoinColSecondary: joinCol,
	}
}

// GenerateAllDDL returns CREATE TABLE DDLs for both tables.
func (m MultiTableSchema) GenerateAllDDL() []string {
	return []string{
		m.Primary.GenerateCreateTableDDL(),
		m.Secondary.GenerateCreateTableDDL(),
	}
}

// GenerateAllInsertDML generates batch INSERT statements for both tables with referential integrity.
func (m MultiTableSchema) GenerateAllInsertDML(rng *rand.Rand, numRows int) []string {
	var stmts []string
	stmts = append(stmts, m.Primary.GenerateInsertDML(rng, numRows)...)

	// Secondary table inserts: point t1_id to primary table IDs
	for i := 1; i <= numRows; i++ {
		var vals []string
		for _, col := range m.Secondary.Columns {
			if col.IsPK {
				vals = append(vals, fmt.Sprintf("%d", i))
			} else if col.Name == m.JoinColSecondary {
				if col.Nullable && rng.Float64() < 0.25 {
					vals = append(vals, "NULL")
				} else {
					// Reference a valid primary ID in [1, numRows]
					refID := rng.Intn(numRows) + 1
					vals = append(vals, fmt.Sprintf("%d", refID))
				}
			} else {
				vals = append(vals, SampleValues(col.Type, rng, col.Nullable))
			}
		}
		stmt := fmt.Sprintf("INSERT INTO %s VALUES (%s);", m.Secondary.Name, strings.Join(vals, ", "))
		stmts = append(stmts, stmt)
	}
	return stmts
}

// GenerateInsertDML generates batch INSERT statements for a table.
func (t TableSchema) GenerateInsertDML(rng *rand.Rand, numRows int) []string {
	var stmts []string
	for i := 1; i <= numRows; i++ {
		var vals []string
		for _, col := range t.Columns {
			if col.IsPK {
				vals = append(vals, fmt.Sprintf("%d", i))
			} else {
				vals = append(vals, SampleValues(col.Type, rng, col.Nullable))
			}
		}
		stmt := fmt.Sprintf("INSERT INTO %s VALUES (%s);", t.Name, strings.Join(vals, ", "))
		stmts = append(stmts, stmt)
	}
	return stmts
}
