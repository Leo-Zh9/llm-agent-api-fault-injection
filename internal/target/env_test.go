package target

import (
	"context"
	"strings"
	"testing"
)

// The service exits at once, so Start's error carries what it printed.
func TestStartKeepsCallerCredentialsFromTarget(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "leak-1")
	t.Setenv("GITHUB_TOKEN", "leak-2")
	t.Setenv("GITHUB_PAT", "leak-3")
	t.Setenv("KAGGLE_KEY", "leak-4")
	t.Setenv("smtp_pass", "leak-5")
	t.Setenv("AWS_REGION", "kept")
	t.Setenv("CHOSEN_API_KEY", "chosen")
	t.Setenv("STUTTER_PASS_ENV", "OTHER, CHOSEN_API_KEY")

	_, err := Start(context.Background(), Spec{
		Command: []string{"sh", "-c", `echo "a=[$ANTHROPIC_API_KEY] g=[$GITHUB_TOKEN] t=[$GITHUB_PAT] k=[$KAGGLE_KEY] s=[$smtp_pass] p=[$AWS_REGION] c=[$CHOSEN_API_KEY] d=[$APP_SECRET_KEY]" >&2; exit 1`},
		Env:     []string{"APP_SECRET_KEY=declared"},
	}, DB{})
	if err == nil {
		t.Fatal("expected the target to exit")
	}
	want := "a=[] g=[] t=[] k=[] s=[] p=[kept] c=[chosen] d=[declared]"
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("got %q, want it to contain %q", err, want)
	}
}

func TestAPIKeyNeverReachesChildren(t *testing.T) {
	t.Setenv("STUTTER_ANTHROPIC_KEY_FILE", "/somewhere/key")
	t.Setenv("MY_PROVIDER", "Bearer sk-ant-withheld-value")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-withheld-value")
	t.Setenv("STUTTER_PASS_ENV", "STUTTER_ANTHROPIC_KEY_FILE,ANTHROPIC_API_KEY")
	Withhold("sk-ant-withheld-value")
	for _, kv := range InheritedEnv() {
		if strings.Contains(kv, "withheld-value") || strings.HasPrefix(kv, "STUTTER_ANTHROPIC_KEY_FILE=") {
			t.Errorf("child would get %s", kv)
		}
	}
}

// A placeholder key must not take every variable that happens to contain it.
func TestShortKeyWithholdsOnlyItself(t *testing.T) {
	t.Setenv("LONGER_VALUE", "abc-placeholder")
	t.Setenv("SOME_PATH", "/x/abc/y")
	t.Setenv("SAME_VALUE", "abc")
	Withhold("abc")
	env := strings.Join(InheritedEnv(), "\n")
	if !strings.Contains(env, "SOME_PATH=/x/abc/y") || !strings.Contains(env, "LONGER_VALUE=") || strings.Contains(env, "SAME_VALUE=") {
		t.Fatal(env)
	}
}
