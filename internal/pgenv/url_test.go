package pgenv

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Every connection string handed to the service must lead to the server the
// URL named, password included.
func TestServerFromURL(t *testing.T) {
	for _, raw := range []string{
		"postgres://me:p%40ss%20w'rd@db.local:6000/admin",
		"postgresql://me@/postgres?host=/tmp/a%20dir&port=6000&sslmode=disable",
		"postgres://postgres@127.0.0.1:54329/postgres",
	} {
		want, err := pgx.ParseConfig(raw)
		if err != nil {
			t.Fatal(err)
		}
		s, _, err := serverFromURL(raw)
		if err != nil {
			t.Fatal(err)
		}
		forms := map[string]string{"DSN": s.DSN("x"), "SocketURL": s.SocketURL("x")}
		if !strings.HasPrefix(want.Host, "/") {
			forms["URL"] = s.URL("x")
		}
		for name, v := range forms {
			c, err := pgx.ParseConfig(v)
			if err != nil {
				t.Fatalf("%s %s: %v", raw, name, err)
			}
			if c.Host != want.Host || c.Port != want.Port || c.User != want.User || c.Password != want.Password || c.Database != "x" || c.TLSConfig != nil {
				t.Errorf("%s: %s = %q connects to %s:%d as %s/%q db %s", raw, name, v, c.Host, c.Port, c.User, c.Password, c.Database)
			}
		}
	}
	// The local cluster's strings are what they were before.
	s, db, _ := serverFromURL("postgres://postgres@127.0.0.1:54329")
	if db != "postgres" || s.URL("x") != "postgres://postgres@127.0.0.1:54329/x?sslmode=disable" {
		t.Errorf("%s %s", db, s.URL("x"))
	}
	for _, bad := range []string{"host=localhost", "postgres://u:hunter2@h/db?sslmode=require"} {
		_, _, err := serverFromURL(bad)
		if err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%q: %v", bad, err)
		}
	}
}
