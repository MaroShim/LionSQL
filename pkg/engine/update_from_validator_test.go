package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestUpdateFrom_CanonicalValidator_CompatAndFailClosed(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	if _, err := coord.ExecuteSQL(`
		CREATE TABLE upd_tgt (id INT PRIMARY KEY, val INT, tag VARCHAR(20));
		CREATE TABLE upd_src (id INT PRIMARY KEY, x INT, grp VARCHAR(20));
		INSERT INTO upd_tgt VALUES (1, 10, 'a'), (2, 20, 'b');
		INSERT INTO upd_src VALUES (1, 100, 'g1'), (2, 200, 'g1');
	`); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	// 1. Valid UPDATE ... FROM join & alias
	if _, err := coord.ExecuteSQL(`UPDATE upd_tgt SET val = s.x FROM upd_src s WHERE upd_tgt.id = s.id;`); err != nil {
		t.Fatalf("valid UPDATE ... FROM failed: %v", err)
	}

	// 2. Valid UPDATE ... FROM derived table with aggregate
	if _, err := coord.ExecuteSQL(`
		UPDATE upd_tgt
		SET val = sub.total
		FROM (SELECT id, SUM(x) AS total FROM upd_src GROUP BY id) sub
		WHERE upd_tgt.id = sub.id;
	`); err != nil {
		t.Fatalf("valid UPDATE ... FROM derived aggregate failed: %v", err)
	}

	// 3. Valid UPDATE ... FROM derived table with window function
	if _, err := coord.ExecuteSQL(`
		UPDATE upd_tgt
		SET val = sub.rn
		FROM (SELECT id, ROW_NUMBER() OVER (ORDER BY id) AS rn FROM upd_src) sub
		WHERE upd_tgt.id = sub.id;
	`); err != nil {
		t.Fatalf("valid UPDATE ... FROM derived window failed: %v", err)
	}

	// 4. Valid UPDATE ... FROM with scalar subquery aggregate in SET
	if _, err := coord.ExecuteSQL(`
		UPDATE upd_tgt
		SET val = (SELECT COUNT(*) FROM upd_src WHERE upd_src.id = upd_tgt.id)
		FROM upd_src s
		WHERE upd_tgt.id = s.id;
	`); err != nil {
		t.Fatalf("valid UPDATE ... FROM scalar subquery aggregate failed: %v", err)
	}

	// 5. Fail-Closed: top-level aggregate directly in UPDATE ... FROM SET
	if _, err := coord.ExecuteSQL(`UPDATE upd_tgt SET val = SUM(s.x) FROM upd_src s WHERE upd_tgt.id = s.id;`); err == nil {
		t.Fatal("expected error for top-level aggregate in UPDATE ... FROM SET")
	}

	// 6. Fail-Closed: top-level window function directly in UPDATE ... FROM SET
	if _, err := coord.ExecuteSQL(`UPDATE upd_tgt SET val = ROW_NUMBER() OVER (ORDER BY s.id) FROM upd_src s WHERE upd_tgt.id = s.id;`); err == nil {
		t.Fatal("expected error for top-level window function in UPDATE ... FROM SET")
	}

	// 7. Fail-Closed: non-existent SET LHS column even when 0 rows match
	if _, err := coord.ExecuteSQL(`UPDATE upd_tgt SET nonexistent = s.x FROM upd_src s WHERE 1 = 0;`); err == nil {
		t.Fatal("expected error for non-existent SET LHS column on 0-row UPDATE ... FROM")
	}

	// 8. Fail-Closed: non-existent FROM column in SET RHS
	if _, err := coord.ExecuteSQL(`UPDATE upd_tgt SET val = s.unknown_col FROM upd_src s WHERE upd_tgt.id = s.id;`); err == nil {
		t.Fatal("expected error for unknown column in SET RHS")
	}

	// 9. Fail-Closed: non-existent column in WHERE
	if _, err := coord.ExecuteSQL(`UPDATE upd_tgt SET val = s.x FROM upd_src s WHERE s.unknown_col = 1;`); err == nil {
		t.Fatal("expected error for unknown column in WHERE")
	}

	// 10. Fail-Closed: read-only system catalog view target
	if _, err := coord.ExecuteSQL(`UPDATE pg_class SET relname = 'hack' FROM upd_src s WHERE 1 = 0;`); err == nil {
		t.Fatal("expected error for UPDATE ... FROM targeting read-only system catalog")
	}
}
