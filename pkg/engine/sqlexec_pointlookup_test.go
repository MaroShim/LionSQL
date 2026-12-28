package engine

import (
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestParsePointLookupCandidate(t *testing.T) {
	tests := []struct {
		name      string
		query     string
		wantTbl   string
		wantCol   string
		wantParam string
		wantLit   string
		wantProjs int
		isNil     bool
	}{
		{
			name:      "PG Prepared parameter $1",
			query:     "SELECT * FROM users WHERE id = $1;",
			wantTbl:   "users",
			wantCol:   "id",
			wantParam: "$1",
			wantProjs: 1,
		},
		{
			name:      "MSSQL/ODBC Parameter ?",
			query:     "SELECT id, name FROM accounts WHERE id = ?",
			wantTbl:   "accounts",
			wantCol:   "id",
			wantParam: "?",
			wantProjs: 2,
		},
		{
			name:      "Integer literal with table qualifier",
			query:     "SELECT u.id, u.name AS full_name FROM users u WHERE u.id = 10023",
			wantTbl:   "users",
			wantCol:   "id",
			wantLit:   "10023",
			wantProjs: 2,
		},
		{
			name:      "String literal with quotes",
			query:     "SELECT * FROM customers WHERE code = 'CUST-001'",
			wantTbl:   "customers",
			wantCol:   "code",
			wantLit:   "'CUST-001'",
			wantProjs: 1,
		},
		{
			name:      "Reversed equality (lit = col)",
			query:     "SELECT * FROM items WHERE 500 = item_id",
			wantTbl:   "items",
			wantCol:   "item_id",
			wantLit:   "500",
			wantProjs: 1,
		},
		{
			name:  "Disallowed JOIN",
			query: "SELECT u.id FROM users u JOIN orders o ON u.id = o.user_id WHERE u.id = 1",
			isNil: true,
		},
		{
			name:  "Disallowed ORDER BY",
			query: "SELECT * FROM users WHERE id = 1 ORDER BY id",
			isNil: true,
		},
		{
			name:  "Disallowed complex condition with AND",
			query: "SELECT * FROM users WHERE id = 1 AND active = 1",
			isNil: true,
		},
		{
			name:  "Disallowed aggregate projection",
			query: "SELECT COUNT(*) FROM users WHERE id = 1",
			isNil: true,
		},
		{
			name:      "Keywords inside string literal allowed",
			query:     "SELECT name FROM users WHERE code = 'FROM WHERE AND OR JOIN'",
			wantTbl:   "users",
			wantCol:   "code",
			wantLit:   "'FROM WHERE AND OR JOIN'",
			wantProjs: 1,
		},
		{
			name:      "Identifier containing keyword prefix allowed (order_id, is_active)",
			query:     "SELECT order_id, is_active FROM orders AS o WHERE o.order_id = $1",
			wantTbl:   "orders",
			wantCol:   "order_id",
			wantParam: "$1",
			wantProjs: 2,
		},
		{
			name:  "Disallowed GROUP BY",
			query: "SELECT id FROM users WHERE id = 1 GROUP BY id",
			isNil: true,
		},
		{
			name:  "Disallowed subquery in FROM",
			query: "SELECT id FROM (SELECT id FROM users) u WHERE id = 1",
			isNil: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cand := ParsePointLookupCandidate(tt.query)
			if tt.isNil {
				if cand != nil {
					t.Fatalf("expected nil candidate for query %q, got %+v", tt.query, cand)
				}
				return
			}
			if cand == nil {
				t.Fatalf("expected candidate for query %q, got nil", tt.query)
			}
			if cand.TableName != tt.wantTbl {
				t.Errorf("TableName: got %q, want %q", cand.TableName, tt.wantTbl)
			}
			if cand.PKColumn != tt.wantCol {
				t.Errorf("PKColumn: got %q, want %q", cand.PKColumn, tt.wantCol)
			}
			if cand.ParamMarker != tt.wantParam {
				t.Errorf("ParamMarker: got %q, want %q", cand.ParamMarker, tt.wantParam)
			}
			if cand.LiteralValue != tt.wantLit {
				t.Errorf("LiteralValue: got %q, want %q", cand.LiteralValue, tt.wantLit)
			}
			if len(cand.Projections) != tt.wantProjs {
				t.Errorf("Projections count: got %d, want %d", len(cand.Projections), tt.wantProjs)
			}
		})
	}
}

func TestExecutePointLookup_DirectFastPath(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)

	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sessID := "test-sess-pointlookup"

	// 1. Setup schema & insert test row
	_, err := coord.ExecuteSessionSQL(sessID, "CREATE TABLE users (id INT PRIMARY KEY, name VARCHAR(50), balance INT);")
	if err != nil {
		t.Fatalf("CREATE TABLE failed: %v", err)
	}
	_, err = coord.ExecuteSessionSQL(sessID, "INSERT INTO users VALUES (101, 'Alice', 5000);")
	if err != nil {
		t.Fatalf("INSERT failed: %v", err)
	}

	// 2. Direct PK point lookup hit
	res, err := coord.ExecutePointLookup(sessID, "users", storage.IntValue(101), []string{"*"})
	if err != nil {
		t.Fatalf("ExecutePointLookup hit failed: %v", err)
	}
	if !res.Success || len(res.Rows) != 1 || res.RowsAffected != 1 {
		t.Fatalf("expected 1 row, got %+v", res)
	}
	if res.Rows[0]["name"] != "Alice" || res.Rows[0]["balance"] != int64(5000) {
		t.Errorf("unexpected row data: %+v", res.Rows[0])
	}

	// 3. Selective projection & aliases
	resProj, err := coord.ExecutePointLookup(sessID, "users", storage.IntValue(101), []string{"name AS user_name", "balance"})
	if err != nil {
		t.Fatalf("ExecutePointLookup proj failed: %v", err)
	}
	if len(resProj.Columns) != 2 || resProj.Columns[0] != "user_name" {
		t.Errorf("expected projected columns [user_name, balance], got %v", resProj.Columns)
	}
	if resProj.Rows[0]["user_name"] != "Alice" {
		t.Errorf("expected user_name 'Alice', got %+v", resProj.Rows[0])
	}

	// 4. Point lookup miss (ErrKeyNotFound -> empty result)
	resMiss, err := coord.ExecutePointLookup(sessID, "users", storage.IntValue(9999), []string{"*"})
	if err != nil {
		t.Fatalf("ExecutePointLookup miss returned error: %v", err)
	}
	if len(resMiss.Rows) != 0 || resMiss.RowsAffected != 0 {
		t.Errorf("expected 0 rows on miss, got %d rows", len(resMiss.Rows))
	}

	// 5. ExecuteSessionSQL Lock-Free Fast-Path integration
	resSQL, err := coord.ExecuteSessionSQL(sessID, "SELECT name, balance FROM users WHERE id = 101;")
	if err != nil {
		t.Fatalf("ExecuteSessionSQL point lookup failed: %v", err)
	}
	if len(resSQL.Rows) != 1 || resSQL.Rows[0]["name"] != "Alice" {
		t.Fatalf("expected 1 row with Alice, got %+v", resSQL.Rows)
	}
}

// TestParsePointLookupCandidate_AllocBudget enforces [RULE:ZeroAllocation] on the
// ParsePointLookupCandidate hot-path gate so future edits cannot reintroduce
// strings.ToUpper, strings.Fields, or repeated ContainsKeyword scans.
func TestParsePointLookupCandidate_AllocBudget(t *testing.T) {
	var sink *PointLookupCandidate

	// 1. Fast-reject paths must perform 0 heap allocations
	for _, q := range []string{
		"INSERT INTO users VALUES (1, 'a')",
		"SELECT u.id FROM users u JOIN orders o ON u.id = o.user_id WHERE u.id = 1",
		"SELECT * FROM users WHERE id = 1 ORDER BY id",
		"SELECT * FROM users WHERE id = 1 AND active = 1",
	} {
		allocs := testing.AllocsPerRun(100, func() {
			sink = ParsePointLookupCandidate(q)
		})
		if sink != nil {
			t.Fatalf("expected nil for %q", q)
		}
		if allocs > 0 {
			t.Fatalf("expected 0 allocs on fast-reject %q, got %.1f", q, allocs)
		}
	}

	// 2. Wildcard point lookup must allocate at most 1 object (*PointLookupCandidate)
	allocsStar := testing.AllocsPerRun(100, func() {
		sink = ParsePointLookupCandidate("SELECT * FROM users WHERE id = $1;")
	})
	if sink == nil {
		t.Fatal("expected non-nil candidate for wildcard point lookup")
	}
	if allocsStar > 1 {
		t.Fatalf("expected <= 1 alloc for wildcard point lookup, got %.1f", allocsStar)
	}

	// 3. Projected point lookup must allocate at most 2 objects (candidate + projections slice)
	allocsProj := testing.AllocsPerRun(100, func() {
		sink = ParsePointLookupCandidate("SELECT id, name FROM users WHERE id = $1;")
	})
	if sink == nil {
		t.Fatal("expected non-nil candidate for projected point lookup")
	}
	if allocsProj > 2 {
		t.Fatalf("expected <= 2 allocs for projected point lookup, got %.1f", allocsProj)
	}
}

func TestIsReadOnlyAutocommitSelect_AllocBudget(t *testing.T) {
	var okSink bool
	var strSink string

	for _, q := range []string{
		"SELECT id, name FROM users WHERE active = 1;",
		"select count(*) from orders",
	} {
		allocs := testing.AllocsPerRun(100, func() {
			strSink, okSink = isReadOnlyAutocommitSelect(q)
		})
		if !okSink || strSink == "" {
			t.Fatalf("expected true for %q", q)
		}
		if allocs > 0 {
			t.Fatalf("expected 0 allocs for %q, got %.1f", q, allocs)
		}
	}

	for _, q := range []string{
		"SELECT id INTO tmp FROM users",
		"select nextval('seq_id')",
		"SELECT * FROM users FOR UPDATE",
		"select * from users where id in (select user_id from orders)",
		"INSERT INTO users VALUES (1, 'a')",
	} {
		allocs := testing.AllocsPerRun(100, func() {
			strSink, okSink = isReadOnlyAutocommitSelect(q)
		})
		if okSink {
			t.Fatalf("expected false for %q", q)
		}
		if allocs > 0 {
			t.Fatalf("expected 0 allocs on reject %q, got %.1f", q, allocs)
		}
	}
}

func TestPointLookup_QualifiedQuotedProjections(t *testing.T) {
	eng := memengine.New()
	defer eng.Close()
	cat := catalog.New(eng)
	coord := NewCoordinator(cat, eng, DefaultConfig())
	defer coord.Close()

	sessID := "test-typeorm-qual"
	if _, err := coord.ExecuteSessionSQL(sessID, `CREATE TABLE "typeorm_smoke_items" ("id" INT PRIMARY KEY, "label" TEXT, "qty" INT)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := coord.ExecuteSessionSQL(sessID, `INSERT INTO "typeorm_smoke_items" ("id", "label", "qty") VALUES (1, 'widget', 7)`); err != nil {
		t.Fatalf("insert row: %v", err)
	}

	// TypeORM-style qualified quoted projections with aliases
	qAliased := `SELECT "TypeormSmokeItem"."id" AS "TypeormSmokeItem_id", "TypeormSmokeItem"."label" AS "TypeormSmokeItem_label", "TypeormSmokeItem"."qty" AS "TypeormSmokeItem_qty" FROM "typeorm_smoke_items" "TypeormSmokeItem" WHERE "TypeormSmokeItem"."id" = 1`
	res, err := coord.ExecuteSessionSQL(sessID, qAliased)
	if err != nil {
		t.Fatalf("aliased qualified lookup failed: %v", err)
	}
	if len(res.Columns) != 3 || res.Columns[0] != "TypeormSmokeItem_id" || res.Columns[1] != "TypeormSmokeItem_label" || res.Columns[2] != "TypeormSmokeItem_qty" {
		t.Fatalf("unexpected columns: %v", res.Columns)
	}
	if len(res.Rows) != 1 || res.Rows[0]["TypeormSmokeItem_label"] != "widget" {
		t.Fatalf("unexpected rows: %v", res.Rows)
	}

	// Qualified projections without AS aliases should return bare column names
	qBare := `SELECT "TypeormSmokeItem"."id", "TypeormSmokeItem"."label" FROM "typeorm_smoke_items" "TypeormSmokeItem" WHERE "TypeormSmokeItem"."id" = 1`
	res2, err := coord.ExecuteSessionSQL(sessID, qBare)
	if err != nil {
		t.Fatalf("unaliased qualified lookup failed: %v", err)
	}
	if len(res2.Columns) != 2 || res2.Columns[0] != "id" || res2.Columns[1] != "label" {
		t.Fatalf("unexpected bare columns: %v", res2.Columns)
	}
	if len(res2.Rows) != 1 || res2.Rows[0]["label"] != "widget" {
		t.Fatalf("unexpected bare rows: %v", res2.Rows)
	}
}
