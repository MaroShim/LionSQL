package backup

import (
	"bytes"
	"testing"

	"lionsql/pkg/catalog"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestBackupRestore_PreservesSequencesSynonymsAndStatistics(t *testing.T) {
	srcEng := memengine.New()
	defer srcEng.Close()
	srcCat := catalog.New(srcEng)

	if err := srcEng.CreateTable(&storage.TableSchema{
		Name: "orders_bk",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "a", Type: storage.TypeInt},
			{Name: "b", Type: storage.TypeInt},
		},
	}); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if err := srcCat.RegisterSequence(&catalog.SequenceDef{Name: "seq_orders", StartWith: 10, Current: 42, Increment: 1, HasNext: true}); err != nil {
		t.Fatalf("RegisterSequence: %v", err)
	}
	if err := srcCat.CreateSynonym(&catalog.SynonymDef{Name: "syn_orders", BaseObjectName: "orders_bk"}); err != nil {
		t.Fatalf("CreateSynonym: %v", err)
	}
	if err := srcCat.CreateStatistics(&catalog.StatisticDef{Name: "stat_ab", TableName: "orders_bk", Columns: []string{"a", "b"}}); err != nil {
		t.Fatalf("CreateStatistics: %v", err)
	}

	var buf bytes.Buffer
	if _, err := CreateBackup(&buf, srcEng, srcCat); err != nil {
		t.Fatalf("CreateBackup: %v", err)
	}

	dstEng := memengine.New()
	defer dstEng.Close()
	dstCat := catalog.New(dstEng)

	if _, err := RestoreBackup(&buf, dstEng, dstCat, RestoreOptions{}); err != nil {
		t.Fatalf("RestoreBackup: %v", err)
	}
	if len(dstCat.ListSequences()) != 1 {
		t.Fatalf("expected 1 restored sequence, got %d", len(dstCat.ListSequences()))
	}
	if len(dstCat.ListSynonyms()) != 1 {
		t.Fatalf("expected 1 restored synonym, got %d", len(dstCat.ListSynonyms()))
	}
	if len(dstCat.ListStatistics("orders_bk")) != 1 {
		t.Fatalf("expected 1 restored statistic, got %d", len(dstCat.ListStatistics("orders_bk")))
	}
}
