//go:build cgo && wiredtiger

package wiredtiger

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"lionsql/pkg/storage"
)

// TestWT_LockHierarchy_SessMuIsLeaf enforces [RULE:LockHierarchy]:
// WTSession.mu must remain a strict leaf lock relative to Engine.mu, Engine.schemaEpochLock,
// and WTTx catalog/FK helpers (which may acquire Engine.mu). Because DDL paths such as
// DropTable/TruncateTables/AlterTable call evictAllCursors (WTSession.mu) while holding
// Engine.mu, acquiring Engine.mu or calling GetTable/FK checks while holding sess.mu
// creates an AB-BA deadlock.
func TestWT_LockHierarchy_SessMuIsLeaf(t *testing.T) {
	fset := token.NewFileSet()
	path := filepath.Join(".", "wt_engine.go")
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}

	forbiddenCallee := map[string]bool{
		"GetTable":                               true,
		"getTableLocked":                         true,
		"checkForeignKeyLocked":                  true,
		"checkReferencingFKsOnDeleteLocked":      true,
		"checkReferencingFKsOnDeleteWithDepthLocked": true,
	}

	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		// Inspect top-level statements sequentially: once a sess.mu lock is acquired
		// in a function body, no subsequent statement in that scope may call a
		// forbidden Engine.mu/FK helper or access schemaEpochLock / engine.mu.
		sessLocked := false
		for _, stmt := range fn.Body.List {
			if stmtAcquiresSessMu(stmt) {
				sessLocked = true
				continue
			}
			if stmtReleasesSessMu(stmt) {
				sessLocked = false
				continue
			}
			if !sessLocked {
				continue
			}
			ast.Inspect(stmt, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if forbiddenCallee[sel.Sel.Name] {
					pos := fset.Position(call.Pos())
					t.Errorf("%s:%d: %s calls %s while sess.mu is held (violates Engine.mu -> WTSession.mu lock hierarchy)",
						filepath.Base(pos.Filename), pos.Line, fn.Name.Name, sel.Sel.Name)
				}
				if xSel, ok := sel.X.(*ast.SelectorExpr); ok {
					if xSel.Sel.Name == "schemaEpochLock" || (xSel.Sel.Name == "mu" && exprContainsIdent(xSel.X, "engine")) {
						pos := fset.Position(call.Pos())
						t.Errorf("%s:%d: %s locks %s.%s while sess.mu is held (violates Engine.mu -> WTSession.mu lock hierarchy)",
							filepath.Base(pos.Filename), pos.Line, fn.Name.Name, xSel.Sel.Name, sel.Sel.Name)
					}
				}
				return true
			})
		}
	}
}

func stmtAcquiresSessMu(stmt ast.Stmt) bool {
	found := false
	ast.Inspect(stmt, func(n ast.Node) bool {
		if _, isDefer := n.(*ast.DeferStmt); isDefer {
			return false
		}
		if _, isFuncLit := n.(*ast.FuncLit); isFuncLit {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if sel.Sel.Name == "lockSess" {
			found = true
			return false
		}
		if sel.Sel.Name == "Lock" {
			if isSessMuExpr(sel.X) {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

func stmtReleasesSessMu(stmt ast.Stmt) bool {
	found := false
	ast.Inspect(stmt, func(n ast.Node) bool {
		if _, isDefer := n.(*ast.DeferStmt); isDefer {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if sel.Sel.Name == "unlockSess" {
			found = true
			return false
		}
		if sel.Sel.Name == "Unlock" && isSessMuExpr(sel.X) {
			found = true
			return false
		}
		return true
	})
	return found
}

func isSessMuExpr(expr ast.Expr) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "mu" {
		return false
	}
	if id, ok := sel.X.(*ast.Ident); ok {
		return id.Name == "s" || strings.Contains(strings.ToLower(id.Name), "sess")
	}
	if inner, ok := sel.X.(*ast.SelectorExpr); ok {
		return inner.Sel.Name == "sess"
	}
	return false
}

func exprContainsIdent(expr ast.Expr, name string) bool {
	found := false
	ast.Inspect(expr, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && id.Name == name {
			found = true
			return false
		}
		return true
	})
	return found
}

// TestWT_LockHierarchy_ConcurrentDDL_FK_Cursor_NoDeadlock hammers concurrent
// FK-cascading DML (Insert/Update/Delete), WTCursor scans, and DDL (Create/Truncate/Drop)
// to verify zero AB-BA deadlocks and zero self-deadlocks across Engine.mu and WTSession.mu.
func TestWT_LockHierarchy_ConcurrentDDL_FK_Cursor_NoDeadlock(t *testing.T) {
	eng := New()
	if err := eng.Open(t.TempDir()); err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = eng.Close() }()

	parentSchema := &storage.TableSchema{
		Name: "lh_parent",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "val", Type: storage.TypeVarChar},
		},
	}
	childSchema := &storage.TableSchema{
		Name: "lh_child",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "pid", Type: storage.TypeInt},
			{Name: "note", Type: storage.TypeVarChar},
		},
		Indexes: []storage.IndexSchema{
			{Name: "idx_lh_child_pid", Columns: []string{"pid"}},
		},
		ForeignKeys: []storage.ForeignKeySchema{
			{
				Name:         "fk_lh_child_parent",
				ChildColumns: []string{"pid"},
				ParentTable:  "lh_parent",
				ParentColumns: []string{"id"},
				OnDelete:      storage.ActionCascade,
			},
		},
	}
	if err := eng.CreateTable(parentSchema); err != nil {
		t.Fatalf("CreateTable parent: %v", err)
	}
	if err := eng.CreateTable(childSchema); err != nil {
		t.Fatalf("CreateTable child: %v", err)
	}

	stop := make(chan struct{})
	worker1Done := make(chan struct{})
	var wg sync.WaitGroup

	// Worker 1: FK Insert / Update / Cascade Delete (deterministic iteration bound)
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(worker1Done)
		sess, err := eng.NewSession()
		if err != nil {
			return
		}
		defer func() { _ = sess.Close() }()
		for i := 1; i <= 200; i++ {
			tx, err := sess.BeginTx(storage.TxOptions{})
			if err != nil {
				continue
			}
			pid := int64((i % 20) + 1)
			_ = tx.Insert("lh_parent", storage.Record{
				"id":  storage.IntValue(pid),
				"val": storage.StringValue(fmt.Sprintf("p-%d", i)),
			})
			_ = tx.Insert("lh_child", storage.Record{
				"id":   storage.IntValue(int64(i)),
				"pid":  storage.IntValue(pid),
				"note": storage.StringValue(fmt.Sprintf("c-%d", i)),
			})
			_ = tx.Update("lh_child", storage.IntValue(int64(i)), storage.Record{
				"note": storage.StringValue(fmt.Sprintf("u-%d", i)),
			})
			if i%5 == 0 {
				_ = tx.Delete("lh_parent", storage.IntValue(pid))
			}
			_ = tx.Commit()
		}
	}()

	// Worker 2: Concurrent Scan + WTCursor iteration
	wg.Add(1)
	go func() {
		defer wg.Done()
		sess, err := eng.NewSession()
		if err != nil {
			return
		}
		defer func() { _ = sess.Close() }()
		for {
			select {
			case <-stop:
				return
			default:
			}
			tx, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
			if err != nil {
				continue
			}
			if cur, err := tx.Scan("lh_child"); err == nil {
				for n := 0; n < 10 && cur.Next(); n++ {
					_, _ = cur.Row()
				}
				_ = cur.Close()
			}
			_ = tx.Rollback()
		}
	}()

	// Worker 3: Concurrent DDL (Create / Truncate / Drop) acquiring Engine.mu -> evictAllCursors
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			tblName := fmt.Sprintf("lh_ddl_%d", i%3)
			_ = eng.CreateTable(&storage.TableSchema{
				Name: tblName,
				Columns: []storage.Column{
					{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
				},
			})
			_ = eng.TruncateTables([]string{tblName}, false)
			_ = eng.DropTable(tblName)
		}
	}()

	select {
	case <-worker1Done:
	case <-time.After(10 * time.Second):
		close(stop)
		t.Fatal("deadlock detected: FK/DML worker did not complete 200 iterations within 10s")
	}
	close(stop)

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("deadlock detected: workers did not finish within 10s")
	}
}
