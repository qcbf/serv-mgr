package services

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func TestSiteRender(t *testing.T) {
	for _, tc := range []struct {
		target, kind string
		valid        bool
	}{
		{"/var/www/example.com", "static", true},
		{"/srv/www/demo/public", "static", true},
		{"/home/demo/网页", "static", true},
		{"/opt/../../etc", "static", false},
		{"/etc", "static", false},
		{"/var/www/../../etc", "static", false},
		{"/var/www/.git", "static", false},
		{"/var/www/s;return", "static", false},
		{"http://localhost:3080", "proxy", true},
		{"https://example.org", "proxy", true},
		{"http://[::1]:80", "proxy", true},
		{"https://user:pass@test.org", "proxy", false},
		{"http://a;alias", "proxy", false},
		{"http://a/b", "proxy", false},
		{"http://a:79999", "proxy", false},
		{"http://a?x", "proxy", false},
		{"http://a#", "proxy", false},
		{"http://a$host", "proxy", false},
		{"https://a%3B", "proxy", false},
	} {
		s := site{Domain: "www.example.com", Kind: tc.kind, Target: tc.target, HTTPS: true}
		data, err := s.render()
		if (err == nil) != tc.valid {
			t.Errorf("target %q: %v", tc.target, err)
		}
		if !tc.valid {
			continue
		}
		for _, value := range []string{"listen 443 ssl;", "/.well-known/acme-challenge/", "return 308 https://www.example.com$request_uri;", tc.target} {
			if !bytes.Contains(data, []byte(value)) {
				t.Errorf("%q missing", value)
			}
		}
	}
	for _, domain := range []string{"abc..org", "a", "127.0.0.1", "../../x", "bad#x.ex", "bad;host.com", "bad\nserver.com", "-example.org"} {
		if validDomain(domain) {
			t.Errorf("accepted %q", domain)
		}
	}
}

func TestSiteTransitions(t *testing.T) {
	s := site{Domain: "test.org", Kind: "static", Target: "/var/www/test.org"}
	old, err := s.render()
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(t.TempDir(), "test.conf")
	fail := func() error { return errors.New("nginx -t failed") }
	pass := func() error { return nil }
	if err := commitConfig(name, nil, old, fail); err == nil {
		t.Fatal("should propagate validation error")
	}
	if _, err := os.Stat(name); !os.IsNotExist(err) {
		t.Fatal("creation rollback", err)
	}
	if err := commitConfig(name, nil, old, pass); err != nil {
		t.Fatal(err)
	}
	if err := commitConfig(name, nil, old, pass); err == nil {
		t.Fatal("must not overwrite")
	}
	if got, _, err := readSite(name, s.Domain); err != nil || !reflect.DeepEqual(got, s) {
		t.Fatal("metadata", got, err)
	}
	for _, next := range [][]byte{[]byte("changed"), nil} {
		if err := commitConfig(name, old, next, fail); err == nil {
			t.Fatal("expected failure")
		}
		got, err := os.ReadFile(name)
		if err != nil || !bytes.Equal(got, old) {
			t.Fatal("failed to restore", err)
		}
	}
	if err := os.WriteFile(name, append(old, '#'), 0600); err != nil {
		t.Fatal(err)
	}
	if _, raw, err := readSite(name, s.Domain); err != nil || !bytes.Equal(raw, append(old, '#')) {
		t.Fatal("hand-edited data must be preserved", err)
	}
	if err := commitConfig(name, old, nil, pass); err == nil {
		t.Fatal("concurrent change should block deletion")
	}
}

func TestSiteShortcuts(t *testing.T) {
	for _, tc := range []struct{ kind, input, want string }{
		{"static", "", "/var/www/test.org"},
		{"static", "/home/demo/public/", "/home/demo/public"},
		{"proxy", " 8080 ", "http://127.0.0.1:8080"},
		{"proxy", "localhost:9231", "http://localhost:9231"},
		{"proxy", "https://site.example/", "https://site.example"},
	} {
		a := siteInput{Domain: "test.org", Kind: tc.kind, Target: tc.input}
		if got := a.normalizedTarget(); got != tc.want {
			t.Errorf("target %q normalized to %q", tc.input, got)
		}
	}
	original := site{Domain: "test.org", Kind: "static", Target: "/opt/demo/public"}
	b, err := original.render()
	if err != nil || bytes.Contains(b, []byte(`"spa"`)) || !bytes.Contains(b, []byte("$uri/ =404;")) {
		t.Fatal("legacy static site metadata changed", err)
	}
	original.SPA = true
	b, err = original.render()
	if err != nil || !bytes.Contains(b, []byte("$uri/ /index.html;")) {
		t.Fatal("missing SPA fallback", err)
	}
}

func TestLogBounds(t *testing.T) {
	params, err := dockerLogParams(url.Values{"tail": {"500"}, "stream": {"stderr"}, "timestamps": {"0"}})
	if err != nil || params != "stderr=1&stdout=0&tail=500&timestamps=0" {
		t.Fatal(params, err)
	}
	for _, q := range []url.Values{{"tail": {"1001"}}, {"tail": {"all"}}, {"stream": {"other"}}} {
		if _, err := dockerLogParams(q); err == nil {
			t.Fatal("invalid log query accepted", q)
		}
	}
	var frames bytes.Buffer
	for _, line := range []string{"one", "two"} {
		frames.Write([]byte{1, 0, 0, 0})
		_ = binary.Write(&frames, binary.BigEndian, uint32(len(line)))
		frames.WriteString(line)
	}
	if got, err := logText(&frames); err != nil || got != "onetwo" {
		t.Fatal(got, err)
	}
	if got, err := logText(strings.NewReader("plain tty")); err != nil || got != "plain tty" {
		t.Fatal(got, err)
	}
	large := strings.Repeat("z", 1<<20)
	if got, err := logText(strings.NewReader(large)); err != nil || len(got) > 130<<10 || !strings.HasSuffix(got, "已截断") {
		t.Fatal("log bounds", err)
	}
	name := filepath.Join(t.TempDir(), "error.log")
	if err := os.WriteFile(name, []byte(large+"\n"+strings.Repeat("ok\n", 201)), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := tailLog(name, 200); err != nil || got != strings.TrimSuffix(strings.Repeat("ok\n", 200), "\n") {
		t.Fatal("tail", err)
	}
}

func TestContainerValidation(t *testing.T) {
	a := dockerInput{Name: "demo", Image: "reg.example.com:5000/group/foo:tag", Restart: "unless-stopped", Env: "P=foo\nS=A=B", Mounts: "demo:/data:ro", Ports: "123:456 53:53/udp", MemoryMB: 64}
	cfg, err := a.config()
	if err != nil {
		t.Fatal(err)
	}
	jsonConfig, _ := json.Marshal(cfg)
	for _, term := range []string{"127.0.0.1", "456/tcp", "53/udp", "demo:/data:ro", "67108864"} {
		if !bytes.Contains(jsonConfig, []byte(term)) {
			t.Errorf("missing %q", term)
		}
	}
	for _, f := range []func(*dockerInput){
		func(a *dockerInput) { a.Mounts = "/srv/../etc:/data" },
		func(a *dockerInput) { a.Mounts = "demo:/data:invalid" },
		func(a *dockerInput) { a.Ports = "123:123 123:124/tcp" },
		func(a *dockerInput) { a.Ports = "1:65536" },
		func(a *dockerInput) { a.Ports = "80:80/foo" },
		func(a *dockerInput) { a.Image = "abc/../def:4" },
		func(a *dockerInput) { a.Name = "../.." },
		func(a *dockerInput) { a.Network = "host" },
		func(a *dockerInput) { a.Env = "BROKEN" },
		func(a *dockerInput) { a.MemoryMB = -1 },
	} {
		bad := a
		f(&bad)
		if _, err := bad.config(); err == nil {
			t.Errorf("invalid input %#v", bad)
		}
	}
	a.Mounts = "/srv/网站:/data:ro"
	a.Network = "host"
	a.Ports = ""
	if _, err := a.config(); err != nil {
		t.Fatal(err)
	}
}

type dockerRoundTrip func(r *http.Request) (*http.Response, error)

func (fn dockerRoundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

func TestDockerAPI(t *testing.T) {
	old := dockerClient
	defer func() { dockerClient = old }()
	var calls []string
	const id = "0123456789abcdef"
	dockerClient = &http.Client{Transport: dockerRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls = append(calls, r.Method+" "+r.URL.RequestURI())
		status := 200
		body := ""
		switch r.URL.Path {
		case "/v1.49/containers/create":
			body = `{"Id":"` + id + `"}`
		case "/v1.49/containers/" + id + "/start":
			status = 204
		case "/v1.49/images/create":
			body = `{"error":"registry failed"}`
		default:
			status = 404
			body = `{"message":"missing"}`
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	d := engine{ctx: context.Background(), base: "/v1.49"}
	if err := d.change(dockerInput{Op: "create", Name: "demo", Image: "nginx", Restart: "no"}); err != nil {
		t.Fatal(err)
	}
	if err := d.change(dockerInput{Op: "pull", Image: "nginx"}); err == nil || err.Error() != "registry failed" {
		t.Fatal(err)
	}
	if err := d.change(dockerInput{Op: "stop", ID: id}); err == nil || err.Error() != "missing" {
		t.Fatal(err)
	}
	if err := d.change(dockerInput{Op: "remove", ID: "../../api"}); err == nil {
		t.Fatal("path injection")
	}
	want := []string{"POST /v1.49/containers/create?name=demo", "POST /v1.49/containers/" + id + "/start", "POST /v1.49/images/create?fromImage=nginx&tag=latest", "POST /v1.49/containers/" + id + "/stop"}
	if strings.Join(calls, ",") != strings.Join(want, ",") {
		t.Fatal(calls)
	}
}

func TestPullOnCreate(t *testing.T) {
	old := dockerClient
	defer func() { dockerClient = old }()
	for _, tc := range []struct {
		status   int
		failPull bool
		want     string
	}{
		{200, false, "inspect create start"},
		{404, false, "inspect pull create start"},
		{404, true, "inspect pull"},
		{500, false, "inspect"},
	} {
		var calls []string
		dockerClient = &http.Client{Transport: dockerRoundTrip(func(r *http.Request) (*http.Response, error) {
			code, body := 200, "{}"
			switch r.URL.Path {
			case "/images/reg.example:5000/demo/web:2/json":
				calls = append(calls, "inspect")
				code = tc.status
			case "/images/create":
				calls = append(calls, "pull")
				if r.URL.Query().Get("fromImage") != "reg.example:5000/demo/web" || r.URL.Query().Get("tag") != "2" {
					t.Fatal("invalid pull", r.URL)
				}
				if tc.failPull {
					body = `{"error":"pull denied"}`
				}
			case "/containers/create":
				calls = append(calls, "create")
				body = `{"Id":"abcdef123456"}`
			case "/containers/abcdef123456/start":
				calls = append(calls, "start")
			default:
				t.Fatal("unexpected request", r.URL)
			}
			return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}, nil
		})}
		err := (engine{ctx: t.Context()}).change(dockerInput{Op: "create", Image: "reg.example:5000/demo/web:2", Name: "web", Restart: "no", PullMissing: true})
		if (err != nil) != (tc.failPull || tc.status == 500) || strings.Join(calls, " ") != tc.want {
			t.Fatalf("got %v and %v, wanted %q", calls, err, tc.want)
		}
	}
}

func TestReadOnlyPreview(t *testing.T) {
	if linux {
		t.Skip("Windows preview test")
	}
	mux := http.NewServeMux()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := Register(t.Context(), mux, db); err != nil {
		t.Fatal(err)
	}
	for _, resource := range []string{"docker/containers", "sites/list", "sites/certificates"} {
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, httptest.NewRequest("GET", "/api/"+resource, nil))
		if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"installed":false`) {
			t.Fatal(rr.Code, rr.Body.String())
		}
	}
	for _, service := range []string{"sites", "docker"} {
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, httptest.NewRequest("POST", "/api/"+service+"/action", strings.NewReader(`{"op":"install"}`)))
		if rr.Code != 400 {
			t.Fatal(rr.Code)
		}
	}
}
