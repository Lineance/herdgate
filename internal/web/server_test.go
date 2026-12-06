package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent-hub/internal/config"
	"agent-hub/internal/herdr"
	"agent-hub/internal/store"
)

type fakeHC struct {
	runArgs [][]string
}

func (f *fakeHC) runner(argv ...string) (string, error) {
	if len(argv) > 1 && argv[1] == "run" {
		cp := append([]string(nil), argv...)
		f.runArgs = append(f.runArgs, cp)
	}
	return `{"terminals":[]}`, nil
}

func testHub(t *testing.T, token string) (*fakeHC, *httptest.Server) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "daily")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "prompt.md"), []byte("do it"), 0o644); err != nil {
		t.Fatal(err)
	}

	f := &fakeHC{}
	cfg := config.Defaults()
	cfg.Roots.Paths = []string{root}
	cfg.Listen.Token = token

	hc := herdr.Client{HC: "hc", Runner: f.runner}
	d := Deps{Cfg: cfg, HC: hc, Events: store.New(10)}
	srv := httptest.NewServer(New(d))
	t.Cleanup(srv.Close)
	return f, srv
}

func postJSON(t *testing.T, srv *httptest.Server, path, token, body string) (*http.Response, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("X-Token", token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res, out
}

func getJSON(t *testing.T, srv *httptest.Server, path string) (*http.Response, string) {
	t.Helper()
	res, err := http.Get(srv.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res, string(b)
}

func TestDispatchOK(t *testing.T) {
	f, srv := testHub(t, "tok")
	res, out := postJSON(t, srv, "/task/daily", "tok", `{"message":""}`)
	if res.StatusCode != http.StatusAccepted || out["dispatched"] != true {
		t.Fatalf("res=%d out=%v", res.StatusCode, out)
	}
	if len(f.runArgs) != 1 {
		t.Fatalf("run args = %v", f.runArgs)
	}
	if !strings.Contains(strings.Join(f.runArgs[0], " "), "daily") {
		t.Errorf("run argv = %v", f.runArgs[0])
	}
}

func TestDispatchAuth(t *testing.T) {
	_, srv := testHub(t, "tok")

	res, _ := postJSON(t, srv, "/task/daily", "", `{}`)
	if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("missing token = %d, want 401", res.StatusCode)
	}
	res, _ = postJSON(t, srv, "/task/daily", "wrong", `{}`)
	if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("wrong token = %d, want 401", res.StatusCode)
	}
}

func TestDispatchAuthDisabled(t *testing.T) {
	f, srv := testHub(t, "")
	res, _ := postJSON(t, srv, "/task/daily", "", `{}`)
	if res.StatusCode != http.StatusAccepted || len(f.runArgs) != 1 {
		t.Errorf("auth-off should dispatch, res=%d args=%v", res.StatusCode, f.runArgs)
	}
}

func TestDispatchUnknownTask(t *testing.T) {
	_, srv := testHub(t, "")
	res, _ := postJSON(t, srv, "/task/ghost", "", `{}`)
	if res.StatusCode != http.StatusNotFound {
		t.Errorf("unknown task = %d, want 404", res.StatusCode)
	}
}

func TestTasksList(t *testing.T) {
	_, srv := testHub(t, "")
	res, body := getJSON(t, srv, "/tasks")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "daily") {
		t.Errorf("tasks = %d %s", res.StatusCode, body)
	}
}

func TestDashboardAndHealth(t *testing.T) {
	_, srv := testHub(t, "")
	res, body := getJSON(t, srv, "/health")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "pass") {
		t.Errorf("health = %d %s", res.StatusCode, body)
	}
	res, body = getJSON(t, srv, "/ui")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "agent-hub") {
		t.Errorf("dashboard = %d %s", res.StatusCode, body)
	}
}
