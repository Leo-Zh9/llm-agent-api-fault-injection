package replay

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Leo-Zh9/stutter/internal/trace"
)

// A token or session id that the service minted during the run replaces the
// recorded one in headers, as it does in bodies and paths.
func TestHeadersFollowLiveIDs(t *testing.T) {
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = r.Header }))
	defer srv.Close()
	c := &client{base: srv.URL, http: http.DefaultClient, subst: map[string]string{"tok_old": "tok_new", "s1": "s2"}, nums: map[int64]int64{}}
	_, err := c.once(context.Background(), trace.Entry{Method: "GET", Path: "/", Headers: map[string]string{
		"Authorization": "Bearer tok_old", "Cookie": "theme=dark; sid=s1", "X-Session": "s1", "X-Other": "keep s1x",
	}})
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"Authorization": "Bearer tok_new", "Cookie": "theme=dark; sid=s2", "X-Session": "s2", "X-Other": "keep s1x"} {
		if got.Get(k) != want {
			t.Errorf("%s = %q, want %q", k, got.Get(k), want)
		}
	}
}
