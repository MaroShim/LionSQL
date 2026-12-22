package virtual

// containsFold returns true if s contains substr (case-insensitive for ASCII).
// It does not allocate memory on the heap.
func containsFold(s, substr string) bool {
	if len(substr) == 0 {
		return true
	}
	if len(s) < len(substr) {
		return false
	}
	firstLower := substr[0]
	firstUpper := substr[0]
	if firstLower >= 'a' && firstLower <= 'z' {
		firstUpper = firstLower - ('a' - 'A')
	} else if firstUpper >= 'A' && firstUpper <= 'Z' {
		firstLower = firstUpper + ('a' - 'A')
	}

	limit := len(s) - len(substr)
	for i := 0; i <= limit; i++ {
		c := s[i]
		if c == firstLower || c == firstUpper {
			match := true
			for j := 1; j < len(substr); j++ {
				sc := s[i+j]
				tc := substr[j]
				if sc == tc {
					continue
				}
				if sc >= 'a' && sc <= 'z' {
					sc -= 'a' - 'A'
				}
				if tc >= 'a' && tc <= 'z' {
					tc -= 'a' - 'A'
				}
				if sc != tc {
					match = false
					break
				}
			}
			if match {
				return true
			}
		}
	}
	return false
}

// hasCatalogCandidate quickly checks if sql contains any catalog prefix ("sys.", "pg_", "information_schema.")
// case-insensitively without heap allocations.
func hasCatalogCandidate(sql string) bool {
	return containsFold(sql, "sys.") || containsFold(sql, "[sys].") || containsFold(sql, "\"sys\".") ||
		containsFold(sql, "pg_") || containsFold(sql, "[pg_") ||
		containsFold(sql, "information_schema.") || containsFold(sql, "[information_schema].") || containsFold(sql, "\"information_schema\".") ||
		containsFold(sql, "fn_helpcollations") || containsFold(sql, "server_triggers") ||
		containsFold(sql, "database_service_objectives") || containsFold(sql, "database_scoped_configurations")
}

// IsVirtualCatalogJoinQuery returns true if the SQL query matches a known virtual catalog cross-join query pattern.
func IsVirtualCatalogJoinQuery(sql string) bool {
	// Zero-alloc fast-path: reject non-catalog queries before string allocation.
	if !hasCatalogCandidate(sql) {
		return false
	}

	info := inspectCatalogSQL(sql)
	if len(info.tables) > 0 {
		hasVirtual := false
		for t := range info.tables {
			if IsVirtualTable(t) {
				hasVirtual = true
				break
			}
		}
		if !hasVirtual {
			return false
		}
	}

	if info.HasTable("SYS.COLUMNS", "SYS.ALL_COLUMNS") && (info.hasJoin || info.HasTable("SYS.TYPES", "SYS.TABLES") || info.HasIdent("SYS.TYPES", "SYS.TABLES")) {
		return true
	}
	if info.HasTable("SYS.INDEXES") && (info.hasJoin || info.HasTable("SYS.TABLES", "SYS.INDEX_COLUMNS", "SYS.COLUMNS", "SYS.DATA_SPACES") || info.HasEq("IS_PRIMARY_KEY", "1") || info.HasEq("IS_PRIMARY_KEY", "0")) {
		return true
	}
	if info.HasTable(
		"SYS.INDEX_COLUMNS", "SYS.KEY_CONSTRAINTS", "SYS.FOREIGN_KEYS",
		"SYS.CHECK_CONSTRAINTS", "SYS.DEFAULT_CONSTRAINTS", "SYS.STATS",
		"SYS.TRIGGERS", "SYS.SERVER_TRIGGERS", "SERVER_TRIGGERS",
		"DATABASE_SERVICE_OBJECTIVES", "DATABASE_SCOPED_CONFIGURATIONS",
		"SYS.ALL_OBJECTS", "SYS.SYSCOMMENTS", "SYS.SQL_MODULES",
		"SYS.ALL_SQL_MODULES", "SYS.SYSTEM_SQL_MODULES", "SYS.PROCEDURES",
		"SYS.ALL_PARAMETERS",
	) || info.HasIdent("FN_HELPCOLLATIONS") {
		return true
	}
	if info.HasTable("INFORMATION_SCHEMA.REFERENTIAL_CONSTRAINTS") && (info.hasJoin || info.HasIdent("SCHEMANAME")) {
		return true
	}
	if info.HasTable("SYS.PARAMETERS") && info.hasJoin {
		return true
	}
	if info.HasTable("SYS.TABLES") && (info.hasJoin || info.HasIdent("TABLEROWCOUNT", "OBJECTCOMMENT") || info.HasTable("SYS.SCHEMAS")) {
		return true
	}
	if info.HasTable("SYS.OBJECTS") && (info.hasJoin || info.HasIdent("TRIGGERNAME", "CODETEXT") || info.HasTable("SYS.SCHEMAS") || info.HasEq("TYPE", "TR")) {
		return true
	}
	if info.HasTable("INFORMATION_SCHEMA.COLUMNS") && info.HasTable("SYS.COMPUTED_COLUMNS") {
		return true
	}
	if info.HasTable("INFORMATION_SCHEMA.COLUMNS") && info.HasTable("INFORMATION_SCHEMA.TABLES") {
		return true
	}
	if info.HasTable("INFORMATION_SCHEMA.TABLES") && info.HasTable("PG_CLASS") {
		return true
	}
	if info.HasTable("PG_CONSTRAINT") && (info.hasJoin || info.HasIdent("UNNEST", "SRC_TBL", "CONKEY", "CONFRELID", "HAS_AUTO_INCREMENT")) {
		return true
	}
	if info.HasTable("PG_INDEX") && (info.hasJoin || info.HasTable("PG_NAMESPACE") || info.HasIdent("INDEX_NAME", "INDKEY", "INDRELID", "INDEXRELID")) {
		return true
	}
	if info.HasTable("PG_TRIGGER") && info.hasJoin {
		return true
	}
	if info.HasTable("PG_CLASS") && (info.HasTable("PG_NAMESPACE") || info.HasIdent("VIEW_DEFS", "RELNAMESPACE")) {
		return true
	}
	if info.HasTable("PG_PROC") && info.HasTable("PG_NAMESPACE") {
		return true
	}
	if info.HasTable("PG_ATTRIBUTE") && (info.hasJoin || info.HasTable("PG_CLASS") || info.HasIdent("REGCLASS")) {
		return true
	}
	if info.HasTable("PG_SHDESCRIPTION", "PG_CONVERSION") {
		return true
	}
	return false
}

// RouteRule defines a single table-driven dispatch entry for virtual catalog queries.
type RouteRule struct {
	Name    string
	Match   func(info *catalogQueryInfo) bool
	Handler func(src Source, sql string) (*Result, error)
}

// catalogRouteTable is the authoritative, static dispatch table for virtual catalog queries.
// Rules are evaluated with deterministic priority: most specific compound signatures first,
// general fallbacks last.
var catalogRouteTable = []RouteRule{
	// --- Microsoft SQL Server (sys.* / INFORMATION_SCHEMA) ---
	{
		Name: "MSSQL_FnHelpCollations",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasIdent("FN_HELPCOLLATIONS")
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execFnHelpCollations(sql)
		},
	},
	{
		Name: "MSSQL_XORMGetIndexes",
		Match: func(info *catalogQueryInfo) bool {
			fromCols := info.HasFromTable("SYS.COLUMNS", "SYS.ALL_COLUMNS")
			return !fromCols && info.HasIdent("OBJECT_NAME") && info.HasTable("SYS.INDEXES") && info.HasTable("SYS.INDEX_COLUMNS") && info.HasTable("SYS.COLUMNS")
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execXORMIndexes(src, sql)
		},
	},
	{
		Name: "MSSQL_SysIndexesPrimary",
		Match: func(info *catalogQueryInfo) bool {
			fromCols := info.HasFromTable("SYS.COLUMNS", "SYS.ALL_COLUMNS")
			return !fromCols && info.HasTable("SYS.INDEXES") && info.HasEq("IS_PRIMARY_KEY", "1")
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execSysIndexesPrimaryKey(src, sql)
		},
	},
	{
		Name: "MSSQL_SysIndexesSecondary",
		Match: func(info *catalogQueryInfo) bool {
			fromCols := info.HasFromTable("SYS.COLUMNS", "SYS.ALL_COLUMNS")
			return !fromCols && info.HasTable("SYS.INDEXES") && info.HasEq("IS_PRIMARY_KEY", "0")
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execSysIndexesSecondary(src, sql)
		},
	},
	{
		Name: "MSSQL_SysIndexColumns",
		Match: func(info *catalogQueryInfo) bool {
			fromCols := info.HasFromTable("SYS.COLUMNS", "SYS.ALL_COLUMNS")
			return !fromCols && info.HasTable("SYS.INDEX_COLUMNS")
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execSysIndexColumns(src, sql)
		},
	},
	{
		Name: "MSSQL_ColumnsJoinedWithTypes",
		Match: func(info *catalogQueryInfo) bool {
			if !info.HasTable("SYS.COLUMNS", "SYS.ALL_COLUMNS") {
				return false
			}
			// Guard: If this is a table query (primary projection is Table, URN is /Table@Name without /Column@Name),
			// do NOT hijack to column handler.
			if info.HasAlias("TBL.NAME", "NAME") || (info.HasStringFragment("/TABLE@NAME=") && !info.HasStringFragment("/COLUMN@NAME=")) {
				return false
			}
			return info.HasStringFragment("/COLUMN@NAME=") ||
				info.HasIdent("CLMNS.NAME", "CLMNS.COLUMN_ID", "CLMNS.OBJECT_ID", "IS_IDENTITY", "MAX_LENGTH") ||
				info.HasFromTable("SYS.COLUMNS", "SYS.ALL_COLUMNS") ||
				info.HasTable("SYS.TYPES")
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execSysColumnsJoinedWithTypes(src, sql)
		},
	},
	{
		Name: "MSSQL_KeyConstraints",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasTable("SYS.KEY_CONSTRAINTS")
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execSysKeyConstraintsMSSQL(src, sql)
		},
	},
	{
		Name: "MSSQL_ForeignKeys",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasTable("SYS.FOREIGN_KEYS")
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execSysForeignKeysMSSQL(src, sql)
		},
	},
	{
		Name: "MSSQL_CheckConstraints",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasTable("SYS.CHECK_CONSTRAINTS")
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execSysCheckConstraintsMSSQL(src, sql)
		},
	},
	{
		Name: "MSSQL_DefaultConstraints",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasTable("SYS.DEFAULT_CONSTRAINTS")
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execSysDefaultConstraintsMSSQL(src, sql)
		},
	},
	{
		Name: "MSSQL_Stats",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasTable("SYS.STATS")
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execSysStatsMSSQL(src, sql)
		},
	},
	{
		Name: "MSSQL_ColumnComments",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasIdent("COLUMNCOMMENT") && info.HasTable("SYS.COLUMNS", "SYS.ALL_COLUMNS")
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execSysColumnsExtendedPropertyComment(sql)
		},
	},
	{
		Name: "MSSQL_InfoSchemaColumnsComputed",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasTable("INFORMATION_SCHEMA.COLUMNS") && info.HasTable("SYS.COMPUTED_COLUMNS")
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execInformationSchemaColumnsWithComputed(src, sql)
		},
	},
	{
		Name: "PG_InfoSchemaColumnsTables",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasTable("INFORMATION_SCHEMA.COLUMNS") && info.HasTable("INFORMATION_SCHEMA.TABLES")
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execInformationSchemaColumnsWithTables(src, sql)
		},
	},
	{
		Name: "MSSQL_ReferentialConstraints",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasTable("INFORMATION_SCHEMA.REFERENTIAL_CONSTRAINTS")
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execReferentialConstraintsForeignKey(src, sql)
		},
	},
	{
		Name: "MSSQL_TableRowCount",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasIdent("TABLEROWCOUNT") || (info.HasTable("SYS.TABLES") && info.HasTable("SYS.PARTITIONS"))
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execSysTablesRowCount(src, sql)
		},
	},
	{
		Name: "MSSQL_Parameters",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasTable("SYS.PARAMETERS", "SYS.ALL_PARAMETERS")
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execSysParameters(src, sql)
		},
	},
	{
		Name: "MSSQL_Triggers",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasIdent("TRIGGERNAME") || (info.HasTable("SYS.OBJECTS") && info.HasEq("TYPE", "TR"))
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execSysObjectsTriggers(sql)
		},
	},
	{
		Name: "MSSQL_ServerTriggers",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasTable("SYS.SERVER_TRIGGERS", "SERVER_TRIGGERS")
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execSysServerTriggers(sql)
		},
	},
	{
		Name: "MSSQL_DatabaseServiceObjectives",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasTable("DATABASE_SERVICE_OBJECTIVES") || info.HasIdent("DATABASE_SERVICE_OBJECTIVES")
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execDatabaseServiceObjectives(sql)
		},
	},
	{
		Name: "MSSQL_DatabaseScopedConfigurations",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasTable("DATABASE_SCOPED_CONFIGURATIONS") || info.HasIdent("DATABASE_SCOPED_CONFIGURATIONS")
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execDatabaseScopedConfigurations(sql)
		},
	},
	{
		Name: "MSSQL_SysProceduresSSMS",
		Match: func(info *catalogQueryInfo) bool {
			if info.HasTable("SYS.PARAMETERS", "SYS.ALL_PARAMETERS") || info.HasStringFragment("/PARAM@NAME=") {
				return false
			}
			if info.HasStringLiteral("U", "V") {
				return false
			}
			if info.HasIdent("STOREDPROCEDURE") {
				return true
			}
			if info.HasTable("SYS.PROCEDURES", "SYSPROCEDURES") {
				return true
			}
			if info.HasTable("SYS.ALL_OBJECTS", "SYS.OBJECTS") &&
				info.HasStringLiteral("P") &&
				!info.HasStringFragment("/TABLE@NAME=") && !info.HasStringFragment("/VIEW@NAME=") && !info.HasStringFragment("/INDEX@NAME=") {
				return true
			}
			return false
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execSysProceduresForSSMS(src, sql)
		},
	},
	{
		Name: "MSSQL_CommentsSqlCode",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasTable("SYS.SYSCOMMENTS", "SYS.SQL_MODULES", "SYS.ALL_SQL_MODULES", "SYS.SYSTEM_SQL_MODULES") ||
				info.HasIdent("SQL_MODULES") ||
				(info.HasTable("SYS.OBJECTS") && info.HasIdent("CODETEXT", "DEFINITION"))
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execSysCommentsSqlCode(src, sql)
		},
	},
	{
		Name: "MSSQL_Programmables",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasIdent("SQLOBJECTTYPE") ||
				(info.HasTable("SYS.OBJECTS") && !info.HasStringLiteral("U", "V") && info.HasStringLiteral("P") && info.HasStringLiteral("IF") && info.HasStringLiteral("FN") && info.HasStringLiteral("TF"))
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execSysObjectsProgrammables(src, sql)
		},
	},
	{
		Name: "MSSQL_Views",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasTable("SYS.OBJECTS") && info.HasTable("SYS.SCHEMAS") && info.HasEq("TYPE", "V")
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execSysObjectsViews(src, sql)
		},
	},
	{
		Name: "MSSQL_SysTableIndexesSSMS",
		Match: func(info *catalogQueryInfo) bool {
			if !info.HasTable("SYS.TABLES") || !info.HasTable("SYS.INDEXES") {
				return false
			}
			// Guard: If this is a table query (primary projection is Table), do NOT hijack to index handler.
			if info.HasAlias("TBL.NAME", "NAME") || (info.HasStringFragment("/TABLE@NAME=") && !info.HasStringFragment("/INDEX@NAME=")) {
				return false
			}
			return info.HasStringFragment("/INDEX@NAME=") ||
				info.HasIdent("I.OBJECT_ID", "I.INDEX_ID", "I.NAME", "INDEXTYPE") ||
				(info.HasIdent("TYPE_DESC") && !info.HasIdent("TBL.CREATE_DATE"))
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execSysIndexesForSSMS(src, sql)
		},
	},
	{
		Name: "MSSQL_SysTablesJoinedIndexes",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasTable("SYS.TABLES") && (info.HasTable("SYS.INDEXES", "SYS.DATA_SPACES") || info.HasIdent("DATA_SPACES"))
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execSysTablesJoinedIndexes(src, sql)
		},
	},
	{
		Name: "MSSQL_TablesMetadata",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasTable("SYS.TABLES") && (info.HasTable("SYS.SCHEMAS") || info.HasIdent("PURENAME", "OBJECTCOMMENT"))
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execSysTablesMetadata(src, sql)
		},
	},
	{
		Name: "MSSQL_ObjectsMetadata",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasTable("SYS.OBJECTS") && (info.HasTable("SYS.SCHEMAS") || info.HasIdent("PURENAME"))
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execSysObjectsMetadata(src, sql)
		},
	},

	// --- PostgreSQL (pg_* / INFORMATION_SCHEMA) ---
	{
		Name: "PG_InfoSchemaTablesPersistence",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasTable("INFORMATION_SCHEMA.TABLES") && info.HasTable("PG_CLASS")
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execInformationSchemaTablesWithPersistenceSelect(src, sql)
		},
	},
	{
		Name: "PG_ConstraintTableDetailFK",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasTable("PG_CONSTRAINT") && info.HasIdent("CONFRELID") && info.HasIdent("ONTABLE", "CONDEF", "CONDEFERRABLE", "CONDEFERRED", "TO_TABLE")
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execPgConstraintTableDetailFKSelect(src, sql)
		},
	},
	{
		Name: "PG_ForeignKeys",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasTable("PG_CONSTRAINT") && (info.HasIdent("SRC_TBL", "REF_TABLE") || info.HasEq("CONTYPE", "F"))
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execForeignKeySelect(src, sql)
		},
	},
	{
		Name: "PG_ConstraintsTypeORM",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasTable("PG_CONSTRAINT") && info.HasAllIdents("PG_GET_CONSTRAINTDEF", "CONSTRAINT_TYPE")
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execTypeORMConstraintSelect(src, sql)
		},
	},
	{
		Name: "PG_ConstraintsColumnIntrospection",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasTable("PG_CONSTRAINT") && info.HasAllIdents("HAS_AUTO_INCREMENT", "CONTYPE")
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execPgConstraintColumnIntrospectionSelect(src, sql)
		},
	},
	{
		Name: "PG_ConstraintsPrimary",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasTable("PG_CONSTRAINT") && !info.HasIdent("HASH_CODE_COLUMNS") && (!info.HasTable("PG_ATTRIBUTE") || info.HasAllIdents("KEY_SEQ", "PK_NAME"))
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execPgConstraintPrimaryKeySelect(src, sql)
		},
	},
	{
		Name: "PG_TypeORMIndexes",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasTable("PG_INDEX") && info.HasAllIdents("CONSTRAINT_NAME", "IS_UNIQUE", "INDEX_TYPE")
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execPgIndexSelect(src, sql)
		},
	},
	{
		Name: "PG_Indexes",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasTable("PG_INDEX") && !info.HasIdent("ATTTYPID")
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execPgIndexSelect(src, sql)
		},
	},
	{
		Name: "PG_Triggers",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasTable("PG_TRIGGER")
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execPgTriggerSelect(src, sql)
		},
	},
	{
		Name: "PG_ProceduresFunctions",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasTable("PG_PROC") && info.HasTable("PG_NAMESPACE")
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execProcSelect(src, sql)
		},
	},
	{
		Name: "PG_ShDescription",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasTable("PG_SHDESCRIPTION")
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execPgShdescriptionSelect(sql)
		},
	},
	{
		Name: "PG_Conversion",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasTable("PG_CONVERSION")
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execPgConversionSelect(sql)
		},
	},
	{
		Name: "MSSQL_SysAllObjects",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasTable("SYS.ALL_OBJECTS") || (info.HasTable("SYS.OBJECTS") && (info.HasTable("SYS.EXTENDED_PROPERTIES") || info.HasIdent("EXTENDED_PROPERTIES")))
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execSysAllObjectsJoined(src, sql)
		},
	},
	{
		Name: "PG_ColumnMetadataAttribute",
		Match: func(info *catalogQueryInfo) bool {
			return info.HasTable("PG_ATTRIBUTE") && !info.HasIdent("HASH_CODE_COLUMNS")
		},
		Handler: func(src Source, sql string) (*Result, error) {
			return execColumnMetadataSelect(src, sql)
		},
	},
}

// Execute routes and executes an intercepted virtual catalog join query against the provided Source.
func Execute(src Source, sql string) (*Result, error) {
	info := inspectCatalogSQL(sql)

	for _, rule := range catalogRouteTable {
		if rule.Match(info) {
			return rule.Handler(src, sql)
		}
	}

	// Default fallback: PostgreSQL Class + Namespace: Tables and Views
	return execClassSelect(src, sql)
}
