package trace

import (
	"testing"
)

// What a trace's credentials look like in the text of a report or a log.
func TestRedactor(t *testing.T) {
	r := NewRedactor([]Entry{{
		Headers: map[string]string{
			"Authorization": "Bearer tok-abc", "Cookie": "theme=midnight; sid=s3ss10n; blob=0123456789abcdef0123",
			"X-Api-Key": "live_key", "Idempotency-Key": "k-visible", "X-Tenant": "acme-corp",
		},
		Body: []byte(`{"user":{"password":"hunter22"}}`),
	}}, DefaultKeyHeader, "Bearer from-config", "whsec_1")
	for in, want := range map[string]string{
		`{"owner":"acme-corp","note":"tok-abc"}`:            `{"owner":"acme-corp","note":"[redacted]"}`,
		`sessions s3ss10n 0123456789abcdef0123 midnight`:    `sessions [redacted] [redacted] midnight`,
		`live_key k-visible hunter22 from-config whsec_1`:   `[redacted] k-visible [redacted] [redacted] [redacted]`,
		`#1 POST /login {"user":"ann","password":"a\"b"}`:   `#1 POST /login {"user":"ann","password":"[redacted]"}`,
		`#1 POST /login user=ann&password=x1&next=/`:        `#1 POST /login user=ann&password=[redacted]&next=/`,
		`#2 GET /export?access_token=zz&page=2 key=k-1`:     `#2 GET /export?access_token=[redacted]&page=2 key=k-1`,
		`{"apiKey" : "x","max_tokens":5,"status":"active"}`: `{"apiKey" : "[redacted]","max_tokens":5,"status":"active"}`,
	} {
		if got := r.Line(in); got != want {
			t.Errorf("%s\n got %s\nwant %s", in, got, want)
		}
	}
}

func TestPlainHeader(t *testing.T) {
	for name, want := range map[string]bool{
		"content-type": true, "Idempotency-Key": true, "x-request-key": true,
		"Authorization": false, "Cookie": false, "X-Shop": false, "Referer": false,
	} {
		if got := PlainHeader(name, "X-Request-Key"); got != want {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
	}
}
