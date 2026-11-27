package memengine

import (
	"fmt"
	"sync"
	"testing"

	"lionsql/pkg/storage"
)

func TestConcurrentAlterTableAndCommit_Race(t *testing.T) {
	eng := New()
	sch := &storage.TableSchema{
		Name: "t_race_audit",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "val", Type: storage.TypeInt, Nullable: true},
		},
	}
	if err := eng.CreateTable(sch); err != nil {
		t.Fatalf("CreateTable failed: %v", err)
	}

	stopCh := make(chan struct{})
	var wg sync.WaitGroup

	// Workers committing rows
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(wID int) {
			defer wg.Done()
			step := 0
			for {
				select {
				case <-stopCh:
					return
				default:
				}
				step++
				sess, err := eng.NewSession()
				if err != nil {
					return
				}
				tx, err := sess.BeginTx(storage.TxOptions{})
				if err != nil {
					sess.Close()
					continue
				}
				_ = tx.Insert("t_race_audit", storage.Record{
					"id":  storage.IntValue(int64(wID*100000 + step)),
					"val": storage.IntValue(int64(step)),
				})
				_ = tx.Commit()
				sess.Close()
			}
		}(i)
	}

	// Concurrently alter table
	for c := 0; c < 10; c++ {
		colName := fmt.Sprintf("extra_%d", c)
		_ = eng.AddColumn("t_race_audit", &storage.Column{
			Name:     colName,
			Type:     storage.TypeInt,
			Nullable: true,
		})
	}

	close(stopCh)
	wg.Wait()
}
