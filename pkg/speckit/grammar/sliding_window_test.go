package grammar

import (
	"math/rand"
	"strings"
	"testing"
)

func TestGenerateSlidingWindowDualityPair_NoAmbiguousPKOrderBy(t *testing.T) {
	tbl := TableSchema{
		Name: "t_no_num",
		Columns: []ColumnDef{
			{Name: "id", Type: TypeInt, IsPK: true},
			{Name: "c1", Type: TypeVarChar},
		},
	}

	rng := rand.New(rand.NewSource(1))
	pair := GenerateSlidingWindowDualityPair(rng, tbl)

	if strings.Contains(pair.QueryA, "ORDER BY id ASC;") {
		t.Fatalf("QueryA has ambiguous bare ORDER BY id ASC when pk is projected twice: %s", pair.QueryA)
	}
	if !strings.Contains(pair.QueryA, "ORDER BY t1.id ASC;") {
		t.Fatalf("expected QueryA to qualify ORDER BY with t1.id ASC, got: %s", pair.QueryA)
	}
}

func TestGenerateWindowFunctionDualityPair_SkipsNonAssociativeFloat(t *testing.T) {
	tbl := TableSchema{
		Name: "sp_pg_0_p",
		Columns: []ColumnDef{
			{Name: "id", Type: TypeInt, IsPK: true},
			{Name: "c1", Type: TypeBit},
			{Name: "c3", Type: TypeFloat},
		},
	}

	for seed := int64(0); seed < 20; seed++ {
		rng := rand.New(rand.NewSource(seed))
		pair := GenerateWindowFunctionDualityPair(rng, tbl)
		if strings.Contains(pair.QueryA, "SUM(c3)") {
			t.Fatalf("seed %d: QueryA should not generate unordered SUM(float) over partition due to non-associative IEEE-754 summation: %s", seed, pair.QueryA)
		}
	}
}
