package execution_test

import (
	"context"
	"fmt"
	"io"
	"testing"

	"lionsql/pkg/execution"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/memengine"
)

func TestFastBloomFilter_IntKeys(t *testing.T) {
	bf := execution.NewFastBloomFilter(1000)

	// Insert 500 even numbers
	for i := 0; i < 1000; i += 2 {
		bf.AddInt(int64(i))
	}

	// Verify all inserted numbers return true (Zero false negatives)
	for i := 0; i < 1000; i += 2 {
		if !bf.MayContainInt(int64(i)) {
			t.Fatalf("expected key %d to be present in bloom filter", i)
		}
	}

	// Check odd numbers for false positives (should be very low, < 3%)
	falsePositives := 0
	totalTested := 0
	for i := 1; i < 1000; i += 2 {
		totalTested++
		if bf.MayContainInt(int64(i)) {
			falsePositives++
		}
	}

	fpRate := float64(falsePositives) / float64(totalTested)
	if fpRate > 0.05 {
		t.Fatalf("false positive rate too high: got %f (%d/%d), expected <= 0.05", fpRate, falsePositives, totalTested)
	}
}

func TestFastBloomFilter_StringKeys(t *testing.T) {
	bf := execution.NewFastBloomFilter(500)

	for i := 0; i < 200; i++ {
		bf.AddString(fmt.Sprintf("key_user_%d", i))
	}

	for i := 0; i < 200; i++ {
		if !bf.MayContainString(fmt.Sprintf("key_user_%d", i)) {
			t.Fatalf("expected string key_user_%d to be present", i)
		}
	}

	falsePositives := 0
	for i := 200; i < 1200; i++ {
		if bf.MayContainString(fmt.Sprintf("key_user_%d", i)) {
			falsePositives++
		}
	}

	fpRate := float64(falsePositives) / 1000.0
	if fpRate > 0.05 {
		t.Fatalf("string false positive rate too high: %f", fpRate)
	}
}

func TestRuntimeBloomFilterPushdown_HashJoinToSeqScan(t *testing.T) {
	eng := memengine.New()
	if err := eng.Open(""); err != nil {
		t.Fatalf("open memengine: %v", err)
	}
	defer eng.Close()

	factSchema := &storage.TableSchema{
		Name: "fact",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "k", Type: storage.TypeInt, Nullable: true},
			{Name: "sk", Type: storage.TypeVarChar},
		},
	}
	dimSchema := &storage.TableSchema{
		Name: "dim",
		Columns: []storage.Column{
			{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
			{Name: "k", Type: storage.TypeInt, Nullable: true},
			{Name: "sk", Type: storage.TypeVarChar},
		},
	}
	if err := eng.CreateTable(factSchema); err != nil {
		t.Fatalf("create fact: %v", err)
	}
	if err := eng.CreateTable(dimSchema); err != nil {
		t.Fatalf("create dim: %v", err)
	}

	sess, err := eng.NewSession()
	if err != nil {
		t.Fatalf("open session: %v", err)
	}
	defer sess.Close()
	tx, err := sess.BeginTx(storage.TxOptions{})
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	for i := 1; i <= 1000; i++ {
		skVal := storage.StringValue(fmt.Sprintf("key_%d", i))
		kVal := storage.IntValue(int64(i))
		if i == 1000 {
			kVal = storage.NullValue(storage.TypeInt)
		}
		if err := tx.Insert("fact", storage.Record{
			"id": storage.IntValue(int64(i)),
			"k":  kVal,
			"sk": skVal,
		}); err != nil {
			t.Fatalf("insert fact %d: %v", i, err)
		}
	}
	matchIDs := []int64{10, 200, 350, 777, 999}
	for idx, k := range matchIDs {
		if err := tx.Insert("dim", storage.Record{
			"id": storage.IntValue(int64(idx + 1)),
			"k":  storage.IntValue(k),
			"sk": storage.StringValue(fmt.Sprintf("key_%d", k)),
		}); err != nil {
			t.Fatalf("insert dim %d: %v", k, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}

	readTx, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin read: %v", err)
	}
	defer readTx.Rollback()

	ctx := context.Background()

	t.Run("DirectSeqScanPruning", func(t *testing.T) {
		bf := execution.NewFastBloomFilter(64)
		for _, k := range matchIDs {
			bf.AddInt(k)
		}
		scan := execution.NewSeqScanIterator(readTx, "fact", "f", factSchema)
		scan.SetRuntimeBloomFilter("f.k", bf)
		if err := scan.Open(ctx); err != nil {
			t.Fatalf("open scan: %v", err)
		}
		defer scan.Close()

		var count int
		chunk := execution.GetChunk()
		defer execution.PutChunk(chunk)
		for {
			err := scan.NextChunk(ctx, chunk)
			if err != nil && err != io.EOF {
				t.Fatalf("next chunk: %v", err)
			}
			count += chunk.Len()
			if err == io.EOF {
				break
			}
		}
		if count < len(matchIDs) || count > 50 {
			t.Fatalf("expected SeqScan with bloom filter to emit ~%d rows (<=50 with FP), got %d", len(matchIDs), count)
		}
	})

	t.Run("HashJoin_InnerIntKey_PushdownThroughFilter", func(t *testing.T) {
		leftScan := execution.NewSeqScanIterator(readTx, "fact", "f", factSchema)
		leftFilter := execution.NewFilterIterator(leftScan, "1=1")
		rightScan := execution.NewSeqScanIterator(readTx, "dim", "d", dimSchema)
		hj := execution.NewHashJoinIterator(leftFilter, rightScan, "INNER", "f.k", "d.k")
		if err := hj.Open(ctx); err != nil {
			t.Fatalf("open hj: %v", err)
		}
		defer hj.Close()

		var rows int
		chunk := execution.GetChunk()
		defer execution.PutChunk(chunk)
		for {
			err := hj.NextChunk(ctx, chunk)
			if err != nil && err != io.EOF {
				t.Fatalf("next chunk: %v", err)
			}
			rows += chunk.Len()
			if err == io.EOF {
				break
			}
		}
		if rows != len(matchIDs) {
			t.Fatalf("expected %d matched rows, got %d", len(matchIDs), rows)
		}
	})

	t.Run("HashJoin_InnerStringKey_Pushdown", func(t *testing.T) {
		leftScan := execution.NewSeqScanIterator(readTx, "fact", "f", factSchema)
		rightScan := execution.NewSeqScanIterator(readTx, "dim", "d", dimSchema)
		hj := execution.NewHashJoinIterator(leftScan, rightScan, "INNER", "f.sk", "d.sk")
		if err := hj.Open(ctx); err != nil {
			t.Fatalf("open hj: %v", err)
		}
		defer hj.Close()

		var rows int
		chunk := execution.GetChunk()
		defer execution.PutChunk(chunk)
		for {
			err := hj.NextChunk(ctx, chunk)
			if err != nil && err != io.EOF {
				t.Fatalf("next chunk: %v", err)
			}
			rows += chunk.Len()
			if err == io.EOF {
				break
			}
		}
		if rows != len(matchIDs) {
			t.Fatalf("expected %d matched string rows, got %d", len(matchIDs), rows)
		}
	})

	t.Run("HashJoin_LeftJoin_PreservesAllRows", func(t *testing.T) {
		leftScan := execution.NewSeqScanIterator(readTx, "fact", "f", factSchema)
		rightScan := execution.NewSeqScanIterator(readTx, "dim", "d", dimSchema)
		hj := execution.NewHashJoinIterator(leftScan, rightScan, "LEFT", "f.k", "d.k")
		if err := hj.Open(ctx); err != nil {
			t.Fatalf("open hj: %v", err)
		}
		defer hj.Close()

		var rows int
		chunk := execution.GetChunk()
		defer execution.PutChunk(chunk)
		for {
			err := hj.NextChunk(ctx, chunk)
			if err != nil && err != io.EOF {
				t.Fatalf("next chunk: %v", err)
			}
			rows += chunk.Len()
			if err == io.EOF {
				break
			}
		}
		if rows != 1000 {
			t.Fatalf("expected LEFT join to preserve all 1000 left rows, got %d", rows)
		}
	})

	t.Run("HashJoin_FloatAndCaseInsensitiveStrings_Pushdown", func(t *testing.T) {
		fSchema := &storage.TableSchema{
			Name: "f_flt",
			Columns: []storage.Column{
				{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
				{Name: "fv", Type: storage.TypeFloat},
				{Name: "sv", Type: storage.TypeVarChar},
			},
		}
		dSchema := &storage.TableSchema{
			Name: "d_flt",
			Columns: []storage.Column{
				{Name: "id", Type: storage.TypeInt, PrimaryKey: true},
				{Name: "fv", Type: storage.TypeFloat},
				{Name: "sv", Type: storage.TypeVarChar},
			},
		}
		if err := eng.CreateTable(fSchema); err != nil {
			t.Fatalf("create f_flt: %v", err)
		}
		if err := eng.CreateTable(dSchema); err != nil {
			t.Fatalf("create d_flt: %v", err)
		}
		wtx, err := sess.BeginTx(storage.TxOptions{})
		if err != nil {
			t.Fatalf("begin wtx: %v", err)
		}
		floats := []float64{-1e-20, 1e20, -0.0, 1.0, 42.5}
		for i, fv := range floats {
			if err := wtx.Insert("f_flt", storage.Record{
				"id": storage.IntValue(int64(i + 1)),
				"fv": storage.FloatValue(fv),
				"sv": storage.StringValue(fmt.Sprintf("AbC_%d  ", i)),
			}); err != nil {
				t.Fatalf("insert f_flt: %v", err)
			}
			if err := wtx.Insert("d_flt", storage.Record{
				"id": storage.IntValue(int64(i + 1)),
				"fv": storage.FloatValue(fv),
				"sv": storage.StringValue(fmt.Sprintf("abc_%d", i)),
			}); err != nil {
				t.Fatalf("insert d_flt: %v", err)
			}
		}
		if err := wtx.Commit(); err != nil {
			t.Fatalf("commit wtx: %v", err)
		}

		rtx, err := sess.BeginTx(storage.TxOptions{ReadOnly: true})
		if err != nil {
			t.Fatalf("begin rtx: %v", err)
		}
		defer rtx.Rollback()

		// Float join key pushdown
		hjFloat := execution.NewHashJoinIterator(
			execution.NewSeqScanIterator(rtx, "f_flt", "f", fSchema),
			execution.NewSeqScanIterator(rtx, "d_flt", "d", dSchema),
			"INNER", "f.fv", "d.fv",
		)
		if err := hjFloat.Open(ctx); err != nil {
			t.Fatalf("open hjFloat: %v", err)
		}
		defer hjFloat.Close()
		var floatRows int
		ch := execution.GetChunk()
		defer execution.PutChunk(ch)
		for {
			err := hjFloat.NextChunk(ctx, ch)
			if err != nil && err != io.EOF {
				t.Fatalf("next float chunk: %v", err)
			}
			floatRows += ch.Len()
			if err == io.EOF {
				break
			}
		}
		if floatRows != len(floats) {
			t.Fatalf("expected %d float matched rows, got %d", len(floats), floatRows)
		}

		// Case-insensitive + trailing-space string join key pushdown
		hjStr := execution.NewHashJoinIterator(
			execution.NewSeqScanIterator(rtx, "f_flt", "f", fSchema),
			execution.NewSeqScanIterator(rtx, "d_flt", "d", dSchema),
			"INNER", "f.sv", "d.sv",
		)
		if err := hjStr.Open(ctx); err != nil {
			t.Fatalf("open hjStr: %v", err)
		}
		defer hjStr.Close()
		var strRows int
		for {
			err := hjStr.NextChunk(ctx, ch)
			if err != nil && err != io.EOF {
				t.Fatalf("next str chunk: %v", err)
			}
			strRows += ch.Len()
			if err == io.EOF {
				break
			}
		}
		if strRows != len(floats) {
			t.Fatalf("expected %d string matched rows, got %d", len(floats), strRows)
		}
	})
}
