package engine

import (
	"strings"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage/memengine"
)

func TestDMLValidator_UpdateFrom_PropagatesParseErrors(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sess := "dml_val_sess"
	if _, err := coord.ExecuteSessionSQL(sess, `CREATE TABLE u_a (id INT PRIMARY KEY, v INT)`); err != nil {
		t.Fatalf("create u_a: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sess, `CREATE TABLE u_b (id INT PRIMARY KEY, v INT)`); err != nil {
		t.Fatalf("create u_b: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sess, `INSERT INTO u_a VALUES (1, 10)`); err != nil {
		t.Fatalf("insert u_a: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sess, `INSERT INTO u_b VALUES (1, 20)`); err != nil {
		t.Fatalf("insert u_b: %v", err)
	}

	cs := coord.GetSession(sess)

	// 1. Malformed SET RHS expression must fail in validateUpdateFromAST
	err := coord.validateUpdateFromAST(`UPDATE u_a SET v = 1 + * 2 FROM u_b WHERE u_a.id = u_b.id`, cs)
	if err == nil || !strings.Contains(err.Error(), "SET expression syntax error") {
		t.Fatalf("expected SET expression syntax error, got %v", err)
	}

	// 2. Malformed WHERE expression must fail in validateUpdateFromAST
	err = coord.validateUpdateFromAST(`UPDATE u_a SET v = u_b.v FROM u_b WHERE 1 + * 2`, cs)
	if err == nil || !strings.Contains(err.Error(), "WHERE syntax error") {
		t.Fatalf("expected WHERE syntax error, got %v", err)
	}

	// 3. Disallowed aggregate in SET must be rejected
	err = coord.validateUpdateFromAST(`UPDATE u_a SET v = SUM(u_b.v) FROM u_b WHERE u_a.id = u_b.id`, cs)
	if err == nil {
		t.Fatalf("expected aggregate in SET to be rejected")
	}

	// 4. Valid UPDATE FROM (including scalar subquery in SET) must pass
	if _, err := coord.ExecuteSessionSQL(sess, `UPDATE u_a SET v = u_b.v + 1 FROM u_b WHERE u_a.id = u_b.id`); err != nil {
		t.Fatalf("valid UPDATE FROM failed: %v", err)
	}
	if err := coord.validateUpdateFromAST(`UPDATE u_a SET v = (SELECT MAX(v) FROM u_b) FROM u_b WHERE u_a.id = u_b.id`, cs); err != nil {
		t.Fatalf("valid UPDATE FROM with scalar subquery failed: %v", err)
	}
}
