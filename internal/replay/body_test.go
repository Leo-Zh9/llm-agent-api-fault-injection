package replay

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Leo-Zh9/stutter/internal/trace"
)

// A body that is not JSON, such as a form post, is replayed byte for byte.
func TestNonJSONBodyReplaysAsRecorded(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, string(b))
	}))
	defer srv.Close()
	up, _ := url.Parse(srv.URL)
	rec := trace.NewRecorder(up, "/hooks")
	px := httptest.NewServer(rec)
	defer px.Close()
	bodies := []string{"From=%2B1555&Body=hi+there\n", `"a JSON string"`, `{"n":1}`, "\xff\x00\x01"}
	for _, b := range bodies {
		resp, err := http.Post(px.URL+"/hooks", "text/plain", strings.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	path := filepath.Join(t.TempDir(), "trace.jsonl")
	if err := trace.Write(path, rec.Entries()); err != nil {
		t.Fatal(err)
	}
	tr, err := trace.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	got = nil
	c := &client{base: srv.URL, http: http.DefaultClient, subst: map[string]string{"x": "y"}, nums: map[int64]int64{}}
	for _, e := range tr {
		if _, err := c.once(context.Background(), e); err != nil {
			t.Fatal(err)
		}
	}
	for i := range bodies {
		if i >= len(got) || got[i] != bodies[i] {
			t.Fatalf("replayed %q, want %q", got, bodies)
		}
	}
}
