package execution

import (
	"math"
	"testing"

	"lionsql/pkg/proc"
	"lionsql/pkg/storage"
)

func FuzzEvalBoundaries(f *testing.F) {
	f.Add(int64(0), int64(0), 0.0, 0.0, uint8(0))
	f.Add(int64(math.MinInt64), int64(-1), 1e20, -1e20, uint8(1))
	f.Add(int64(math.MaxInt64), int64(1), math.NaN(), math.Inf(1), uint8(2))
	f.Add(int64(math.MaxInt64), int64(2), math.Inf(-1), 1e-300, uint8(3))
	f.Add(int64(42), int64(0), float64(math.MaxInt64), float64(math.MinInt64), uint8(4))

	ops := []proc.TokenType{
		proc.TokenPlus,
		proc.TokenMinus,
		proc.TokenAsterisk,
		proc.TokenSlash,
		proc.TokenPercent,
		proc.TokenEq,
		proc.TokenNeq,
		proc.TokenLt,
		proc.TokenLte,
		proc.TokenGt,
		proc.TokenGte,
	}

	f.Fuzz(func(t *testing.T, ai, bi int64, af, bf float64, mode uint8) {
		op := ops[int(mode)%len(ops)]
		var left, right proc.Expr
		switch mode % 4 {
		case 0:
			left = &proc.LiteralExpr{Val: storage.IntValue(ai)}
			right = &proc.LiteralExpr{Val: storage.IntValue(bi)}
		case 1:
			left = &proc.LiteralExpr{Val: storage.FloatValue(af)}
			right = &proc.LiteralExpr{Val: storage.FloatValue(bf)}
		case 2:
			left = &proc.LiteralExpr{Val: storage.IntValue(ai)}
			right = &proc.LiteralExpr{Val: storage.FloatValue(bf)}
		default:
			left = &proc.LiteralExpr{Val: storage.FloatValue(af)}
			right = &proc.LiteralExpr{Val: storage.IntValue(bi)}
		}
		expr := &proc.BinaryExpr{Left: left, Op: op, Right: right}
		_, _ = evalTupleBinaryExpr(Tuple{}, expr)
	})
}
