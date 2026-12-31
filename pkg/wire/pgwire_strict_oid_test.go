package wire

import (
	"testing"

	"lionsql/pkg/storage"
)

func TestInferExprPgOID_StrictTypesFixes(t *testing.T) {
	tbl := &storage.TableSchema{
		Name: "sp_pg_3_s",
		Columns: []storage.Column{
			{Name: "t1_id", Type: storage.TypeInt},
		},
	}
	cases := []struct {
		expr string
		want int32
	}{
		{"CAST(32767 AS SMALLINT)", 21},
		{"CAST(32767 AS INT2)", 21},
		{"CAST(3000000000 AS BIGINT)", 20},
		{"COALESCE(SUM(n), 0)", 20},
		{"(t1_id % 9)", 23},
		{"(t1_id + 6)", 23},
	}
	for _, tc := range cases {
		if got := inferExprPgOID(tc.expr, tc.expr, tbl, nil, 0); got != tc.want {
			t.Errorf("inferExprPgOID(%q) = %d, want %d", tc.expr, got, tc.want)
		}
	}
}
