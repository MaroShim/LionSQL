package engine

import (
	"strings"

	"lionsql/pkg/catalog"
	"lionsql/pkg/catalog/virtual"
	"lionsql/pkg/proc"
	"lionsql/pkg/sqlutil"
)

// IsVirtualCatalogQuery reports whether query targets a virtual system catalog table,
// a virtual catalog join, or a catalog-registered SQL view.
func IsVirtualCatalogQuery(query string, qc proc.QueryCharacteristics, cat *catalog.Catalog) bool {
	for _, tbl := range qc.TargetTables {
		if virtual.IsVirtualTable(tbl) {
			return true
		}
		if cat != nil {
			if v, err := cat.GetView(tbl); err == nil && v != nil {
				return true
			}
			if idx := strings.LastIndex(tbl, "."); idx != -1 {
				if v, err := cat.GetView(tbl[idx+1:]); err == nil && v != nil {
					return true
				}
			}
		}
	}
	return virtual.IsVirtualCatalogJoinQuery(query)
}

// CanCompileToVDBE is the canonical single-source-of-truth eligibility guard shared by
// PGWire and TDS to decide whether an ad-hoc query may execute via VDBE bytecode or
// must route through the Coordinator SQL/CBO/CTE engine.
func CanCompileToVDBE(query string, qc proc.QueryCharacteristics, cat *catalog.Catalog) bool {
	if qc.StatementType == "TX" {
		return false
	}
	if IsVirtualCatalogQuery(query, qc, cat) {
		return false
	}
	if qc.HasReturning || qc.HasOutput || qc.HasOnConflict {
		return false
	}
	if sqlutil.HasPrefixKeyword(StripLeadingComments(query), "WITH") {
		return false
	}
	if qc.HasJoin || qc.HasSubquery || qc.HasDerivedTable {
		return false
	}
	if sqlutil.ContainsKeyword(query, "DISTINCT", true) &&
		(sqlutil.ContainsKeyword(query, "LIMIT", true) || sqlutil.ContainsKeyword(query, "OFFSET", true) || sqlutil.ContainsKeyword(query, "TOP", true)) {
		return false
	}
	return true
}

// CanCompileToVDBEQuery tokenizes query and evaluates CanCompileToVDBE.
func CanCompileToVDBEQuery(query string, cat *catalog.Catalog) bool {
	qc, tokens := proc.TokenizeWithCharacteristics(query)
	proc.PutTokenBuffer(tokens)
	return CanCompileToVDBE(query, qc, cat)
}
