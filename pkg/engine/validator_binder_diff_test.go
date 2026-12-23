package engine_test

import (
	"strings"
	"testing"

	"lionsql/pkg/engine"
	"lionsql/pkg/planner"
	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
)

func setupDiffTestSchemas() map[string]*storage.TableSchema {
	return map[string]*storage.TableSchema{
		"users": {
			Name: "users",
			Columns: []storage.Column{
				{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
				{Name: "name", Type: storage.TypeVarChar},
				{Name: "age", Type: storage.TypeInt},
			},
		},
		"orders": {
			Name: "orders",
			Columns: []storage.Column{
				{Name: "order_id", Type: storage.TypeInt, PrimaryKey: true},
				{Name: "user_id", Type: storage.TypeInt},
				{Name: "item_id", Type: storage.TypeInt},
				{Name: "amount", Type: storage.TypeFloat},
			},
		},
		"items": {
			Name: "items",
			Columns: []storage.Column{
				{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
				{Name: "label", Type: storage.TypeVarChar},
			},
		},
	}
}

func collectSchemasForQueryInfo(qInfo *planner.QueryInfo, catalog map[string]*storage.TableSchema) []*storage.TableSchema {
	var out []*storage.TableSchema
	if qInfo == nil {
		return out
	}
	base := strings.ToLower(strings.Trim(qInfo.TableName, "[]\"`"))
	if sch, ok := catalog[base]; ok {
		out = append(out, sch)
	}
	var walkJoins func(joins []*planner.JoinInfo)
	walkJoins = func(joins []*planner.JoinInfo) {
		for _, j := range joins {
			tbl := strings.ToLower(strings.Trim(j.Table, "[]\"`"))
			if sch, ok := catalog[tbl]; ok {
				out = append(out, sch)
			}
			if len(j.Nested) > 0 {
				walkJoins(j.Nested)
			}
		}
	}
	if len(qInfo.Joins) > 0 {
		walkJoins(qInfo.Joins)
	} else if qInfo.Join != nil {
		walkJoins([]*planner.JoinInfo{qInfo.Join})
	}
	return out
}

// TestDifferential_ValidateSelectScope_Vs_Binder compares the legacy QueryInfo-based
// ValidateSelectScope against the AST-based Binder.BindSelect across semantic edge cases
// recommended in the 2026-12-22 Binder/Validator review (Section 6).
func TestDifferential_ValidateSelectScope_Vs_Binder(t *testing.T) {
	catalog := setupDiffTestSchemas()

	cases := []struct {
		name      string
		sql       string
		wantValid bool
		// knownDiffReason documents intentional scope/architecture differences where
		// ValidateSelectScope and Binder.BindSelect are expected to diverge today.
		knownDiffReason string
	}{
		// 1. Qualified Alias
		{
			name:      "qualified_alias_in_join_order_by",
			sql:       `SELECT u.id AS uid, o.amount FROM users u JOIN orders o ON u.id = o.user_id ORDER BY uid;`,
			wantValid: true,
		},
		// 2. Ambiguous Column
		{
			name:      "ambiguous_unqualified_column_in_join_rejected",
			sql:       `SELECT id FROM users u JOIN items i ON u.id = i.id;`,
			wantValid: false,
		},
		{
			name:      "qualified_column_in_join_accepted",
			sql:       `SELECT u.id FROM users u JOIN items i ON u.id = i.id;`,
			wantValid: true,
		},
		// 3. ORDER BY Projection Alias & DISTINCT
		{
			name:      "order_by_projection_alias_accepted",
			sql:       `SELECT u.id AS x FROM users u ORDER BY x;`,
			wantValid: true,
		},
		{
			name:      "distinct_order_by_non_projected_rejected",
			sql:       `SELECT DISTINCT u.name FROM users u ORDER BY u.id;`,
			wantValid: false,
		},
		// 4. GROUP BY
		{
			name:      "group_by_valid_aggregate",
			sql:       `SELECT u.id, COUNT(*) FROM users u GROUP BY u.id;`,
			wantValid: true,
		},
		{
			name:            "group_by_unaggregated_column_rejected",
			sql:             `SELECT u.id, u.name FROM users u GROUP BY u.id;`,
			wantValid:       false,
			knownDiffReason: "ValidateSelectScope checks HAVING-only projections but does not run ValidateProjectionUnderGroupBy",
		},
		// 5. Correlated Subquery
		{
			name:      "correlated_exists_valid",
			sql:       `SELECT u.id FROM users u WHERE EXISTS (SELECT 1 FROM orders o WHERE o.user_id = u.id);`,
			wantValid: true,
		},
		{
			name:      "correlated_exists_ghost_column_rejected",
			sql:       `SELECT u.id FROM users u WHERE EXISTS (SELECT 1 FROM orders o WHERE o.user_id = u.ghost);`,
			wantValid: false,
			knownDiffReason: "ValidateSelectScope only validates flat QueryInfo clauses without recursive EXISTS subquery AST",
		},
		// 6. Nested JOIN
		{
			name:      "nested_join_three_tables_valid",
			sql:       `SELECT u.id, o.order_id, i.id FROM users u JOIN (orders o JOIN items i ON o.item_id = i.id) ON u.id = o.user_id;`,
			wantValid: true,
		},
		// 7. Aggregate + Window mixed
		{
			name:      "aggregate_and_window_mixed_valid",
			sql:       `SELECT u.id, COUNT(*), SUM(COUNT(*)) OVER () FROM users u GROUP BY u.id;`,
			wantValid: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Path A: Planner.ParseSelect -> ValidateSelectScope (Prepared SELECT path)
			p := planner.NewPlanner()
			qInfo, parseErr := p.ParseSelect(tc.sql)
			var scopeErr error
			if parseErr != nil {
				scopeErr = parseErr
			} else if qInfo != nil && qInfo.Err != nil {
				scopeErr = qInfo.Err
			} else {
				schemas := collectSchemasForQueryInfo(qInfo, catalog)
				scopeErr = engine.ValidateSelectScope(qInfo, schemas)
			}

			// Path B: proc.ParseSQL -> Binder.BindSelect (AST Binder path)
			parsed, astErr := proc.ParseSQL(tc.sql)
			var bindErr error
			if astErr != nil {
				bindErr = astErr
			} else if sel, ok := parsed.(*proc.GeneralSelectStmt); !ok {
				t.Fatalf("ParseSQL(%q) returned %T, want *proc.GeneralSelectStmt", tc.sql, parsed)
			} else {
				b := planner.NewBinder(catalog)
				_, bindErr = b.BindSelect(sel)
			}

			scopeValid := scopeErr == nil
			bindValid := bindErr == nil

			// Binder must always match expected ground-truth validity
			if bindValid != tc.wantValid {
				t.Fatalf("Binder.BindSelect valid=%v (err=%v), want valid=%v for %q",
					bindValid, bindErr, tc.wantValid, tc.sql)
			}

			if tc.knownDiffReason != "" {
				t.Logf("documented differential gap (%s): ValidateSelectScope err=%v, Binder err=%v",
					tc.knownDiffReason, scopeErr, bindErr)
				return
			}

			if scopeValid != bindValid {
				t.Fatalf("differential mismatch for %q: ValidateSelectScope valid=%v (err=%v) vs Binder valid=%v (err=%v)",
					tc.sql, scopeValid, scopeErr, bindValid, bindErr)
			}
		})
	}
}
