package tds

import "testing"

func TestBuildSafeExecRPCQuery_RejectsSQLInjection(t *testing.T) {
	badProcs := []string{
		"",
		"my_proc; DROP TABLE users; --",
		"dbo.my_proc -- comment",
		"dbo.[bad]name]",
	}
	for _, procName := range badProcs {
		if q, err := buildSafeExecRPCQuery(procName, nil); err == nil {
			t.Fatalf("expected error for malicious proc name %q, got query %q", procName, q)
		}
	}

	badParams := []RPCParam{
		{Name: "@p1 = 1; DROP TABLE users; --", Value: int64(1)},
		{Name: "bad name", Value: "x"},
		{Name: "@", Value: "x"},
	}
	for _, p := range badParams {
		if q, err := buildSafeExecRPCQuery("dbo.my_proc", []RPCParam{p}); err == nil {
			t.Fatalf("expected error for malicious param name %q, got query %q", p.Name, q)
		}
	}

	q, err := buildSafeExecRPCQuery("dbo.my_proc", []RPCParam{
		{Name: "@p1", Value: int64(42)},
		{Name: "", Value: "hello"},
	})
	if err != nil {
		t.Fatalf("expected valid RPC query, got err: %v", err)
	}
	want := "EXEC [dbo].[my_proc] @p1 = 42, 'hello'"
	if q != want {
		t.Fatalf("got %q, want %q", q, want)
	}
}
