package auth

import "testing"

func FuzzAuthTokenAndPrivilege(f *testing.F) {
	f.Add("secret", "$2a$10$invalidhash")
	f.Add("", "")
	f.Add("pw", "plain:pw")
	f.Add("SELECT", "users")
	f.Add("ALL PRIVILEGES", "*")
	f.Add("INSERT", "dbo.orders")

	key := &APIKey{
		ID:            "k1",
		AllowedTables: []string{"users", "orders"},
	}

	f.Fuzz(func(t *testing.T, a, b string) {
		if len(a) > 256 || len(b) > 256 {
			return
		}
		_ = VerifyPassword(a, b)
		_, _ = ParsePrivilege(a)
		_ = key.CheckTableAccess(b, true)
		_ = key.CheckTableAccess(b, false)
	})
}
