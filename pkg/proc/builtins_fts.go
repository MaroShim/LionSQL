package proc

import (
	"strings"

	"lionsql/pkg/sqlutil"
	"lionsql/pkg/storage"
)

func isFTSBuiltin(upper string) bool {
	switch upper {
	case "TO_TSVECTOR", "SETWEIGHT", "TO_TSQUERY", "PLAINTO_TSQUERY",
		"PHRASETO_TSQUERY", "WEBSEARCH_TO_TSQUERY",
		"TS_RANK", "TS_RANK_CD", "TS_HEADLINE", "ARRAY_TO_STRING", "NUMNODE", "UNACCENT", "F_UNACCENT":
		return true
	}
	return false
}

func evalFTSBuiltin(upper string, args []storage.Value) (storage.Value, error) {
	switch upper {
	case "TO_TSVECTOR":
		if len(args) == 0 || args[len(args)-1].IsNull {
			return storage.NullValue(storage.TypeVarChar), nil
		}
		text := args[len(args)-1].String()
		return storage.StringValue(sqlutil.ToTSVector(text)), nil

	case "SETWEIGHT":
		if len(args) < 2 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar), nil
		}
		tsv := args[0].String()
		w := "D"
		if !args[1].IsNull {
			w = args[1].String()
		}
		return storage.StringValue(sqlutil.SetWeight(tsv, w)), nil

	case "TO_TSQUERY":
		if len(args) == 0 || args[len(args)-1].IsNull {
			return storage.NullValue(storage.TypeVarChar), nil
		}
		return storage.StringValue(sqlutil.ToTSQuery(args[len(args)-1].String())), nil

	case "PLAINTO_TSQUERY", "WEBSEARCH_TO_TSQUERY":
		if len(args) == 0 || args[len(args)-1].IsNull {
			return storage.NullValue(storage.TypeVarChar), nil
		}
		return storage.StringValue(sqlutil.PlainToTSQuery(args[len(args)-1].String())), nil

	case "PHRASETO_TSQUERY":
		if len(args) == 0 || args[len(args)-1].IsNull {
			return storage.NullValue(storage.TypeVarChar), nil
		}
		return storage.StringValue(sqlutil.PhraseToTSQuery(args[len(args)-1].String())), nil

	case "TS_RANK", "TS_RANK_CD":
		if len(args) < 2 || args[0].IsNull || args[1].IsNull {
			return storage.FloatValue(0.0), nil
		}
		score := sqlutil.TSRank(args[0].String(), args[1].String())
		return storage.FloatValue(score), nil

	case "TS_HEADLINE":
		if len(args) < 2 {
			return storage.NullValue(storage.TypeVarChar), nil
		}
		var docVal, qVal storage.Value
		var opts string
		switch len(args) {
		case 2:
			docVal, qVal = args[0], args[1]
		case 3:
			if !args[2].IsNull && strings.Contains(args[2].String(), "=") {
				docVal, qVal = args[0], args[1]
				opts = args[2].String()
			} else {
				docVal, qVal = args[1], args[2]
			}
		default:
			docVal, qVal = args[1], args[2]
			if !args[3].IsNull {
				opts = args[3].String()
			}
		}
		if docVal.IsNull {
			return storage.NullValue(storage.TypeVarChar), nil
		}
		qStr := ""
		if !qVal.IsNull {
			qStr = qVal.String()
		}
		return storage.StringValue(sqlutil.TSHeadline(docVal.String(), qStr, opts)), nil

	case "NUMNODE":
		if len(args) == 0 || args[0].IsNull {
			return storage.IntValue(0), nil
		}
		return storage.IntValue(sqlutil.TSQueryNumNode(args[0].String())), nil

	case "UNACCENT", "F_UNACCENT":
		if len(args) == 0 || args[len(args)-1].IsNull {
			return storage.NullValue(storage.TypeVarChar), nil
		}
		return storage.StringValue(args[len(args)-1].String()), nil

	case "ARRAY_TO_STRING":
		if len(args) < 2 || args[0].IsNull {
			return storage.NullValue(storage.TypeVarChar), nil
		}
		delim := ""
		if !args[1].IsNull {
			delim = args[1].String()
		}
		return storage.StringValue(sqlutil.ArrayToString(args[0].String(), delim)), nil
	}
	return storage.NullValue(storage.TypeUnknown), nil
}
