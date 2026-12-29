package target

import (
	"strings"
	"testing"
)

// The server URL holds a password; children get their database through
// placeholders instead.
func TestDatabaseURLIsNotInherited(t *testing.T) {
	t.Setenv("STUTTER_DATABASE_URL", "postgres://u:p@localhost/postgres")
	for _, kv := range InheritedEnv() {
		if strings.HasPrefix(kv, "STUTTER_DATABASE_URL=") {
			t.Fatal("inherited")
		}
	}
}

func TestHidePasswords(t *testing.T) {
	got := HidePasswords("cannot reach postgres://app:p%40ss@db:5432/x, see http://h:80/a")
	if want := "cannot reach postgres://app:[redacted]@db:5432/x, see http://h:80/a"; got != want {
		t.Errorf("got %s", got)
	}
}
