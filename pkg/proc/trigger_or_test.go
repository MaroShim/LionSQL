package proc

import "testing"

func TestParseCreateTrigger_PostgresOrEvents(t *testing.T) {
	sql := `CREATE TRIGGER trg_journal_immutable
BEFORE UPDATE OR DELETE ON journal_entries
FOR EACH ROW
EXECUTE FUNCTION prevent_journal_mutation();`

	trig, err := ParseTrigger(sql)
	if err != nil {
		t.Fatalf("ParseTrigger failed for BEFORE UPDATE OR DELETE trigger: %v", err)
	}
	if trig.Table != "journal_entries" {
		t.Fatalf("expected table journal_entries, got %q", trig.Table)
	}
	if len(trig.Events) != 2 || trig.Events[0] != "UPDATE" || trig.Events[1] != "DELETE" {
		t.Fatalf("expected events [UPDATE DELETE], got %+v", trig.Events)
	}
}
