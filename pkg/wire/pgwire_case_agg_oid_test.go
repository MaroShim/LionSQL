package wire

import (
	"testing"

	"lionsql/pkg/storage"
)

func TestInferExprPgOID_CaseAndAgg(t *testing.T) {
	tbl := &storage.TableSchema{
		Name: "sp_pg_case_t",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "c2", Type: storage.TypeDecimal, Precision: 18, Scale: 4},
			{Name: "c3", Type: storage.TypeFloat},
		},
	}

	tests := []struct {
		expr string
		want int32
	}{
		{"CASE WHEN id % 2 = 0 THEN c2 ELSE NULL END", 1700},
		{"MAX(CASE WHEN id % 2 = 0 THEN c2 ELSE NULL END)", 1700},
		{"MIN(CASE WHEN id % 2 = 0 THEN c3 ELSE NULL END)", 701},
		{"SUM(CASE WHEN id % 2 = 0 THEN c2 ELSE 0 END)", 1700},
	}

	for _, tc := range tests {
		got := inferExprPgOID(tc.expr, tc.expr, tbl, nil, 0)
		if got != tc.want {
			t.Errorf("inferExprPgOID(%q) = %d, want %d", tc.expr, got, tc.want)
		}
	}
}

func TestResolveColumnOIDsWithTypes_Precedence(t *testing.T) {
	srv := &Server{}
	colNames := []string{"computed_dec", "computed_float", "computed_bool"}
	colTypes := []storage.DataType{storage.TypeDecimal, storage.TypeFloat, storage.TypeBool}

	oids := srv.resolveColumnOIDsWithTypes("SELECT 1", colNames, colTypes, nil, nil)
	want := []int32{1700, 701, 16}
	for i := range want {
		if oids[i] != want[i] {
			t.Fatalf("col %d (%s): got OID %d, want %d", i, colNames[i], oids[i], want[i])
		}
	}
}
