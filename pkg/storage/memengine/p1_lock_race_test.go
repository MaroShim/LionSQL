package memengine

import (
	"sync"
	"testing"

	"lionsql/pkg/storage"
)

func TestMemEngine_CloseAndSaveSnapshot_NoDeadlock(t *testing.T) {
	for i := 0; i < 10; i++ {
		dir := t.TempDir()
		eng := New()
		if err := eng.OpenWithOptions(Options{
			DataDir:   dir,
			EnableRDB: true,
			EnableAOF: true,
		}); err != nil {
			t.Fatalf("OpenWithOptions failed: %v", err)
		}
		_ = eng.CreateTable(&storage.TableSchema{
			Name: "t_dl",
			Columns: []storage.Column{
				{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			},
		})

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_ = eng.SaveSnapshot()
		}()
		go func() {
			defer wg.Done()
			_ = eng.Close()
		}()
		wg.Wait()
	}
}

func TestMemEngine_CommitWALHook_NoDataRace(t *testing.T) {
	eng := New()
	_ = eng.Open("")
	defer eng.Close()

	_ = eng.CreateTable(&storage.TableSchema{
		Name: "t_wal_race",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
		},
	})

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			if i%2 == 0 {
				eng.SetWALHook(func(rec WALRecord) {})
			} else {
				eng.SetWALHook(nil)
			}
		}
	}()
	go func() {
		defer wg.Done()
		sess, _ := eng.NewSession()
		defer sess.Close()
		for i := 0; i < 50; i++ {
			tx, err := sess.BeginTx(storage.TxOptions{})
			if err != nil {
				continue
			}
			_ = tx.Insert("t_wal_race", storage.Record{"id": storage.IntValue(int64(i + 1))})
			_ = tx.Commit()
		}
	}()
	wg.Wait()
}

func TestMemEngine_AlterTable_RespectsPartialIndexFilter(t *testing.T) {
	eng := New()
	_ = eng.Open("")
	defer eng.Close()

	if err := eng.CreateTable(&storage.TableSchema{
		Name: "t_partial",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "code", Type: storage.TypeVarChar, Nullable: true},
			{Name: "active", Type: storage.TypeBool, Nullable: false},
		},
	}); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	if err := eng.CreateIndex(&storage.IndexSchema{
		Name:        "idx_partial_code",
		TableName:   "t_partial",
		Columns:     []string{"code"},
		Unique:      true,
		WhereClause: "active = true",
	}); err != nil {
		t.Fatalf("CreateIndex failed: %v", err)
	}

	sess, _ := eng.NewSession()
	defer sess.Close()
	tx, _ := sess.BeginTx(storage.TxOptions{})
	// Two inactive rows with the same code="DUP" must be allowed by partial unique index
	if err := tx.Insert("t_partial", storage.Record{
		"id": storage.IntValue(1), "code": storage.StringValue("DUP"), "active": storage.BoolValue(false),
	}); err != nil {
		t.Fatalf("insert 1 failed: %v", err)
	}
	if err := tx.Insert("t_partial", storage.Record{
		"id": storage.IntValue(2), "code": storage.StringValue("DUP"), "active": storage.BoolValue(false),
	}); err != nil {
		t.Fatalf("insert 2 failed: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit failed: %v", err)
	}

	// ALTER TABLE ADD COLUMN must NOT fail with unique constraint violation on inactive duplicate rows
	if err := eng.AlterTable("t_partial", func(s *storage.TableSchema) error {
		s.Columns = append(s.Columns, storage.Column{
			Name: "extra", Type: storage.TypeInt, Nullable: true,
		})
		return nil
	}); err != nil {
		t.Fatalf("AlterTable failed on partial index non-matching rows: %v", err)
	}
}
