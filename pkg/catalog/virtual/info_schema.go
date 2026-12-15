package virtual

import (
	"fmt"
	"sort"
	"strings"

	"lionsql/pkg/storage"
)

func init() {
	registerCatalogView("information_schema.tables", generateInfoSchemaTables)
	registerCatalogView("information_schema.columns", generateInfoSchemaColumns)
	registerCatalogView("information_schema.schemata", generateInfoSchemaSchemata)
	registerCatalogView("information_schema.routines", generateInfoSchemaRoutines)
	registerCatalogView("information_schema.parameters", generateInfoSchemaParameters)
	registerCatalogView("information_schema.table_constraints", generateInfoSchemaTableConstraints)
	registerCatalogView("information_schema.key_column_usage", generateInfoSchemaKeyColumnUsage)
	registerCatalogView("information_schema.referential_constraints", generateInfoSchemaReferentialConstraints)
	registerCatalogView("information_schema.constraint_column_usage", generateInfoSchemaConstraintColumnUsage)
	registerCatalogView("information_schema.views", generateInfoSchemaViews)
	registerCatalogView("information_schema.constraint_table_usage", generateInfoSchemaConstraintTableUsage)
	registerCatalogView("information_schema.check_constraints", generateInfoSchemaCheckConstraints)
	registerCatalogView("information_schema.role_table_grants", generateInfoSchemaRoleTableGrants)
	registerCatalogView("information_schema.role_column_grants", generateInfoSchemaRoleColumnGrants)
	registerCatalogView("information_schema.sequences", generateInfoSchemaSequences)
	registerCatalogView("information_schema.enabled_roles", generateInfoSchemaEnabledRoles)
	registerCatalogView("information_schema.applicable_roles", generateInfoSchemaApplicableRoles)
}

func defaultCatalog(src Source) string {
	if dbSrc, ok := src.(interface{ GetCurrentDatabase() string }); ok {
		if db := dbSrc.GetCurrentDatabase(); db != "" {
			return db
		}
	}
	return "postgres"
}

func generateInfoSchemaTables(src Source, whereClause string) ([]string, []map[string]any) {
	columns := []string{
		"table_catalog", "table_schema", "table_name", "table_type",
		"self_referencing_column_name", "reference_generation",
		"user_defined_type_catalog", "user_defined_type_schema",
		"user_defined_type_name", "is_insertable_into", "is_typed",
		"commit_action",
	}
	defCatalog := defaultCatalog(src)
	defSchema := "public"
	if inspectCatalogSQL(whereClause).HasStringLiteral("DBO") {
		defSchema = "dbo"
	}
	tables, _ := src.ListTables()
	var allRows []map[string]any
	for _, t := range tables {
		if storage.IsTemporaryTable(t.Name) || strings.HasPrefix(t.Name, "__") || strings.HasPrefix(t.Name, "#") {
			continue
		}
		allRows = append(allRows, map[string]any{
			"table_catalog":                defCatalog,
			"table_schema":                 defSchema,
			"table_name":                   t.Name,
			"table_type":                   "BASE TABLE",
			"self_referencing_column_name": nil,
			"reference_generation":         nil,
			"user_defined_type_catalog":    nil,
			"user_defined_type_schema":     nil,
			"user_defined_type_name":       nil,
			"is_insertable_into":           "YES",
			"is_typed":                     "NO",
			"commit_action":                nil,
		})
	}
	// Also include views
	views := src.ListViews()
	sort.Slice(views, func(i, j int) bool {
		return views[i].Name < views[j].Name
	})
	for _, v := range views {
		allRows = append(allRows, map[string]any{
			"table_catalog":                defCatalog,
			"table_schema":                 "public",
			"table_name":                   v.Name,
			"table_type":                   "VIEW",
			"self_referencing_column_name": nil,
			"reference_generation":         nil,
			"user_defined_type_catalog":    nil,
			"user_defined_type_schema":     nil,
			"user_defined_type_name":       nil,
			"is_insertable_into":           "NO",
			"is_typed":                     "NO",
			"commit_action":                nil,
		})
	}
	return columns, allRows
}

func generateInfoSchemaColumns(src Source, whereClause string) ([]string, []map[string]any) {
	columns := []string{
		"table_catalog", "table_schema", "table_name",
		"column_name", "ordinal_position", "column_default",
		"is_nullable", "data_type", "character_maximum_length",
		"character_octet_length", "numeric_precision",
		"numeric_precision_radix", "numeric_scale",
		"datetime_precision", "interval_type", "interval_precision",
		"character_set_catalog", "character_set_schema",
		"character_set_name", "collation_catalog", "collation_schema",
		"collation_name", "domain_catalog", "domain_schema",
		"domain_name", "udt_catalog", "udt_schema", "udt_name",
		"scope_catalog", "scope_schema", "scope_name",
		"maximum_cardinality", "dtd_identifier", "is_self_referencing",
		"is_identity", "identity_generation", "identity_start",
		"identity_increment", "identity_maximum", "identity_minimum",
		"identity_cycle", "is_generated", "generation_expression",
		"is_updatable",
	}
	defCatalog := defaultCatalog(src)
	defSchema := "public"
	if inspectCatalogSQL(whereClause).HasStringLiteral("DBO") {
		defSchema = "dbo"
	}
	tables, _ := src.ListTables()
	var allRows []map[string]any
	for _, t := range tables {
		if storage.IsTemporaryTable(t.Name) || strings.HasPrefix(t.Name, "__") || strings.HasPrefix(t.Name, "#") {
			continue
		}
		for i, c := range t.Columns {
			isPK := c.PrimaryKey
			nullable := "YES"
			if !c.Nullable {
				nullable = "NO"
			}
			dataType := pgInfoSchemaDataType(c.Type)
			var charMaxLen any
			var numPrec, numPrecRad, numScale any
			var dtPrec any
			switch c.Type {
			case storage.TypeVarChar:
				if c.Precision > 0 {
					charMaxLen = c.Precision
				} else {
					charMaxLen = 255
				}
				numPrec = nil
			case storage.TypeInt:
				numPrec = 32
				numPrecRad = 2
				numScale = 0
			case storage.TypeFloat:
				numPrec = 53
				numPrecRad = 2
			case storage.TypeDecimal:
				numPrec = c.Precision
				numPrecRad = 10
				numScale = c.Scale
			case storage.TypeDateTime:
				dtPrec = 6
			case storage.TypeDate, storage.TypeTime:
				dtPrec = 0
			}
			var colDefault any
			if c.Default != "" {
				colDefault = c.Default
			}
			isIdent := "NO"
			if c.Identity || strings.HasPrefix(strings.ToLower(strings.TrimSpace(c.Default)), "nextval(") {
				isIdent = "YES"
			}
			allRows = append(allRows, map[string]any{
				"table_catalog":            defCatalog,
				"table_schema":             defSchema,
				"table_name":               t.Name,
				"column_name":              c.Name,
				"ordinal_position":         i + 1,
				"column_default":           colDefault,
				"is_nullable":              nullable,
				"is_primary_key":           isPK,
				"pk?":                      isPK,
				"data_type":                dataType,
				"character_maximum_length": charMaxLen,
				"character_octet_length":   charMaxLen,
				"numeric_precision":        numPrec,
				"numeric_precision_radix":  numPrecRad,
				"numeric_scale":            numScale,
				"datetime_precision":       dtPrec,
				"interval_type":            nil,
				"interval_precision":       nil,
				"character_set_catalog":    nil,
				"character_set_schema":     nil,
				"character_set_name":       nil,
				"collation_catalog":        nil,
				"collation_schema":         nil,
				"collation_name":           nil,
				"domain_catalog":           nil,
				"domain_schema":            nil,
				"domain_name":              nil,
				"udt_catalog":              "postgres",
				"udt_schema":               "pg_catalog",
				"udt_name":                 dataType,
				"scope_catalog":            nil,
				"scope_schema":             nil,
				"scope_name":               nil,
				"maximum_cardinality":      nil,
				"dtd_identifier":           fmt.Sprintf("%d", i+1),
				"is_self_referencing":      "NO",
				"is_identity":              isIdent,
				"identity_generation":      nil,
				"identity_start":           nil,
				"identity_increment":       nil,
				"identity_maximum":         nil,
				"identity_minimum":         nil,
				"identity_cycle":           "NO",
				"is_generated":             "NEVER",
				"generation_expression":    nil,
				"is_updatable":             "YES",
			})
		}
	}
	return columns, allRows
}

func execInformationSchemaColumnsWithTables(src Source, sql string) (*Result, error) {
	_, whereClause, _ := ExtractSQLParts(sql)
	cols, rows := generateInfoSchemaColumns(src, whereClause)
	for _, r := range rows {
		r["table_type"] = "BASE TABLE"
	}
	cols = append(cols, "table_type")
	return FormatResultWithSQL(cols, rows, sql)
}

func generateInfoSchemaSchemata(src Source, whereClause string) ([]string, []map[string]any) {
	columns := []string{
		"catalog_name", "schema_name", "schema_owner",
		"default_character_set_catalog", "default_character_set_schema",
		"default_character_set_name", "sql_path",
	}
	allRows := []map[string]any{
		{"catalog_name": "postgres", "schema_name": "dbo", "schema_owner": "sa", "default_character_set_catalog": nil, "default_character_set_schema": nil, "default_character_set_name": nil, "sql_path": nil},
		{"catalog_name": "postgres", "schema_name": "public", "schema_owner": "postgres", "default_character_set_catalog": nil, "default_character_set_schema": nil, "default_character_set_name": nil, "sql_path": nil},
		{"catalog_name": "postgres", "schema_name": "information_schema", "schema_owner": "postgres", "default_character_set_catalog": nil, "default_character_set_schema": nil, "default_character_set_name": nil, "sql_path": nil},
		{"catalog_name": "postgres", "schema_name": "pg_catalog", "schema_owner": "postgres", "default_character_set_catalog": nil, "default_character_set_schema": nil, "default_character_set_name": nil, "sql_path": nil},
	}
	return columns, allRows
}

func generateInfoSchemaRoutines(src Source, whereClause string) ([]string, []map[string]any) {
	columns := []string{
		"specific_catalog", "specific_schema", "specific_name",
		"routine_catalog", "routine_schema", "routine_name",
		"routine_type", "module_catalog", "module_schema", "module_name",
		"udt_catalog", "udt_schema", "udt_name",
		"data_type", "character_maximum_length", "character_octet_length",
		"character_set_catalog", "character_set_schema", "character_set_name",
		"collation_catalog", "collation_schema", "collation_name",
		"numeric_precision", "numeric_precision_radix", "numeric_scale",
		"datetime_precision", "interval_type", "interval_precision",
		"type_udt_catalog", "type_udt_schema", "type_udt_name",
		"scope_catalog", "scope_schema", "scope_name",
		"maximum_cardinality", "dtd_identifier",
		"routine_body", "routine_definition", "external_name",
		"external_language", "parameter_style", "is_deterministic",
		"sql_data_access", "is_null_call", "sql_path",
		"schema_level_routine", "max_dynamic_result_sets",
		"is_user_defined_cast", "is_implicitly_invocable",
		"security_type", "to_sql_specific_catalog",
		"to_sql_specific_schema", "to_sql_specific_name",
		"as_locator", "created", "last_altered",
	}
	defSchema := "public"
	if inspectCatalogSQL(whereClause).HasStringLiteral("DBO") {
		defSchema = "dbo"
	}
	var allRows []map[string]any
	if src != nil {
		for _, p := range src.ListProcedures() {
			allRows = append(allRows, map[string]any{
				"specific_catalog":   "postgres",
				"specific_schema":    defSchema,
				"specific_name":      p.Name,
				"routine_catalog":    "postgres",
				"routine_schema":     defSchema,
				"routine_name":       p.Name,
				"routine_type":       "PROCEDURE",
				"routine_body":       "SQL",
				"routine_definition": p.Body,
				"external_language":  "SQL",
				"is_deterministic":   "NO",
				"sql_data_access":    "MODIFIES",
				"security_type":      "INVOKER",
				"created":            p.CreatedAt.Format("2006-01-02 15:04:05"),
				"last_altered":       p.CreatedAt.Format("2006-01-02 15:04:05"),
			})
		}
	}
	return columns, allRows
}

func generateInfoSchemaParameters(src Source, whereClause string) ([]string, []map[string]any) {
	columns := []string{
		"specific_catalog", "specific_schema", "specific_name",
		"ordinal_position", "parameter_mode", "is_result",
		"as_locator", "parameter_name", "data_type",
		"character_maximum_length", "character_octet_length",
		"numeric_precision", "numeric_precision_radix", "numeric_scale",
		"datetime_precision", "interval_type", "interval_precision",
	}
	defSchema := "public"
	if inspectCatalogSQL(whereClause).HasStringLiteral("DBO") {
		defSchema = "dbo"
	}
	var allRows []map[string]any
	if src != nil {
		for _, p := range src.ListProcedures() {
			for i, param := range p.Params {
				dtName := pgInfoSchemaDataType(param.Type)
				allRows = append(allRows, map[string]any{
					"specific_catalog":         "postgres",
					"specific_schema":          defSchema,
					"specific_name":            p.Name,
					"ordinal_position":         i + 1,
					"parameter_mode":           "IN",
					"is_result":                "NO",
					"as_locator":               "NO",
					"parameter_name":           param.Name,
					"data_type":                dtName,
					"character_maximum_length": nil,
					"character_octet_length":   nil,
					"numeric_precision":        nil,
					"numeric_precision_radix":  nil,
					"numeric_scale":            nil,
					"datetime_precision":       nil,
					"interval_type":            nil,
					"interval_precision":       nil,
				})
			}
		}
	}
	return columns, allRows
}

func generateInfoSchemaTableConstraints(src Source, whereClause string) ([]string, []map[string]any) {
	columns := []string{
		"constraint_catalog", "constraint_schema", "constraint_name",
		"table_catalog", "table_schema", "table_name",
		"constraint_type", "is_deferrable", "initially_deferred",
		"enforced", "nulls_distinct",
	}
	defCatalog := defaultCatalog(src)
	tables, _ := src.ListTables()
	var allRows []map[string]any
	for _, t := range tables {
		// PRIMARY KEY
		hasPK := false
		for _, c := range t.Columns {
			if c.PrimaryKey {
				hasPK = true
				break
			}
		}
		if hasPK {
			allRows = append(allRows, map[string]any{
				"constraint_catalog": defCatalog,
				"constraint_schema":  "public",
				"constraint_name":    fmt.Sprintf("%s_pkey", t.Name),
				"table_catalog":      defCatalog,
				"table_schema":       "public",
				"table_name":         t.Name,
				"constraint_type":    "PRIMARY KEY",
				"is_deferrable":      "NO",
				"initially_deferred": "NO",
				"enforced":           "YES",
				"nulls_distinct":     "YES",
			})
		}
		// UNIQUE
		for _, idx := range t.Indexes {
			if !idx.Unique {
				continue
			}
			allRows = append(allRows, map[string]any{
				"constraint_catalog": defCatalog,
				"constraint_schema":  "public",
				"constraint_name":    idx.Name,
				"table_catalog":      defCatalog,
				"table_schema":       "public",
				"table_name":         t.Name,
				"constraint_type":    "UNIQUE",
				"is_deferrable":      "NO",
				"initially_deferred": "NO",
				"enforced":           "YES",
				"nulls_distinct":     "YES",
			})
		}
		// FOREIGN KEY
		for _, fk := range t.ForeignKeys {
			allRows = append(allRows, map[string]any{
				"constraint_catalog": defCatalog,
				"constraint_schema":  "public",
				"constraint_name":    fk.Name,
				"table_catalog":      defCatalog,
				"table_schema":       "public",
				"table_name":         t.Name,
				"constraint_type":    "FOREIGN KEY",
				"is_deferrable":      "NO",
				"initially_deferred": "NO",
				"enforced":           "YES",
				"nulls_distinct":     "YES",
			})
		}
	}
	return columns, allRows
}

func generateInfoSchemaKeyColumnUsage(src Source, whereClause string) ([]string, []map[string]any) {
	columns := []string{
		"constraint_catalog", "constraint_schema", "constraint_name",
		"table_catalog", "table_schema", "table_name",
		"column_name", "ordinal_position", "position_in_unique_constraint",
	}
	defCatalog := defaultCatalog(src)
	tables, _ := src.ListTables()
	var allRows []map[string]any
	for _, t := range tables {
		// PRIMARY KEY columns
		pkPos := 1
		for cIdx, c := range t.Columns {
			if c.PrimaryKey {
				allRows = append(allRows, map[string]any{
					"constraint_catalog":            defCatalog,
					"constraint_schema":             "public",
					"constraint_name":               fmt.Sprintf("%s_pkey", t.Name),
					"table_catalog":                 defCatalog,
					"table_schema":                  "public",
					"table_name":                    t.Name,
					"column_name":                   c.Name,
					"ordinal_position":              cIdx + 1,
					"position_in_unique_constraint": pkPos,
				})
				pkPos++
			}
		}
		// UNIQUE index columns
		for _, idx := range t.Indexes {
			if !idx.Unique {
				continue
			}
			for pos, idxCol := range idx.Columns {
				for cIdx, c := range t.Columns {
					if strings.EqualFold(c.Name, idxCol) {
						allRows = append(allRows, map[string]any{
							"constraint_catalog":            defCatalog,
							"constraint_schema":             "public",
							"constraint_name":               idx.Name,
							"table_catalog":                 defCatalog,
							"table_schema":                  "public",
							"table_name":                    t.Name,
							"column_name":                   c.Name,
							"ordinal_position":              cIdx + 1,
							"position_in_unique_constraint": pos + 1,
						})
						break
					}
				}
			}
		}
		// FOREIGN KEY columns
		for _, fk := range t.ForeignKeys {
			for pos, fkCol := range fk.ChildColumns {
				for cIdx, c := range t.Columns {
					if strings.EqualFold(c.Name, fkCol) {
						allRows = append(allRows, map[string]any{
							"constraint_catalog":            defCatalog,
							"constraint_schema":             "public",
							"constraint_name":               fk.Name,
							"table_catalog":                 defCatalog,
							"table_schema":                  "public",
							"table_name":                    t.Name,
							"column_name":                   c.Name,
							"ordinal_position":              cIdx + 1,
							"position_in_unique_constraint": pos + 1,
						})
						break
					}
				}
			}
		}
	}
	return columns, allRows
}

func generateInfoSchemaReferentialConstraints(src Source, whereClause string) ([]string, []map[string]any) {
	columns := []string{
		"constraint_catalog", "constraint_schema", "constraint_name",
		"unique_constraint_catalog", "unique_constraint_schema", "unique_constraint_name",
		"match_option", "update_rule", "delete_rule",
	}
	defCatalog := defaultCatalog(src)
	tables, _ := src.ListTables()
	var allRows []map[string]any
	for _, t := range tables {
		for _, fk := range t.ForeignKeys {
			allRows = append(allRows, map[string]any{
				"constraint_catalog":        defCatalog,
				"constraint_schema":         "public",
				"constraint_name":           fk.Name,
				"unique_constraint_catalog": defCatalog,
				"unique_constraint_schema":  "public",
				"unique_constraint_name":    fmt.Sprintf("%s_pkey", fk.ParentTable),
				"match_option":              "NONE",
				"update_rule":               "NO ACTION",
				"delete_rule":               "NO ACTION",
			})
		}
	}
	return columns, allRows
}

func generateInfoSchemaConstraintColumnUsage(src Source, whereClause string) ([]string, []map[string]any) {
	columns := []string{
		"table_catalog", "table_schema", "table_name",
		"column_name", "constraint_catalog", "constraint_schema", "constraint_name",
	}
	defCatalog := defaultCatalog(src)
	tables, _ := src.ListTables()
	var allRows []map[string]any
	for _, t := range tables {
		// PK columns
		for _, c := range t.Columns {
			if c.PrimaryKey {
				allRows = append(allRows, map[string]any{
					"table_catalog":      defCatalog,
					"table_schema":       "public",
					"table_name":         t.Name,
					"column_name":        c.Name,
					"constraint_catalog": defCatalog,
					"constraint_schema":  "public",
					"constraint_name":    fmt.Sprintf("%s_pkey", t.Name),
				})
			}
		}
		// FK referenced columns
		for _, fk := range t.ForeignKeys {
			for _, refCol := range fk.ParentColumns {
				allRows = append(allRows, map[string]any{
					"table_catalog":      defCatalog,
					"table_schema":       "public",
					"table_name":         fk.ParentTable,
					"column_name":        refCol,
					"constraint_catalog": defCatalog,
					"constraint_schema":  "public",
					"constraint_name":    fk.Name,
				})
			}
		}
	}
	return columns, allRows
}

func generateInfoSchemaViews(src Source, whereClause string) ([]string, []map[string]any) {
	columns := []string{
		"table_catalog", "table_schema", "table_name",
		"view_definition", "check_option", "is_updatable",
		"is_insertable_into", "is_trigger_updatable",
		"is_trigger_deletable", "is_trigger_insertable_into",
	}
	defCatalog := defaultCatalog(src)
	var allRows []map[string]any
	if src != nil {
		views := src.ListViews()
		sort.Slice(views, func(i, j int) bool {
			return views[i].Name < views[j].Name
		})
		for _, v := range views {
			allRows = append(allRows, map[string]any{
				"table_catalog":              defCatalog,
				"table_schema":               "public",
				"table_name":                 v.Name,
				"view_definition":            v.Query,
				"check_option":               "NONE",
				"is_updatable":               "NO",
				"is_insertable_into":         "NO",
				"is_trigger_updatable":       "NO",
				"is_trigger_deletable":       "NO",
				"is_trigger_insertable_into": "NO",
			})
		}
	}
	return columns, allRows
}

func generateInfoSchemaConstraintTableUsage(src Source, whereClause string) ([]string, []map[string]any) {
	columns := []string{"table_catalog", "table_schema", "table_name",
		"constraint_catalog", "constraint_schema", "constraint_name"}
	return columns, []map[string]any{}
}

func generateInfoSchemaCheckConstraints(src Source, whereClause string) ([]string, []map[string]any) {
	columns := []string{"constraint_catalog", "constraint_schema", "constraint_name", "check_clause"}
	return columns, []map[string]any{}
}

func generateInfoSchemaRoleTableGrants(src Source, whereClause string) ([]string, []map[string]any) {
	columns := []string{"grantor", "grantee", "table_catalog", "table_schema",
		"table_name", "privilege_type", "is_grantable", "with_hierarchy"}
	return columns, []map[string]any{}
}

func generateInfoSchemaRoleColumnGrants(src Source, whereClause string) ([]string, []map[string]any) {
	columns := []string{"grantor", "grantee", "table_catalog", "table_schema",
		"table_name", "privilege_type", "is_grantable", "with_hierarchy"}
	return columns, []map[string]any{}
}

func generateInfoSchemaSequences(src Source, whereClause string) ([]string, []map[string]any) {
	columns := []string{"sequence_catalog", "sequence_schema", "sequence_name",
		"data_type", "numeric_precision", "numeric_precision_radix",
		"numeric_scale", "start_value", "minimum_value", "maximum_value",
		"increment", "cycle_option"}
	var allRows []map[string]any
	for _, seq := range src.ListSequences() {
		cycleOpt := "NO"
		if seq.Cycle {
			cycleOpt = "YES"
		}
		allRows = append(allRows, map[string]any{
			"sequence_catalog":        "lionsql",
			"sequence_schema":         "public",
			"sequence_name":           seq.Name,
			"data_type":               "bigint",
			"numeric_precision":       int64(64),
			"numeric_precision_radix": int64(2),
			"numeric_scale":           int64(0),
			"start_value":             fmt.Sprintf("%d", seq.StartWith),
			"minimum_value":           fmt.Sprintf("%d", seq.MinValue),
			"maximum_value":           fmt.Sprintf("%d", seq.MaxValue),
			"increment":               fmt.Sprintf("%d", seq.Increment),
			"cycle_option":            cycleOpt,
		})
	}
	return columns, allRows
}

func generateInfoSchemaEnabledRoles(src Source, whereClause string) ([]string, []map[string]any) {
	columns := []string{"grantee", "role_name", "is_grantable"}
	allRows := []map[string]any{
		{
			"grantee":      "postgres",
			"role_name":    "postgres",
			"is_grantable": "YES",
		},
	}
	return columns, allRows
}

func generateInfoSchemaApplicableRoles(src Source, whereClause string) ([]string, []map[string]any) {
	return generateInfoSchemaEnabledRoles(src, whereClause)
}
