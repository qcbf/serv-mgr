package httpx

import (
	"bytes"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCappedBuffer(t *testing.T) {
	var out cappedBuffer
	src := bytes.NewBuffer(make([]byte, 768<<10))
	n, err := io.Copy(&out, struct{ io.Reader }{src})
	if err != nil || n != 768<<10 || out.buf.Len() != 512<<10 {
		t.Fatalf("read %d kept %d err %v", n, out.buf.Len(), err)
	}
}
func TestStrictJSON(t *testing.T) {
	for _, body := range []string{`{}{}`, `{"extra":true}`, strings.Repeat(" ", 2<<20) + "{}"} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if Decode(w, r, &struct{}{}) || w.Code != 400 {
			t.Fatal("accepted invalid body")
		}
	}
}
