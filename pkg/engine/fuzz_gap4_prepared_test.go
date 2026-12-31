package engine

import (
	"testing"
)

func TestFuzzGap4_PreparedStatementReuse_MixedTypes(t *testing.T) {
	coord := newCompactTestCoord(t)
	sess := "fuzz_gap4_prep"

	execFuzzMust(t, coord, sess, "CREATE TABLE p_reuse (id INT PRIMARY KEY, v BIGINT);")
	execFuzzMust(t, coord, sess, "INSERT INTO p_reuse VALUES (1, 10), (2, 3000000001), (3, NULL);")
	execFuzzMust(t, coord, sess, "PREPARE q_by_v AS SELECT id FROM p_reuse WHERE v = $1 ORDER BY id ASC;")

	cases := []struct {
		execSQL string
		wantIDs []int64
	}{
		{"EXECUTE q_by_v(NULL);", nil},
		{"EXECUTE q_by_v(10);", []int64{1}},
		{"EXECUTE q_by_v(3000000001);", []int64{2}},
		{"EXECUTE q_by_v(999);", nil},
		{"EXECUTE q_by_v(10);", []int64{1}},
	}
	for _, tc := range cases {
		r := execFuzzMust(t, coord, sess, tc.execSQL)
		if len(r.Rows) != len(tc.wantIDs) {
			t.Fatalf("%s: got %+v, want IDs %v", tc.execSQL, r.Rows, tc.wantIDs)
		}
		for i, want := range tc.wantIDs {
			if got := r.Rows[i]["id"]; got != want {
				t.Fatalf("%s row %d: got id=%v, want %d", tc.execSQL, i, got, want)
			}
		}
	}
}
