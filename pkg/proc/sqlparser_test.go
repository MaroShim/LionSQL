package proc_test

import (
	"fmt"
	"strings"
	"testing"

	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
)

func TestParseSQL_GeneralSelect(t *testing.T) {
	sql := `SELECT u.id, u.name AS username, count(*) AS total, a.balance + 100 AS new_bal
		FROM users u
		LEFT JOIN accounts a ON u.id = a.user_id
		WHERE u.role = 'admin' AND a.balance >= 1000
		GROUP BY u.id, u.name
		HAVING count(*) > 1
		ORDER BY new_bal DESC
		LIMIT 20;`

	stmt, err := proc.ParseSQL(sql)
	if err != nil {
		t.Fatalf("ParseSQL failed: %v", err)
	}

	sel, ok := stmt.(*proc.GeneralSelectStmt)
	if !ok {
		t.Fatalf("expected *GeneralSelectStmt, got %T", stmt)
	}

	if len(sel.Projections) != 4 {
		t.Errorf("expected 4 projections, got %d", len(sel.Projections))
	}
	if sel.From.Name != "users" || sel.From.Alias != "u" {
		t.Errorf("unexpected from table: %+v", sel.From)
	}
	if len(sel.Joins) != 1 || sel.Joins[0].Type != "LEFT" || sel.Joins[0].Table.Name != "accounts" {
		t.Errorf("unexpected joins: %+v", sel.Joins)
	}
	if sel.Where == nil {
		t.Errorf("expected WHERE clause")
	}
	if len(sel.GroupBy) != 2 {
		t.Errorf("expected 2 group by expressions, got %d", len(sel.GroupBy))
	}
	if sel.Having == nil {
		t.Errorf("expected HAVING clause")
	}
	if len(sel.OrderBy) != 1 || !sel.OrderBy[0].Desc {
		t.Errorf("expected 1 DESC order by item, got %+v", sel.OrderBy)
	}
	if sel.Limit != 20 {
		t.Errorf("expected limit 20, got %d", sel.Limit)
	}
}

func TestParseSQL_CTEAndExplain(t *testing.T) {
	sql := `EXPLAIN ANALYZE WITH active_users AS (
		SELECT id, name FROM users WHERE active = TRUE
	)
	SELECT name FROM active_users WHERE id > 10;`

	stmt, err := proc.ParseSQL(sql)
	if err != nil {
		t.Fatalf("ParseSQL failed: %v", err)
	}

	sel, ok := stmt.(*proc.GeneralSelectStmt)
	if !ok {
		t.Fatalf("expected *GeneralSelectStmt, got %T", stmt)
	}

	if !sel.IsExplain || !sel.IsAnalyze {
		t.Errorf("expected EXPLAIN ANALYZE to be true")
	}
	if len(sel.CTEs) != 1 || sel.CTEs[0].Name != "active_users" {
		t.Errorf("unexpected CTE: %+v", sel.CTEs)
	}
	if sel.From.Name != "active_users" {
		t.Errorf("expected FROM active_users, got %s", sel.From.Name)
	}
}

func TestParseSQL_DDLAndDML(t *testing.T) {
	// 1. Create table
	stmt, err := proc.ParseSQL(`CREATE TABLE IF NOT EXISTS accounts (id INT PRIMARY KEY, balance FLOAT NOT NULL);`)
	if err != nil {
		t.Fatalf("Create table parse error: %v", err)
	}
	ct, ok := stmt.(*proc.CreateTableStmt)
	if !ok || ct.Name != "accounts" || !ct.IfNotExists || len(ct.Columns) != 2 {
		t.Errorf("unexpected CreateTableStmt: %+v", ct)
	}

	// 2. Create index
	stmt, err = proc.ParseSQL(`CREATE UNIQUE INDEX idx_acc_id ON accounts (id);`)
	if err != nil {
		t.Fatalf("Create index parse error: %v", err)
	}
	ci, ok := stmt.(*proc.CreateIndexStmt)
	if !ok || ci.Name != "idx_acc_id" || !ci.Unique || ci.Table != "accounts" {
		t.Errorf("unexpected CreateIndexStmt: %+v", ci)
	}

	// 2b. Create index with INCLUDE
	stmt, err = proc.ParseSQL(`CREATE INDEX idx_emp_dept ON employees (dept) INCLUDE (salary, title);`)
	if err != nil {
		t.Fatalf("Create index with INCLUDE parse error: %v", err)
	}
	ciInc, ok := stmt.(*proc.CreateIndexStmt)
	if !ok || ciInc.Name != "idx_emp_dept" || ciInc.Table != "employees" || len(ciInc.Columns) != 1 || ciInc.Columns[0] != "dept" || len(ciInc.IncludeCols) != 2 || ciInc.IncludeCols[0] != "salary" || ciInc.IncludeCols[1] != "title" {
		t.Errorf("unexpected CreateIndexStmt with INCLUDE: %+v", ciInc)
	}

	// 3. Drop table
	stmt, err = proc.ParseSQL(`DROP TABLE IF EXISTS accounts;`)
	if err != nil {
		t.Fatalf("Drop table parse error: %v", err)
	}
	dt, ok := stmt.(*proc.DropTableStmt)
	if !ok || dt.Name != "accounts" || !dt.IfExists {
		t.Errorf("unexpected DropTableStmt: %+v", dt)
	}

	// 4. Multi-tuple Insert
	stmt, err = proc.ParseSQL(`INSERT INTO users (id, name) VALUES (1, 'Alice'), (2, 'Bob');`)
	if err != nil {
		t.Fatalf("Insert parse error: %v", err)
	}
	ins, ok := stmt.(*proc.GeneralInsertStmt)
	if !ok || len(ins.Tuples) != 2 || ins.Table != "users" {
		t.Errorf("unexpected GeneralInsertStmt: %+v", ins)
	}

	// 5. Insert Into Select
	stmt, err = proc.ParseSQL(`INSERT INTO users_backup (id, name) SELECT id, name FROM users WHERE id > 0;`)
	if err != nil {
		t.Fatalf("Insert into select parse error: %v", err)
	}
	insSel, ok := stmt.(*proc.GeneralInsertStmt)
	if !ok || insSel.Select == nil || insSel.Table != "users_backup" || len(insSel.Columns) != 2 {
		t.Errorf("unexpected GeneralInsertStmt with Select: %+v", insSel)
	}

	// 6. Derived Table in FROM and JOIN
	stmt, err = proc.ParseSQL(`SELECT t.id, o.amount FROM (SELECT id, name FROM users) AS t JOIN (SELECT user_id, amount FROM orders) AS o ON t.id = o.user_id;`)
	if err != nil {
		t.Fatalf("Derived table parse error: %v", err)
	}
	dtSel, ok := stmt.(*proc.GeneralSelectStmt)
	if !ok || dtSel.From.Subquery == nil || dtSel.From.Alias != "t" {
		t.Errorf("unexpected GeneralSelectStmt for FROM subquery: %+v", dtSel)
	}
	if len(dtSel.Joins) != 1 || dtSel.Joins[0].Table.Subquery == nil || dtSel.Joins[0].Table.Alias != "o" {
		t.Errorf("unexpected GeneralSelectStmt for JOIN subquery: %+v", dtSel)
	}
}

func TestEvalRowExpr_AdvancedPredicates(t *testing.T) {
	row := map[string]any{
		"id":         int64(42),
		"name":       "Alice",
		"balance":    float64(2500.50),
		"role":       "admin",
		"status":     "ACTIVE",
		"null_field": nil,
	}

	// 1. LIKE
	likeExpr := &proc.LikeExpr{
		Expr:    &proc.ColumnRefExpr{Name: "name"},
		Pattern: &proc.LiteralExpr{Val: storage.StringValue("Al%")},
	}
	if !proc.EvalBoolExpr(likeExpr, row, nil) {
		t.Errorf("expected LIKE 'Al%%' to match 'Alice'")
	}

	// 2. BETWEEN
	betweenExpr := &proc.BetweenExpr{
		Expr: &proc.ColumnRefExpr{Name: "balance"},
		Low:  &proc.LiteralExpr{Val: storage.FloatValue(1000.0)},
		High: &proc.LiteralExpr{Val: storage.FloatValue(3000.0)},
	}
	if !proc.EvalBoolExpr(betweenExpr, row, nil) {
		t.Errorf("expected balance to be between 1000 and 3000")
	}

	// 3. IN list
	inExpr := &proc.InExpr{
		Expr: &proc.ColumnRefExpr{Name: "role"},
		List: []proc.Expr{
			&proc.LiteralExpr{Val: storage.StringValue("user")},
			&proc.LiteralExpr{Val: storage.StringValue("admin")},
		},
	}
	if !proc.EvalBoolExpr(inExpr, row, nil) {
		t.Errorf("expected role to be IN ('user', 'admin')")
	}

	// 4. IS NULL & IS NOT NULL
	isNull := &proc.IsNullExpr{Expr: &proc.ColumnRefExpr{Name: "null_field"}, Not: false}
	if !proc.EvalBoolExpr(isNull, row, nil) {
		t.Errorf("expected null_field IS NULL to be true")
	}
	isNotNull := &proc.IsNullExpr{Expr: &proc.ColumnRefExpr{Name: "name"}, Not: true}
	if !proc.EvalBoolExpr(isNotNull, row, nil) {
		t.Errorf("expected name IS NOT NULL to be true")
	}

	// 5. CASE WHEN
	caseExpr := &proc.CaseExpr{
		Whens: []proc.CaseWhen{
			{
				Condition: &proc.BinaryExpr{
					Left:  &proc.ColumnRefExpr{Name: "balance"},
					Op:    proc.TokenGt,
					Right: &proc.LiteralExpr{Val: storage.FloatValue(5000.0)},
				},
				Result: &proc.LiteralExpr{Val: storage.StringValue("VIP")},
			},
			{
				Condition: &proc.BinaryExpr{
					Left:  &proc.ColumnRefExpr{Name: "balance"},
					Op:    proc.TokenGt,
					Right: &proc.LiteralExpr{Val: storage.FloatValue(2000.0)},
				},
				Result: &proc.LiteralExpr{Val: storage.StringValue("Gold")},
			},
		},
		Else: &proc.LiteralExpr{Val: storage.StringValue("Standard")},
	}
	val, err := proc.EvalRowExpr(caseExpr, row, nil)
	if err != nil || val != "Gold" {
		t.Errorf("expected CASE WHEN to evaluate to 'Gold', got %v (err=%v)", val, err)
	}
}

func TestCleanSchemaPrefix_CompositeQualifiers(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"accounts", "accounts"},
		{"[accounts]", "accounts"},
		{"\"accounts\"", "accounts"},
		{"`accounts`", "accounts"},
		{"[dbo].[accounts]", "accounts"},
		{"dbo.accounts", "accounts"},
		{"public.accounts", "accounts"},
		{"guest.accounts", "accounts"},
		{"[mydb].[dbo].[accounts]", "accounts"},
		{"mydb.dbo.accounts", "accounts"},
		{"[mydb]..[accounts]", "accounts"},
		{"mydb..accounts", "accounts"},
		{"[server].[mydb].[dbo].[accounts]", "accounts"},
		{"sys.tables", "sys.tables"},
		{"[sys].[tables]", "sys.tables"},
		{"[mydb].[sys].[tables]", "sys.tables"},
		{"mydb.sys.tables", "sys.tables"},
		{"information_schema.columns", "information_schema.columns"},
		{"[mydb].[information_schema].[columns]", "information_schema.columns"},
		{"pg_catalog.pg_tables", "pg_catalog.pg_tables"},
		{"a.id", "a.id"},
		{"[a].[id]", "a.id"},
		{"##temp_orders", "##temp_orders"},
	}

	for _, tt := range tests {
		got := proc.CleanSchemaPrefix(tt.input)
		if got != tt.expected {
			t.Errorf("CleanSchemaPrefix(%q) = %q; want %q", tt.input, got, tt.expected)
		}
	}
}

func TestParseSQL_ImplicitAliasAndCompositeQualifiers(t *testing.T) {
	// 1. Implicit alias without AS in FROM and JOIN
	sql := `SELECT a.id, a.name, o.total FROM [mydb].[dbo].[accounts] a INNER JOIN [mydb]..[orders] o ON a.id = o.account_id WHERE a.balance > 100;`
	stmt, err := proc.ParseSQL(sql)
	if err != nil {
		t.Fatalf("ParseSQL failed: %v", err)
	}
	sel, ok := stmt.(*proc.GeneralSelectStmt)
	if !ok {
		t.Fatalf("expected *GeneralSelectStmt, got %T", stmt)
	}

	if sel.From.Name != "accounts" || sel.From.Alias != "a" {
		t.Errorf("expected From {Name: accounts, Alias: a}, got %+v", sel.From)
	}
	if len(sel.Joins) != 1 || sel.Joins[0].Table.Name != "orders" || sel.Joins[0].Table.Alias != "o" {
		t.Errorf("expected Join {Name: orders, Alias: o}, got %+v", sel.Joins)
	}

	// 2. Implicit column alias without AS
	sql2 := `SELECT id id_col, name name_col FROM accounts WHERE id = 1;`
	stmt2, err := proc.ParseSQL(sql2)
	if err != nil {
		t.Fatalf("ParseSQL failed: %v", err)
	}
	sel2, ok := stmt2.(*proc.GeneralSelectStmt)
	if !ok {
		t.Fatalf("expected *GeneralSelectStmt, got %T", stmt2)
	}
	if len(sel2.Projections) != 2 || sel2.Projections[0].Alias != "id_col" || sel2.Projections[1].Alias != "name_col" {
		t.Errorf("unexpected projections: %+v", sel2.Projections)
	}
}

func TestParseSQL_PagingAndTop(t *testing.T) {
	// 1. Standard OFFSET ... ROWS FETCH NEXT ... ROWS ONLY
	sql1 := `SELECT id, balance FROM accounts ORDER BY balance DESC OFFSET 10 ROWS FETCH NEXT 5 ROWS ONLY;`
	stmt1, err := proc.ParseSQL(sql1)
	if err != nil {
		t.Fatalf("ParseSQL failed: %v", err)
	}
	sel1, ok := stmt1.(*proc.GeneralSelectStmt)
	if !ok {
		t.Fatalf("expected *GeneralSelectStmt, got %T", stmt1)
	}
	if sel1.Offset != 10 || sel1.Limit != 5 {
		t.Errorf("expected offset 10, limit 5, got offset %d, limit %d", sel1.Offset, sel1.Limit)
	}

	// 2. OFFSET only
	sql2 := `SELECT id FROM accounts ORDER BY id OFFSET 20 ROWS;`
	stmt2, err := proc.ParseSQL(sql2)
	if err != nil {
		t.Fatalf("ParseSQL failed: %v", err)
	}
	sel2 := stmt2.(*proc.GeneralSelectStmt)
	if sel2.Offset != 20 || sel2.Limit != -1 {
		t.Errorf("expected offset 20, limit -1, got offset %d, limit %d", sel2.Offset, sel2.Limit)
	}

	// 3. FETCH FIRST ... ROWS ONLY without explicit OFFSET
	sql3 := `SELECT id FROM accounts ORDER BY id FETCH FIRST 15 ROWS ONLY;`
	stmt3, err := proc.ParseSQL(sql3)
	if err != nil {
		t.Fatalf("ParseSQL failed: %v", err)
	}
	sel3 := stmt3.(*proc.GeneralSelectStmt)
	if sel3.Offset != 0 || sel3.Limit != 15 {
		t.Errorf("expected offset 0, limit 15, got offset %d, limit %d", sel3.Offset, sel3.Limit)
	}

	// 4. TOP n
	sql4 := `SELECT TOP 10 id, balance FROM accounts WHERE balance > 100;`
	stmt4, err := proc.ParseSQL(sql4)
	if err != nil {
		t.Fatalf("ParseSQL failed: %v", err)
	}
	sel4 := stmt4.(*proc.GeneralSelectStmt)
	if sel4.Limit != 10 {
		t.Errorf("expected limit 10, got %d", sel4.Limit)
	}
	if len(sel4.Projections) != 2 {
		t.Errorf("expected 2 projections, got %d", len(sel4.Projections))
	}

	// 5. TOP (n) PERCENT WITH TIES
	sql5 := `SELECT TOP (25) PERCENT WITH TIES id FROM accounts;`
	stmt5, err := proc.ParseSQL(sql5)
	if err != nil {
		t.Fatalf("ParseSQL failed: %v", err)
	}
	sel5 := stmt5.(*proc.GeneralSelectStmt)
	if sel5.Limit != 25 || !sel5.TopPercent || !sel5.TopWithTies {
		t.Errorf("expected limit 25, percent=true, ties=true, got %+v", sel5)
	}

	// 6. DISTINCT TOP n
	sql6 := `SELECT DISTINCT TOP 5 id FROM accounts;`
	stmt6, err := proc.ParseSQL(sql6)
	if err != nil {
		t.Fatalf("ParseSQL failed: %v", err)
	}
	sel6 := stmt6.(*proc.GeneralSelectStmt)
	if sel6.Limit != 5 || !sel6.Distinct {
		t.Errorf("expected limit 5, distinct=true, got %+v", sel6)
	}
}

func TestParseSQL_CastAndConvert(t *testing.T) {
	// 1. CAST(expr AS type)
	sql1 := `SELECT CAST('12345' AS INT) AS num, CAST(100.5 AS VARCHAR(10)) AS str;`
	stmt1, err := proc.ParseSQL(sql1)
	if err != nil {
		t.Fatalf("ParseSQL failed for CAST: %v", err)
	}
	sel1 := stmt1.(*proc.GeneralSelectStmt)
	if len(sel1.Projections) != 2 {
		t.Fatalf("expected 2 projections, got %d", len(sel1.Projections))
	}
	cast1, ok := sel1.Projections[0].Expr.(*proc.CastExpr)
	if !ok || cast1.TargetType != storage.TypeInt || cast1.Try {
		t.Fatalf("unexpected cast1: %+v", cast1)
	}
	cast2, ok := sel1.Projections[1].Expr.(*proc.CastExpr)
	if !ok || cast2.TargetType != storage.TypeVarChar || cast2.Precision != 10 {
		t.Fatalf("unexpected cast2: %+v", cast2)
	}

	// 2. TRY_CAST
	sql2 := `SELECT TRY_CAST('invalid' AS INT) AS safe_num;`
	stmt2, err := proc.ParseSQL(sql2)
	if err != nil {
		t.Fatalf("ParseSQL failed for TRY_CAST: %v", err)
	}
	sel2 := stmt2.(*proc.GeneralSelectStmt)
	castTry, ok := sel2.Projections[0].Expr.(*proc.CastExpr)
	if !ok || !castTry.Try || castTry.TargetType != storage.TypeInt {
		t.Fatalf("unexpected try_cast: %+v", castTry)
	}

	// 3. CONVERT(type, expr, style)
	sql3 := `SELECT CONVERT(VARCHAR(20), '2026-10-11 22:00:00', 112) AS ymd, TRY_CONVERT(INT, '999') AS num;`
	stmt3, err := proc.ParseSQL(sql3)
	if err != nil {
		t.Fatalf("ParseSQL failed for CONVERT: %v", err)
	}
	sel3 := stmt3.(*proc.GeneralSelectStmt)
	conv1, ok := sel3.Projections[0].Expr.(*proc.CastExpr)
	if !ok || conv1.TargetType != storage.TypeVarChar || conv1.Style != 112 || conv1.Try {
		t.Fatalf("unexpected conv1: %+v", conv1)
	}
	conv2, ok := sel3.Projections[1].Expr.(*proc.CastExpr)
	if !ok || conv2.TargetType != storage.TypeInt || !conv2.Try {
		t.Fatalf("unexpected conv2: %+v", conv2)
	}

	// 4. PostgreSQL :: operator
	sql4 := `SELECT '42'::INT AS answer, 123::VARCHAR AS str, '12:00:00'::TIME AS t;`
	stmt4, err := proc.ParseSQL(sql4)
	if err != nil {
		t.Fatalf("ParseSQL failed for :: operator: %v", err)
	}
	sel4 := stmt4.(*proc.GeneralSelectStmt)
	pgCast1, ok := sel4.Projections[0].Expr.(*proc.CastExpr)
	if !ok || pgCast1.TargetType != storage.TypeInt {
		t.Fatalf("unexpected pgCast1: %+v", pgCast1)
	}
	pgCast2, ok := sel4.Projections[1].Expr.(*proc.CastExpr)
	if !ok || pgCast2.TargetType != storage.TypeVarChar {
		t.Fatalf("unexpected pgCast2: %+v", pgCast2)
	}
	pgCast3, ok := sel4.Projections[2].Expr.(*proc.CastExpr)
	if !ok || pgCast3.TargetType != storage.TypeTime {
		t.Fatalf("unexpected pgCast3: %+v", pgCast3)
	}

	// 5. Evaluation test with EvalRowExpr
	v1, err := proc.EvalRowExpr(cast1, nil, nil)
	if err != nil || v1 != int64(12345) {
		t.Errorf("EvalRowExpr cast1 failed: val=%v, err=%v", v1, err)
	}

	// TRY_CAST invalid string returns nil (NULL) without error
	vTry, err := proc.EvalRowExpr(castTry, nil, nil)
	if err != nil || vTry != nil {
		t.Errorf("expected nil for failed TRY_CAST, got val=%v, err=%v", vTry, err)
	}

	// CONVERT date style 112 (YYYYMMDD)
	vConv, err := proc.EvalRowExpr(conv1, nil, nil)
	if err != nil || vConv != "20261011" {
		t.Errorf("expected 20261011 for style 112 CONVERT, got val=%v, err=%v", vConv, err)
	}

	// PostgreSQL :: evaluation
	vPg, err := proc.EvalRowExpr(pgCast1, nil, nil)
	if err != nil || vPg != int64(42) {
		t.Errorf("expected 42 for pgCast1, got val=%v, err=%v", vPg, err)
	}
	vPg3, err := proc.EvalRowExpr(pgCast3, nil, nil)
	if err != nil || vPg3 == nil {
		t.Errorf("expected time for pgCast3, got val=%v, err=%v", vPg3, err)
	}

	// 6. PARSE and TRY_PARSE evaluation (ENG-022)
	sqlParse := `SELECT PARSE('123.45' AS DECIMAL(10,2) USING 'en-US') AS p1, TRY_PARSE('invalid' AS INT) AS p2;`
	stmtParse, err := proc.ParseSQL(sqlParse)
	if err != nil {
		t.Fatalf("ParseSQL failed for PARSE: %v", err)
	}
	selParse := stmtParse.(*proc.GeneralSelectStmt)
	pCast1, ok := selParse.Projections[0].Expr.(*proc.CastExpr)
	if !ok || pCast1.TargetType != storage.TypeDecimal {
		t.Fatalf("unexpected pCast1: %+v", pCast1)
	}
	vParse1, err := proc.EvalRowExpr(pCast1, nil, nil)
	if err != nil {
		t.Fatalf("EvalRowExpr for PARSE failed: %v", err)
	}
	if fmt.Sprintf("%v", vParse1) != "123.45" {
		t.Errorf("expected 123.45 for PARSE, got %v", vParse1)
	}
	pCast2, ok := selParse.Projections[1].Expr.(*proc.CastExpr)
	if !ok || !pCast2.Try {
		t.Fatalf("unexpected pCast2: %+v", pCast2)
	}
	vParse2, err := proc.EvalRowExpr(pCast2, nil, nil)
	if err != nil || vParse2 != nil {
		t.Errorf("expected nil for failed TRY_PARSE, got val=%v, err=%v", vParse2, err)
	}
}

func TestParseSQL_Apply_Hints_Output(t *testing.T) {
	// 1. CROSS APPLY with table hint and query hint
	sql1 := `SELECT e.id, ca.val FROM employees e WITH (NOLOCK) CROSS APPLY (SELECT val FROM details d WHERE d.emp_id = e.id) AS ca OPTION (RECOMPILE);`
	stmt1, err := proc.ParseSQL(sql1)
	if err != nil {
		t.Fatalf("ParseSQL failed for CROSS APPLY: %v", err)
	}
	sel1, ok := stmt1.(*proc.GeneralSelectStmt)
	if !ok {
		t.Fatalf("expected GeneralSelectStmt, got %T", stmt1)
	}
	if len(sel1.From.Hints) == 0 || sel1.From.Hints[0] != "NOLOCK" {
		t.Errorf("expected NOLOCK hint, got %+v", sel1.From.Hints)
	}
	if len(sel1.Joins) != 1 || sel1.Joins[0].Type != "CROSS APPLY" {
		t.Fatalf("expected 1 CROSS APPLY join, got %+v", sel1.Joins)
	}
	if sel1.Joins[0].Table.Alias != "ca" || sel1.Joins[0].Table.Subquery == nil {
		t.Errorf("expected subquery alias ca, got %+v", sel1.Joins[0].Table)
	}
	if len(sel1.QueryHints) == 0 || sel1.QueryHints[0] != "RECOMPILE" {
		t.Errorf("expected RECOMPILE query hint, got %+v", sel1.QueryHints)
	}

	// 2. OUTER APPLY
	sql2 := `SELECT e.id, oa.val FROM employees e OUTER APPLY (SELECT val FROM details d WHERE d.emp_id = e.id) AS oa;`
	stmt2, err := proc.ParseSQL(sql2)
	if err != nil {
		t.Fatalf("ParseSQL failed for OUTER APPLY: %v", err)
	}
	sel2 := stmt2.(*proc.GeneralSelectStmt)
	if len(sel2.Joins) != 1 || sel2.Joins[0].Type != "OUTER APPLY" {
		t.Fatalf("expected 1 OUTER APPLY join, got %+v", sel2.Joins)
	}

	// 3. INSERT ... OUTPUT
	sql3 := `INSERT INTO accounts (id, bal) OUTPUT INSERTED.id, INSERTED.bal VALUES (1, 100);`
	stmt3, err := proc.ParseSQL(sql3)
	if err != nil {
		t.Fatalf("ParseSQL failed for INSERT OUTPUT: %v", err)
	}
	ins, ok := stmt3.(*proc.GeneralInsertStmt)
	if !ok {
		t.Fatalf("expected GeneralInsertStmt, got %T", stmt3)
	}
	if len(ins.OutputCols) != 2 || ins.OutputCols[0] != "INSERTED.id" {
		t.Errorf("unexpected OutputCols for INSERT: %+v", ins.OutputCols)
	}

	// 4. UPDATE ... OUTPUT
	sql4 := `UPDATE accounts SET bal = 200 OUTPUT DELETED.bal, INSERTED.bal WHERE id = 1;`
	stmt4, err := proc.ParseSQL(sql4)
	if err != nil {
		t.Fatalf("ParseSQL failed for UPDATE OUTPUT: %v", err)
	}
	upd, ok := stmt4.(*proc.UpdateStmt)
	if !ok {
		t.Fatalf("expected UpdateStmt, got %T", stmt4)
	}
	if len(upd.OutputCols) != 2 || upd.OutputCols[0] != "DELETED.bal" {
		t.Errorf("unexpected OutputCols for UPDATE: %+v", upd.OutputCols)
	}

	// 5. DELETE ... OUTPUT
	sql5 := `DELETE FROM accounts OUTPUT DELETED.id WHERE id = 1;`
	stmt5, err := proc.ParseSQL(sql5)
	if err != nil {
		t.Fatalf("ParseSQL failed for DELETE OUTPUT: %v", err)
	}
	del, ok := stmt5.(*proc.DeleteStmt)
	if !ok {
		t.Fatalf("expected DeleteStmt, got %T", stmt5)
	}
	if len(del.OutputCols) != 1 || del.OutputCols[0] != "DELETED.id" {
		t.Errorf("unexpected OutputCols for DELETE: %+v", del.OutputCols)
	}
}

func TestParseSQL_FullAndRightJoin(t *testing.T) {
	sql := `SELECT u.id, o.id FROM users u FULL OUTER JOIN orders o ON u.id = o.user_id;`
	stmt, err := proc.ParseSQL(sql)
	if err != nil {
		t.Fatalf("ParseSQL failed for FULL OUTER JOIN: %v", err)
	}
	sel, ok := stmt.(*proc.GeneralSelectStmt)
	if !ok {
		t.Fatalf("expected GeneralSelectStmt, got %T", stmt)
	}
	if len(sel.Joins) != 1 {
		t.Fatalf("expected 1 join, got %d", len(sel.Joins))
	}
	if sel.Joins[0].Type != "FULL" || sel.Joins[0].Table.Name != "orders" {
		t.Errorf("unexpected join in FULL OUTER JOIN: %+v", sel.Joins[0])
	}

	sqlRight := `SELECT u.id, o.id FROM users u RIGHT JOIN orders o ON u.id = o.user_id;`
	stmtRight, err := proc.ParseSQL(sqlRight)
	if err != nil {
		t.Fatalf("ParseSQL failed for RIGHT JOIN: %v", err)
	}
	selRight, ok := stmtRight.(*proc.GeneralSelectStmt)
	if !ok {
		t.Fatalf("expected GeneralSelectStmt, got %T", stmtRight)
	}
	if len(selRight.Joins) != 1 || selRight.Joins[0].Type != "RIGHT" {
		t.Errorf("unexpected join in RIGHT JOIN: %+v", selRight.Joins[0])
	}
}

func TestParseSQL_CoalesceAndIsNull(t *testing.T) {
	sql := `SELECT COALESCE(price, 0.0) AS p, ISNULL(name, 'Unknown') AS n FROM items;`
	stmt, err := proc.ParseSQL(sql)
	if err != nil {
		t.Fatalf("ParseSQL failed for COALESCE and ISNULL: %v", err)
	}
	sel, ok := stmt.(*proc.GeneralSelectStmt)
	if !ok {
		t.Fatalf("expected GeneralSelectStmt, got %T", stmt)
	}
	if len(sel.Projections) != 2 {
		t.Fatalf("expected 2 projections, got %d", len(sel.Projections))
	}
	if sel.Projections[0].Alias != "p" || sel.Projections[1].Alias != "n" {
		t.Errorf("unexpected aliases: %+v", sel.Projections)
	}
}

func TestEvalRowExpr_NullPropagation(t *testing.T) {
	tests := []struct {
		name string
		sql  string
		want any
	}{
		{name: "string plus null", sql: "SELECT 'Hello ' + CAST(NULL AS VARCHAR(10))", want: nil},
		{name: "null plus string", sql: "SELECT CAST(NULL AS VARCHAR(10)) + 'World'", want: nil},
		{name: "int plus null", sql: "SELECT 10 + CAST(NULL AS INT)", want: nil},
		{name: "null plus int", sql: "SELECT CAST(NULL AS INT) + 20", want: nil},
		{name: "int minus null", sql: "SELECT 10 - CAST(NULL AS INT)", want: nil},
		{name: "null minus int", sql: "SELECT CAST(NULL AS INT) - 5", want: nil},
		{name: "int mul null", sql: "SELECT 10 * CAST(NULL AS INT)", want: nil},
		{name: "null div int", sql: "SELECT CAST(NULL AS INT) / 2", want: nil},
		{name: "int lt null", sql: "SELECT 10 < CAST(NULL AS INT)", want: nil},
		{name: "null gte int", sql: "SELECT CAST(NULL AS INT) >= 5", want: nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stmt, err := proc.ParseSQL(tt.sql)
			if err != nil {
				t.Fatalf("ParseSQL failed for %s: %v", tt.sql, err)
			}
			sel := stmt.(*proc.GeneralSelectStmt)
			val, err := proc.EvalRowExpr(sel.Projections[0].Expr, nil, nil)
			if err != nil {
				t.Fatalf("EvalRowExpr returned error for %s: %v", tt.sql, err)
			}
			if val != tt.want {
				t.Errorf("expected %v, got %v for %s", tt.want, val, tt.sql)
			}
		})
	}
}

func TestEvalRowExpr_CastBit(t *testing.T) {
	tests := []struct {
		name string
		sql  string
		want any
	}{
		{name: "cast int 1", sql: "SELECT CAST(1 AS BIT)", want: true},
		{name: "cast int 0", sql: "SELECT CAST(0 AS BIT)", want: false},
		{name: "cast int 100", sql: "SELECT CAST(100 AS BIT)", want: true},
		{name: "cast str 1", sql: "SELECT CAST('1' AS BIT)", want: true},
		{name: "cast str 0", sql: "SELECT CAST('0' AS BIT)", want: false},
		{name: "cast str true", sql: "SELECT CAST('true' AS BIT)", want: true},
		{name: "cast str false", sql: "SELECT CAST('false' AS BIT)", want: false},
		{name: "cast float nonzero", sql: "SELECT CAST(1.5 AS BIT)", want: true},
		{name: "cast null", sql: "SELECT CAST(NULL AS BIT)", want: nil},
		{name: "cast int real", sql: "SELECT CAST ( 6 AS REAL )", want: float64(6)},
		{name: "cast real div", sql: "SELECT DISTINCT + 20 + CAST ( 6 AS REAL ) / - 32", want: float64(19.8125)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stmt, err := proc.ParseSQL(tt.sql)
			if err != nil {
				t.Fatalf("ParseSQL failed for %s: %v", tt.sql, err)
			}
			sel := stmt.(*proc.GeneralSelectStmt)
			val, err := proc.EvalRowExpr(sel.Projections[0].Expr, nil, nil)
			if err != nil {
				t.Fatalf("EvalRowExpr returned error for %s: %v", tt.sql, err)
			}
			if val != tt.want {
				t.Errorf("expected %v, got %v for %s", tt.want, val, tt.sql)
			}
		})
	}
}

func TestParseSQL_AggregateAllQuantifier(t *testing.T) {
	sql := `SELECT ALL AVG ( ALL col3 ) FROM tab0 WHERE ( NULL ) NOT IN ( - 87 * + 98 )`
	stmt, err := proc.ParseSQL(sql)
	if err != nil {
		t.Fatalf("ParseSQL failed for query with ALL aggregate: %v", err)
	}
	if stmt == nil {
		t.Fatal("expected non-nil statement")
	}
}

func TestParser_Regression_P0_23_DecimalNumericMoneyMappedToTypeDecimal(t *testing.T) {
	sql := `CREATE TABLE financial_ledger (
		id INT PRIMARY KEY,
		balance DECIMAL(18, 4),
		tax NUMERIC(10, 2),
		fee MONEY,
		rate FLOAT
	);`

	stmt, err := proc.ParseSQL(sql)
	if err != nil {
		t.Fatalf("ParseSQL failed: %v", err)
	}

	createStmt, ok := stmt.(*proc.CreateTableStmt)
	if !ok {
		t.Fatalf("expected *CreateTableStmt, got %T", stmt)
	}

	cols := createStmt.Columns
	if len(cols) != 5 {
		t.Fatalf("expected 5 columns, got %d", len(cols))
	}

	// 1. balance DECIMAL(18, 4) MUST be TypeDecimal
	if cols[1].Type != storage.TypeDecimal {
		t.Fatalf("[P0-23 REGRESSION] balance type want TypeDecimal, got %v (incorrectly degraded to TypeFloat!)", cols[1].Type)
	}
	if cols[1].Precision != 18 || cols[1].Scale != 4 {
		t.Errorf("balance precision/scale mismatch: want (18, 4), got (%d, %d)", cols[1].Precision, cols[1].Scale)
	}

	// 2. tax NUMERIC(10, 2) MUST be TypeDecimal
	if cols[2].Type != storage.TypeDecimal {
		t.Fatalf("[P0-23 REGRESSION] tax type want TypeDecimal, got %v (incorrectly degraded to TypeFloat!)", cols[2].Type)
	}
	if cols[2].Precision != 10 || cols[2].Scale != 2 {
		t.Errorf("tax precision/scale mismatch: want (10, 2), got (%d, %d)", cols[2].Precision, cols[2].Scale)
	}

	// 3. fee MONEY MUST be TypeDecimal
	if cols[3].Type != storage.TypeDecimal {
		t.Fatalf("[P0-23 REGRESSION] fee type want TypeDecimal, got %v (incorrectly degraded to TypeFloat!)", cols[3].Type)
	}

	// 4. rate FLOAT MUST be TypeFloat
	if cols[4].Type != storage.TypeFloat {
		t.Fatalf("rate type want TypeFloat, got %v", cols[4].Type)
	}
}

func TestParser_BitwiseOperators(t *testing.T) {
	sql := `SELECT 0x200 | 0x40 AS bit_or, 12 & 4 AS bit_and, 10 ^ 6 AS bit_xor, ~1 AS bit_not FROM users;`
	stmt, err := proc.ParseSQL(sql)
	if err != nil {
		t.Fatalf("ParseSQL failed for bitwise operators: %v", err)
	}
	sel, ok := stmt.(*proc.GeneralSelectStmt)
	if !ok {
		t.Fatalf("expected GeneralSelectStmt, got %T", stmt)
	}
	if len(sel.Projections) != 4 {
		t.Fatalf("expected 4 projections, got %d", len(sel.Projections))
	}
	if sel.From.Name != "users" {
		t.Fatalf("expected from 'users', got %q", sel.From.Name)
	}
}

func TestParser_Regression_P0_25_BinaryExprNilRightHandSide(t *testing.T) {
	// Malformed expressions missing right operand
	malformedInputs := []string{
		"1 + ;",
		"a = ;",
		"x AND ;",
		"10 * ;",
		"col / ;",
		"price - ;",
	}

	for _, sql := range malformedInputs {
		p := proc.NewParser(proc.NewLexer(sql))
		expr := p.ParseExpr()

		if expr != nil {
			// If not nil, it must not be a BinaryExpr with a nil Right!
			if bin, ok := expr.(*proc.BinaryExpr); ok {
				if bin.Right == nil {
					t.Fatalf("[P0-25 REGRESSION] parsing %q returned BinaryExpr with nil Right! Causes nil deref panic in compiler/eval", sql)
				}
			}
		}

		if len(p.Errors()) == 0 {
			t.Fatalf("[P0-25 REGRESSION] expected parser errors for malformed expression %q, but got 0 errors", sql)
		}
	}
}

func TestParseSQL_UpdateDelete_FromSubqueryWithWhere(t *testing.T) {
	// 1. UPDATE with FROM subquery containing WHERE (outer is simple equality)
	updateSQL := `UPDATE target SET col = sub.val FROM (SELECT id, val FROM source WHERE active = 1) AS sub WHERE target.id = sub.id;`
	stmt, err := proc.ParseSQL(updateSQL)
	if err != nil {
		t.Fatalf("ParseSQL UPDATE failed: %v", err)
	}
	upd, ok := stmt.(*proc.UpdateStmt)
	if !ok {
		t.Fatalf("expected *UpdateStmt, got %T", stmt)
	}
	if upd.WhereCol != "target.id" {
		t.Fatalf("expected WhereCol 'target.id', got %q", upd.WhereCol)
	}
	if colVal, ok := upd.WhereVal.(*proc.ColumnRefExpr); !ok || colVal.Name != "sub.id" {
		t.Fatalf("expected WhereVal 'sub.id', got %v", upd.WhereVal)
	}

	// 2. UPDATE with FROM subquery containing WHERE (outer is complex condition)
	updateComplexSQL := `UPDATE target SET col = sub.val FROM (SELECT id, val FROM source WHERE active = 1) AS sub WHERE target.id = sub.id AND target.status > 5;`
	stmt, err = proc.ParseSQL(updateComplexSQL)
	if err != nil {
		t.Fatalf("ParseSQL complex UPDATE failed: %v", err)
	}
	updComplex, ok := stmt.(*proc.UpdateWhereStmt)
	if !ok {
		t.Fatalf("expected *UpdateWhereStmt, got %T", stmt)
	}
	whereStr := fmt.Sprintf("%v", updComplex.Where)
	if !strings.Contains(whereStr, "target.id") || !strings.Contains(whereStr, "sub.id") || !strings.Contains(whereStr, "target.status") {
		t.Fatalf("expected outer WHERE condition with target.id, sub.id, target.status, got: %s", whereStr)
	}

	// 3. DELETE with FROM subquery containing WHERE
	deleteSQL := `DELETE target FROM (SELECT id FROM source WHERE active = 0) AS sub WHERE target.id = sub.id;`
	stmt, err = proc.ParseSQL(deleteSQL)
	if err != nil {
		t.Fatalf("ParseSQL DELETE failed: %v", err)
	}
	del, ok := stmt.(*proc.DeleteWhereStmt)
	if !ok {
		t.Fatalf("expected *DeleteWhereStmt, got %T", stmt)
	}
	if !strings.Contains(del.FromClause, "source") {
		t.Fatalf("expected FromClause containing 'source', got %q", del.FromClause)
	}
	delWhereStr := fmt.Sprintf("%v", del.Where)
	if !strings.Contains(delWhereStr, "target.id") || !strings.Contains(delWhereStr, "sub.id") {
		t.Fatalf("expected outer WHERE condition with target.id and sub.id, got: %s", delWhereStr)
	}
}

func TestEvalRowExpr_Like_And_Any_SQL3VL(t *testing.T) {
	tests := []struct {
		name string
		sql  string
		want any
	}{
		{name: "null like string", sql: "SELECT CAST(NULL AS VARCHAR(10)) LIKE 'foo'", want: nil},
		{name: "null not like string", sql: "SELECT CAST(NULL AS VARCHAR(10)) NOT LIKE 'foo'", want: nil},
		{name: "not (null like string)", sql: "SELECT NOT (CAST(NULL AS VARCHAR(10)) LIKE 'foo')", want: nil},
		{name: "string like null", sql: "SELECT 'foo' LIKE CAST(NULL AS VARCHAR(10))", want: nil},
		{name: "string not like null", sql: "SELECT 'foo' NOT LIKE CAST(NULL AS VARCHAR(10))", want: nil},
		{name: "not (string like null)", sql: "SELECT NOT ('foo' LIKE CAST(NULL AS VARCHAR(10)))", want: nil},
		{name: "null eq any string array", sql: "SELECT CAST(NULL AS INT) = ANY('{1, 2}')", want: nil},
		{name: "not (null eq any string array)", sql: "SELECT NOT (CAST(NULL AS INT) = ANY('{1, 2}'))", want: nil},
		{name: "no match with null element in any array", sql: "SELECT 3 = ANY('{1, NULL}')", want: nil},
		{name: "not (no match with null element in any array)", sql: "SELECT NOT (3 = ANY('{1, NULL}'))", want: nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stmt, err := proc.ParseSQL(tt.sql)
			if err != nil {
				t.Fatalf("ParseSQL failed for %s: %v", tt.sql, err)
			}
			sel, ok := stmt.(*proc.GeneralSelectStmt)
			if !ok {
				t.Fatalf("expected *GeneralSelectStmt, got %T", stmt)
			}
			val, err := proc.EvalRowExpr(sel.Projections[0].Expr, nil, nil)
			if err != nil {
				t.Fatalf("EvalRowExpr returned error for %s: %v", tt.sql, err)
			}
			if val != tt.want {
				t.Fatalf("expected %v, got %v for %s", tt.want, val, tt.sql)
			}
		})
	}
}

func TestParseCreateTable_WithDurability(t *testing.T) {
	sql := `CREATE TABLE WebSessions (
		SessionID INT PRIMARY KEY,
		Data VARCHAR(255)
	) WITH (MEMORY_OPTIMIZED = ON, DURABILITY = SCHEMA_ONLY);`

	stmt, err := proc.ParseSQL(sql)
	if err != nil {
		t.Fatalf("ParseSQL failed: %v", err)
	}
	createStmt, ok := stmt.(*proc.CreateTableStmt)
	if !ok {
		t.Fatalf("expected *CreateTableStmt, got %T", stmt)
	}
	if createStmt.Name != "WebSessions" {
		t.Errorf("expected table name WebSessions, got %s", createStmt.Name)
	}
	if !createStmt.MemoryOptimized {
		t.Errorf("expected MemoryOptimized true, got false")
	}
	if createStmt.Durability != "SCHEMA_ONLY" {
		t.Errorf("expected Durability SCHEMA_ONLY, got %s", createStmt.Durability)
	}
}

func TestParseCreateTable_ThreeTierDurability(t *testing.T) {
	cases := []struct {
		name    string
		sql     string
		want    string
		wantErr bool
	}{
		{
			name: "SYNC_ALWAYS quoted",
			sql:  `CREATE TABLE user_wallets (user_id BIGINT PRIMARY KEY, gem_balance BIGINT) WITH (DURABILITY = 'SYNC_ALWAYS');`,
			want: "SYNC_ALWAYS",
		},
		{
			name: "SYNC_EVERY_SEC quoted",
			sql:  `CREATE TABLE user_inventory (item_id BIGINT PRIMARY KEY, owner_id BIGINT) WITH (DURABILITY = 'SYNC_EVERY_SEC');`,
			want: "SYNC_EVERY_SEC",
		},
		{
			name: "MEMORY_ONLY quoted",
			sql:  `CREATE TABLE world_chat_buffer (msg_id BIGINT PRIMARY KEY, msg_text VARCHAR(256)) WITH (DURABILITY = 'MEMORY_ONLY');`,
			want: "MEMORY_ONLY",
		},
		{
			name: "SYNC_ALWAYS unquoted",
			sql:  `CREATE TABLE ledger (id INT PRIMARY KEY) WITH (DURABILITY = SYNC_ALWAYS);`,
			want: "SYNC_ALWAYS",
		},
		{
			name:    "invalid durability rejected",
			sql:     `CREATE TABLE bad_tbl (id INT PRIMARY KEY) WITH (DURABILITY = 'SYNC_10S');`,
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stmt, err := proc.ParseSQL(tc.sql)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q, got nil", tc.sql)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseSQL failed: %v", err)
			}
			createStmt, ok := stmt.(*proc.CreateTableStmt)
			if !ok {
				t.Fatalf("expected *CreateTableStmt, got %T", stmt)
			}
			if createStmt.Durability != tc.want {
				t.Errorf("expected Durability %q, got %q", tc.want, createStmt.Durability)
			}
		})
	}
}

func TestParseCreateTable_TTLColumn(t *testing.T) {
	cases := []struct {
		name           string
		sql            string
		wantTTL        string
		wantDurability string
		wantErr        bool
	}{
		{
			name:           "TTL_COLUMN quoted with DURABILITY",
			sql:            `CREATE TABLE user_sessions (session_id VARCHAR(64) PRIMARY KEY, expire_at DATETIME) WITH (TTL_COLUMN = 'expire_at', DURABILITY = 'MEMORY_ONLY');`,
			wantTTL:        "expire_at",
			wantDurability: "MEMORY_ONLY",
		},
		{
			name:    "TTL_COLUMN unquoted",
			sql:     `CREATE TABLE cache_items (k VARCHAR(64) PRIMARY KEY, exp TIMESTAMP) WITH (TTL_COLUMN = exp);`,
			wantTTL: "exp",
		},
		{
			name:    "empty TTL_COLUMN rejected",
			sql:     `CREATE TABLE bad_ttl (id INT PRIMARY KEY, exp DATETIME) WITH (TTL_COLUMN = '');`,
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stmt, err := proc.ParseSQL(tc.sql)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q, got nil", tc.sql)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseSQL failed: %v", err)
			}
			createStmt, ok := stmt.(*proc.CreateTableStmt)
			if !ok {
				t.Fatalf("expected *CreateTableStmt, got %T", stmt)
			}
			if createStmt.TTLColumn != tc.wantTTL {
				t.Errorf("expected TTLColumn %q, got %q", tc.wantTTL, createStmt.TTLColumn)
			}
			if tc.wantDurability != "" && createStmt.Durability != tc.wantDurability {
				t.Errorf("expected Durability %q, got %q", tc.wantDurability, createStmt.Durability)
			}
		})
	}
}

func TestParseSQL_LateralJoin(t *testing.T) {
	sql := `SELECT r.id, elem
		FROM "report" r
		CROSS JOIN LATERAL jsonb_array_elements(r.parameters -> 'goals') elem
		WHERE r.type = 'goal';`

	stmt, err := proc.ParseSQL(sql)
	if err != nil {
		t.Fatalf("ParseSQL failed: %v", err)
	}
	sel, ok := stmt.(*proc.GeneralSelectStmt)
	if !ok {
		t.Fatalf("expected *GeneralSelectStmt, got %T", stmt)
	}
	if len(sel.Joins) != 1 {
		t.Fatalf("expected 1 join, got %d", len(sel.Joins))
	}
	j := sel.Joins[0]
	if j.Type != "CROSS APPLY" {
		t.Errorf("expected join type 'CROSS APPLY', got %q", j.Type)
	}
	if j.Table.Name != "jsonb_array_elements" {
		t.Errorf("expected table name 'jsonb_array_elements', got %q", j.Table.Name)
	}
	if !j.Table.IsTVF {
		t.Errorf("expected IsTVF true, got false")
	}
	if j.Table.Alias != "elem" {
		t.Errorf("expected alias 'elem', got %q", j.Table.Alias)
	}
}

func TestParseSQL_ILikeAndCollate(t *testing.T) {
	// 1. ILIKE parsing
	q1 := "SELECT * FROM users WHERE email ILIKE '%@GMAIL.COM';"
	stmt1, err := proc.ParseSQL(q1)
	if err != nil {
		t.Fatalf("ParseSQL ILIKE failed: %v", err)
	}
	sel1 := stmt1.(*proc.GeneralSelectStmt)
	like1, ok := sel1.Where.(*proc.LikeExpr)
	if !ok || !like1.CaseInsensitive {
		t.Fatalf("expected CaseInsensitive LikeExpr for ILIKE, got %+v", sel1.Where)
	}

	// 2. NOT ILIKE parsing
	q2 := "SELECT * FROM users WHERE email NOT ILIKE '%@company.com';"
	stmt2, err := proc.ParseSQL(q2)
	if err != nil {
		t.Fatalf("ParseSQL NOT ILIKE failed: %v", err)
	}
	sel2 := stmt2.(*proc.GeneralSelectStmt)
	like2, ok := sel2.Where.(*proc.LikeExpr)
	if !ok || !like2.Not || !like2.CaseInsensitive {
		t.Fatalf("expected Not CaseInsensitive LikeExpr for NOT ILIKE, got %+v", sel2.Where)
	}

	// 3. COLLATE in LIKE
	q3 := "SELECT * FROM users WHERE name COLLATE Latin1_General_CS_AS LIKE 'Alice%';"
	stmt3, err := proc.ParseSQL(q3)
	if err != nil {
		t.Fatalf("ParseSQL COLLATE LIKE failed: %v", err)
	}
	sel3 := stmt3.(*proc.GeneralSelectStmt)
	like3, ok := sel3.Where.(*proc.LikeExpr)
	if !ok {
		t.Fatalf("expected LikeExpr, got %+v", sel3.Where)
	}
	collate3, ok := like3.Expr.(*proc.CollateExpr)
	if !ok || collate3.Collation != "Latin1_General_CS_AS" {
		t.Fatalf("expected CollateExpr with Latin1_General_CS_AS, got %+v", like3.Expr)
	}

	// 4. COLLATE in Binary Equality
	q4 := "SELECT * FROM users WHERE name COLLATE Latin1_General_BIN = 'Alice';"
	stmt4, err := proc.ParseSQL(q4)
	if err != nil {
		t.Fatalf("ParseSQL COLLATE = failed: %v", err)
	}
	sel4 := stmt4.(*proc.GeneralSelectStmt)
	bin4, ok := sel4.Where.(*proc.BinaryExpr)
	if !ok || bin4.Op != proc.TokenEq {
		t.Fatalf("expected BinaryExpr =, got %+v", sel4.Where)
	}
	collate4, ok := bin4.Left.(*proc.CollateExpr)
	if !ok || collate4.Collation != "Latin1_General_BIN" {
		t.Fatalf("expected CollateExpr with Latin1_General_BIN, got %+v", bin4.Left)
	}

	// 5. POSIX Regex operators (~, ~*, !~, !~*)
	q5 := "SELECT * FROM users WHERE name ~ '^ali' AND email ~* '@gmail\\.com' AND name !~ '^[0-9]' AND tag !~* 'test';"
	stmt5, err := proc.ParseSQL(q5)
	if err != nil {
		t.Fatalf("ParseSQL POSIX Regex operators failed: %v", err)
	}
	sel5, ok := stmt5.(*proc.GeneralSelectStmt)
	if !ok || sel5.Where == nil {
		t.Fatalf("expected parsed select with where clause, got: %+v", stmt5)
	}

	// 5. Evaluation tests
	rowLower := map[string]any{"name": "alice", "email": "alice@gmail.com"}
	rowUpper := map[string]any{"name": "Alice", "email": "ALICE@GMAIL.COM"}

	// ILIKE matches both
	if !proc.EvalBoolExpr(sel1.Where, rowLower, nil) {
		t.Errorf("expected ILIKE to match lowercase email")
	}
	if !proc.EvalBoolExpr(sel1.Where, rowUpper, nil) {
		t.Errorf("expected ILIKE to match uppercase email")
	}

	// Case-sensitive LIKE matches Alice, rejects alice
	if proc.EvalBoolExpr(sel3.Where, rowLower, nil) {
		t.Errorf("expected CS LIKE to reject 'alice' against 'Alice%%'")
	}
	if !proc.EvalBoolExpr(sel3.Where, rowUpper, nil) {
		t.Errorf("expected CS LIKE to match 'Alice' against 'Alice%%'")
	}

	// Case-sensitive = matches Alice, rejects alice
	if proc.EvalBoolExpr(sel4.Where, rowLower, nil) {
		t.Errorf("expected CS = to reject 'alice' against 'Alice'")
	}
	if !proc.EvalBoolExpr(sel4.Where, rowUpper, nil) {
		t.Errorf("expected CS = to match 'Alice' against 'Alice'")
	}
}

func TestParser_RejectTrailingCommaInSelectList(t *testing.T) {
	invalidQueries := []string{
		"SELECT id, FROM t",
		"SELECT id, name, FROM t",
		"SELECT id,",
		"SELECT id,, name FROM t",
		"SELECT id, WHERE id > 1",
		"SELECT id, GROUP BY id",
		"SELECT id, ORDER BY id",
		"SELECT id, UNION SELECT 1",
		"SELECT @x = 1, FROM t",
		"SELECT (SELECT id, )",
	}

	for _, q := range invalidQueries {
		_, err := proc.ParseSQL(q)
		if err == nil {
			t.Errorf("expected query with trailing comma in projection list to fail syntax parsing: %q", q)
		}
	}
}

func TestParseCreateTable_LikeIncludingAll(t *testing.T) {
	p := proc.NewParser(proc.NewLexer(`CREATE TABLE query_execution (LIKE query_execution_old INCLUDING ALL) PARTITION BY RANGE (started_at)`))
	stmt, err := p.ParseCreateTable()
	if err != nil {
		t.Fatalf("ParseCreateTable failed: %v", err)
	}
	if stmt.Name != "query_execution" {
		t.Fatalf("expected name query_execution, got %q", stmt.Name)
	}
	if len(stmt.LikeTables) != 1 {
		t.Fatalf("expected 1 LikeTables entry, got %d", len(stmt.LikeTables))
	}
	like := stmt.LikeTables[0]
	if like.SourceTable != "query_execution_old" || !like.IncludingAll || !like.IncludeDefaults || !like.IncludeConstraints || !like.IncludeIndexes || !like.IncludeIdentity {
		t.Fatalf("unexpected LikeTables[0]: %+v", like)
	}
	if stmt.Partition == nil || stmt.Partition.Column != "started_at" {
		t.Fatalf("expected Partition on started_at, got %+v", stmt.Partition)
	}
}

func TestParseAlterTable_DropIdentity(t *testing.T) {
	p := proc.NewParser(proc.NewLexer(`ALTER TABLE query_execution_old ALTER COLUMN id DROP IDENTITY IF EXISTS`))
	stmt, err := p.ParseAlterTable()
	if err != nil {
		t.Fatalf("ParseAlterTable failed: %v", err)
	}
	if len(stmt.Actions) != 1 {
		t.Fatalf("expected 1 action, got %d", len(stmt.Actions))
	}
	act := stmt.Actions[0]
	if act.Type != proc.AlterColumnDropIdentity || act.ColumnName != "id" || !act.IfExists {
		t.Fatalf("unexpected action: %+v", act)
	}
}

func TestParseAlterTable_AttachDetachPartition(t *testing.T) {
	p1 := proc.NewParser(proc.NewLexer(`ALTER TABLE query_execution ATTACH PARTITION query_execution_old FOR VALUES FROM ('1970-01-01') TO (date_trunc('month', current_timestamp))`))
	stmt1, err := p1.ParseAlterTable()
	if err != nil {
		t.Fatalf("ParseAlterTable ATTACH failed: %v", err)
	}
	if len(stmt1.Actions) != 1 || stmt1.Actions[0].Type != proc.AlterAttachPartition || stmt1.Actions[0].PartitionName != "query_execution_old" {
		t.Fatalf("unexpected ATTACH action: %+v", stmt1.Actions)
	}

	p2 := proc.NewParser(proc.NewLexer(`ALTER TABLE query_execution DETACH PARTITION query_execution_old`))
	stmt2, err := p2.ParseAlterTable()
	if err != nil {
		t.Fatalf("ParseAlterTable DETACH failed: %v", err)
	}
	if len(stmt2.Actions) != 1 || stmt2.Actions[0].Type != proc.AlterDetachPartition || stmt2.Actions[0].PartitionName != "query_execution_old" {
		t.Fatalf("unexpected DETACH action: %+v", stmt2.Actions)
	}
}

func TestParseIntervalUnitKeyword(t *testing.T) {
	stmt, err := proc.ParseSQL(`SELECT MAX(dateexecuted) + INTERVAL '1' SECOND FROM databasechangelog`)
	if err != nil {
		t.Fatalf("ParseSQL INTERVAL '1' SECOND failed: %v", err)
	}
	if _, ok := stmt.(*proc.GeneralSelectStmt); !ok {
		t.Fatalf("unexpected AST: %#v", stmt)
	}
}

func TestParseCreateTable_TimeZoneRawTypes(t *testing.T) {
	p := proc.NewParser(proc.NewLexer(`CREATE TABLE tz_test (id INT PRIMARY KEY, ts TIMESTAMP WITH TIME ZONE, ts2 TIMESTAMP WITHOUT TIME ZONE, tm TIME WITH TIME ZONE)`))
	stmt, err := p.ParseCreateTable()
	if err != nil {
		t.Fatalf("ParseCreateTable failed: %v", err)
	}
	if len(stmt.Columns) != 4 {
		t.Fatalf("expected 4 columns, got %d", len(stmt.Columns))
	}
	if stmt.Columns[1].RawType != "TIMESTAMPTZ" {
		t.Fatalf("expected RawType TIMESTAMPTZ, got %q", stmt.Columns[1].RawType)
	}
	if stmt.Columns[2].RawType != "TIMESTAMP" {
		t.Fatalf("expected RawType TIMESTAMP, got %q", stmt.Columns[2].RawType)
	}
	if stmt.Columns[3].RawType != "TIMETZ" {
		t.Fatalf("expected RawType TIMETZ, got %q", stmt.Columns[3].RawType)
	}
}






