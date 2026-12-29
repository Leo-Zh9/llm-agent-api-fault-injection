package target

import (
	"os"
	"strings"
	"sync"
)

// The path of stutter's own API key file never reaches a child process.
const keyFileVar = "STUTTER_ANTHROPIC_KEY_FILE"

var withheld struct {
	sync.Mutex
	values []string
}

// Withhold keeps any inherited variable holding secret out of child processes,
// whatever its name and even if STUTTER_PASS_ENV lists it.
func Withhold(secret string) {
	if secret == "" {
		return
	}
	withheld.Lock()
	defer withheld.Unlock()
	withheld.values = append(withheld.values, secret)
}

// Withheld reports whether a variable names stutter's key file or holds a
// withheld secret.
func Withheld(name, value string) bool {
	if name == keyFileVar {
		return true
	}
	withheld.Lock()
	defer withheld.Unlock()
	for _, s := range withheld.values {
		// A short value, such as a placeholder key, turns up inside others.
		if value == s || len(s) >= 16 && strings.Contains(value, s) {
			return true
		}
	}
	return false
}

// Stutter runs other people's code: services, migrations and repro scripts.
// Credentials exported in the caller's shell or CI job must not reach it.
// scripts/fetch-targets.sh and scripts/recheck-repro.py repeat these lists.
var secretSuffixes = []string{
	"_KEY", "_KEY_ID", "_APIKEY", "_TOKEN", "_PAT", "_SECRET", "_PASSWORD",
	"_PASSWD", "_PASS", "_PASSPHRASE", "_CREDENTIALS",
}

var secretPrefixes = []string{"ANTHROPIC_", "OPENAI_"}

var secretNames = map[string]bool{
	"API_KEY": true, "TOKEN": true, "SECRET": true, "PASSWORD": true, "PGPASSWORD": true,
	"SSH_AUTH_SOCK": true, "KUBECONFIG": true, "NETRC": true, "STUTTER_DATABASE_URL": true,
}

func looksSecret(name string) bool {
	name = strings.ToUpper(name)
	if secretNames[name] {
		return true
	}
	for _, p := range secretPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	for _, s := range secretSuffixes {
		if strings.HasSuffix(name, s) {
			return true
		}
	}
	return false
}

// InheritedEnv is the environment a child process starts from: the caller's,
// minus variables whose names look like credentials. STUTTER_PASS_ENV, a
// comma-separated list of names, lets chosen ones through. Variables a target's
// config declares are appended by the caller and are never filtered.
func InheritedEnv() []string {
	keep := map[string]bool{}
	for _, n := range strings.Split(os.Getenv("STUTTER_PASS_ENV"), ",") {
		keep[strings.TrimSpace(n)] = true
	}
	var out []string
	for _, kv := range os.Environ() {
		name, value, _ := strings.Cut(kv, "=")
		if !Withheld(name, value) && (keep[name] || !looksSecret(name)) {
			out = append(out, kv)
		}
	}
	return out
}
