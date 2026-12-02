package virtual
import "testing"
func TestVirtual_InfoSchemaCurrentSchema(t *testing.T) {
	rec := map[string]any{"table_schema": "public", "table_name": "gorm_users", "table_type": "BASE TABLE"}
	for _, w := range []string{
		"table_schema = CURRENT_SCHEMA() AND table_name = 'gorm_users' AND table_type = 'BASE TABLE'",
		"((table_schema = CURRENT_SCHEMA()) AND (table_name = 'gorm_users')) AND (table_type = 'BASE TABLE')",
	} {
		if !evaluateWhereConditionMap(rec, w) {
			t.Fatalf("failed for %q", w)
		}
	}
}
