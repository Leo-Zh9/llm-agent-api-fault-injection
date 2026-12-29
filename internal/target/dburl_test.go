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
