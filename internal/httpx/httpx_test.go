package httpx

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStrictJSON(t *testing.T) {
	for _, tc := range []struct {
		body   string
		status int
		detail string
	}{
		{`{}{}`, 400, "一个 JSON"},
		{`{"extra":true}`, 400, "extra"},
		{``, 400, "为空"},
		{`{"port":`, 400, "不完整"},
		{`{"port":}`, 400, "字节"},
		{`{"port":"oops"}`, 400, "port"},
		{strings.Repeat(" ", 2<<20) + "{}", 413, "2 MiB"},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
		r.Header.Set("Content-Type", "application/json")
		if Decode(w, r, &struct {
			Port int `json:"port"`
		}{}) || w.Code != tc.status || !strings.Contains(w.Body.String(), tc.detail) {
			t.Fatalf("expected %d %q, got %d %s", tc.status, tc.detail, w.Code, w.Body)
		}
	}
}
