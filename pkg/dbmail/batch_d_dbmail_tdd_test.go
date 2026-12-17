package dbmail

import (
	"strings"
	"testing"
)

func TestBatchD_DefaultSendMail_EmptySMTPHostFailsFast(t *testing.T) {
	w := &Worker{cfg: Config{SMTPHost: ""}}
	err := w.defaultSendMail(":587", nil, "a@b.c", []string{"d@e.f"}, []byte("hi"))
	if err == nil {
		t.Fatalf("expected error for empty SMTPHost")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "host") {
		t.Fatalf("expected fast-fail host error rather than dial error, got: %v", err)
	}
}
