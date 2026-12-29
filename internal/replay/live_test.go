package replay

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Leo-Zh9/stutter/internal/pgenv"
	"github.com/Leo-Zh9/stutter/internal/trace"
)

// The recorder logs a redirect and the request that follows it as two entries,
// so the replayer must not follow it itself.
func TestRedirectIsAnAnswer(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.URL.Path == "/pay" {
			http.Redirect(w, r, "/done", http.StatusSeeOther)
		}
	}))
	defer srv.Close()
	c := &client{base: srv.URL, http: httpClient(time.Second)}
	r, err := c.once(context.Background(), trace.Entry{Method: "POST", Path: "/pay"})
	if err != nil || r.status != http.StatusSeeOther || len(paths) != 1 {
		t.Fatalf("status %d, err %v, requests %v", r.status, err, paths)
	}
}

func TestLiveIDsInQuery(t *testing.T) {
	c := &client{subst: map[string]string{"cart_rec": "cart_live"}, nums: map[int64]int64{1_000_000_000_001: 1_000_000_000_009},
		cfg: Config{Bands: []pgenv.Band{{Start: 1_000_000_000_000, Width: 1_000_000_000_000}}}}
	for in, want := range map[string]string{
		"/carts/cart_rec?expand=items":         "/carts/cart_live?expand=items",
		"/items?cart=cart_rec&n=1000000000001": "/items?cart=cart_live&n=1000000000009",
		"/items?cart_rec":                      "/items?cart_rec",
	} {
		if got := c.rewritePath(in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}

// A provider's signature covers the bytes of the body, so a body without ids
// must not be laid out anew once some id has been learned.
func TestBodyWithoutIDsKeepsItsBytes(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = string(b)
	}))
	defer srv.Close()
	c := &client{base: srv.URL, http: httpClient(time.Second), subst: map[string]string{"a": "b"}}
	const body = `{"z":1,"a":"x<y"}`
	if _, err := c.once(context.Background(), trace.Entry{Method: "POST", Path: "/", Body: []byte(body)}); err != nil {
		t.Fatal(err)
	}
	if got != body {
		t.Fatalf("sent %s, want %s", got, body)
	}
}
