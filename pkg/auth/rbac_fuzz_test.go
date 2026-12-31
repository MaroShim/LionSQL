package auth

import (
	"math/rand"
	"testing"
)

func TestFuzzGap5_RBAC_RandomizedGrantRevokeDeny(t *testing.T) {
	svc := NewAuthService(Config{})
	if _, err := svc.CreateLogin("bob", "pw"); err != nil {
		t.Fatalf("CreateLogin: %v", err)
	}
	if _, err := svc.CreateUser("bob", "bob", "db_datareader"); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	tables := []string{"orders", "payroll", "audit"}
	privs := []Privilege{PrivSelect, PrivInsert, PrivUpdate, PrivDelete}
	rng := rand.New(rand.NewSource(20261231))

	deniedAll := map[string]bool{}
	deniedPriv := map[string]map[Privilege]bool{}
	for _, tbl := range tables {
		deniedPriv[tbl] = map[Privilege]bool{}
	}

	for i := 0; i < 200; i++ {
		tbl := tables[rng.Intn(len(tables))]
		p := privs[rng.Intn(len(privs))]
		switch rng.Intn(5) {
		case 0:
			if err := svc.GrantTable("bob", tbl, p); err != nil {
				t.Fatalf("iter %d GrantTable(%s,%v): %v", i, tbl, p, err)
			}
		case 1:
			// Revoking a granted privilege must never clear a DENY ALL on the table.
			if err := svc.RevokeTable("bob", tbl, p); err != nil {
				t.Fatalf("iter %d RevokeTable(%s,%v): %v", i, tbl, p, err)
			}
		case 2:
			if err := svc.DenyTable("bob", tbl, p); err != nil {
				t.Fatalf("iter %d DenyTable(%s,%v): %v", i, tbl, p, err)
			}
			deniedPriv[tbl][p] = true
		case 3:
			if err := svc.DenyTable("bob", tbl, PrivAll); err != nil {
				t.Fatalf("iter %d DenyTable ALL(%s): %v", i, tbl, err)
			}
			deniedAll[tbl] = true
		case 4:
			ok, err := svc.HasTablePermission("bob", tbl, p)
			if err != nil {
				t.Fatalf("iter %d HasTablePermission: %v", i, err)
			}
			if (deniedAll[tbl] || deniedPriv[tbl][p]) && ok {
				t.Fatalf("iter %d: DENY violated for table=%s priv=%v (deniedAll=%v deniedPriv=%v)",
					i, tbl, p, deniedAll[tbl], deniedPriv[tbl][p])
			}
		}
	}
}
