package web

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Lineance/herdgate/internal/config"
	"github.com/Lineance/herdgate/internal/herdr"
	"github.com/Lineance/herdgate/internal/store"
)

// fakeHC simulates the herdr side: run registers a live terminal, rm removes
// it, ls reports the state. Everything is recorded for assertions.
type fakeHC struct {
	mu        sync.Mutex
	terminals []herdr.Terminal
	runArgs   [][]string
	started   string
}

func (f *fakeHC) runner(argv ...string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(argv) == 0 || argv[0] != "hc" {
		return "", fmt.Errorf("unexpected invocation %v", argv)
	}
	switch argv[1] {
	case "ls":
		doc := strings.Builder{}
		doc.WriteString(`{"terminals":[`)
		for i, tm := range f.terminals {
			if i > 0 {
				doc.WriteString(",")
			}
			fmt.Fprintf(&doc, `{"address":%q,"name":%q,"state":%q,"started":%q}`,
				tm.Address, tm.Name, tm.State, tm.Started)
		}
		doc.WriteString("]}")
		return doc.String(), nil
	case "run":
		cp := append([]string(nil), argv...)
		f.runArgs = append(f.runArgs, cp)
		name := ""
		for i, a := range argv {
			if a == "--name" && i+1 < len(argv) {
				name = argv[i+1]
			}
		}
		f.terminals = append(f.terminals, herdr.Terminal{
			Address: "t-" + name, Name: name, State: "live", Started: f.started,
		})
		return "", nil
	case "rm":
		target := argv[len(argv)-1]
		kept := f.terminals[:0]
		for _, tm := range f.terminals {
			if tm.Name != target && tm.Address != target {
				kept = append(kept, tm)
			}
		}
		f.terminals = kept
		return "", nil
	}
	return `{"terminals":[]}`, nil
}

func (f *fakeHC) liveTerminal(name string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, tm := range f.terminals {
		if (tm.Name == name || tm.Address == name) && tm.State == "live" {
			return true
		}
	}
	return false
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

	f := &fakeHC{started: time.Now().Format("2006-01-02 15:04:05")}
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
	req.Header.Set("Content-Type", "application/json")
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

func getBody(t *testing.T, srv *httptest.Server, path string) (*http.Response, string) {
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

func TestGuardCookieFallback(t *testing.T) {
	_, srv := testHub(t, "tok")

	// valid hubtoken cookie authenticates like the X-Token header; dispatch
	// replies 202 Accepted (async)
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/task/daily", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(&http.Cookie{Name: "hubtoken", Value: "tok"})
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusAccepted {
		t.Errorf("valid cookie = %d, want 202", res.StatusCode)
	}

	// a wrong cookie must not authenticate
	req2, err := http.NewRequest(http.MethodPost, srv.URL+"/task/daily", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	req2.AddCookie(&http.Cookie{Name: "hubtoken", Value: "bad"})
	res2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res2.Body.Close() }()
	if res2.StatusCode != http.StatusUnauthorized {
		t.Errorf("bad cookie = %d, want 401", res2.StatusCode)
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
	res, body := getBody(t, srv, "/tasks")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "daily") {
		t.Errorf("tasks = %d %s", res.StatusCode, body)
	}
}

// every onclick/oninput handler referenced in the template must be defined in
// the script block (regression: rmAgent referenced a missing field, and
// saveToken took .value of a string arg and stored garbage)
func TestDashboardJSHandlersDefined(t *testing.T) {
	useRe := regexp.MustCompile(`on(?:click|input)="(\w+)\(`)
	defRe := regexp.MustCompile(`function (\w+)\(`)
	defined := map[string]bool{}
	for _, m := range defRe.FindAllStringSubmatch(dashHTML, -1) {
		defined[m[1]] = true
	}
	for _, m := range useRe.FindAllStringSubmatch(dashHTML, -1) {
		if !defined[m[1]] {
			t.Errorf("handler %q used in HTML but not defined in script", m[1])
		}
	}
}

func TestDashboardAndHealth(t *testing.T) {
	_, srv := testHub(t, "")
	res, body := getBody(t, srv, "/health")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "pass") {
		t.Errorf("health = %d %s", res.StatusCode, body)
	}
	res, body = getBody(t, srv, "/ui")
	// full render only: a template exec error truncates mid-page and drops
	// the whole script block (regression: rmAgent referenced a missing field)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "</html>") {
		t.Errorf("dashboard = %d, rendered %d bytes, want full page", res.StatusCode, len(body))
	}
}

func TestAgentRm(t *testing.T) {
	f, srv := testHub(t, "tok")

	res, out := postJSON(t, srv, "/task/daily", "tok", `{"message":""}`)
	if res.StatusCode != http.StatusAccepted || out["dispatched"] != true {
		t.Fatalf("res=%d out=%v", res.StatusCode, out)
	}
	if !f.liveTerminal("daily") {
		t.Fatal("terminal should be live after dispatch")
	}

	res, err := http.DefaultClient.Do(mustReq(t, srv, http.MethodPost, "/agents/daily/rm", "tok"))
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Errorf("rm = %d, want 200", res.StatusCode)
	}
	if f.liveTerminal("daily") {
		t.Error("terminal should be removed from fake state")
	}
}

func TestAgentRmAuth(t *testing.T) {
	_, srv := testHub(t, "tok") // token ON: rm without token must 401
	res, err := http.DefaultClient.Do(mustReq(t, srv, http.MethodPost, "/agents/daily/rm", ""))
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("no token = %d, want 401", res.StatusCode)
	}
}

func mustReq(t *testing.T, srv *httptest.Server, method, path, token string) *http.Request {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("X-Token", token)
	}
	return req
}

// testHubNotify adds a notify dir with one channel script (body passed in)
// and registers the channel on the daily task; the hub Log points into a
// temp dir. bindAddr simulates the deployment binding (degradation path).
const dailyNotifyToml = "[[notify]]\nname = \"chan\"\nscript = \"chan.sh\"\n"

func testHubNotify(t *testing.T, token, bindAddr, taskToml, script string) (*fakeHC, *httptest.Server) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "daily")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "prompt.md"), []byte("do it"), 0o644); err != nil {
		t.Fatal(err)
	}
	if taskToml != "" {
		if err := os.WriteFile(filepath.Join(dir, "task.toml"), []byte(taskToml), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	notifyDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(notifyDir, "chan.sh"), []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}

	f := &fakeHC{started: time.Now().Format("2006-01-02 15:04:05")}
	cfg := config.Defaults()
	cfg.Roots.Paths = []string{root}
	cfg.Listen.Token = token
	cfg.Listen.Addr = bindAddr
	cfg.Notify.Dir = notifyDir

	hc := herdr.Client{HC: "hc", Runner: f.runner}
	d := Deps{Cfg: cfg, HC: hc, Events: store.New(10), Log: store.NewLog(t.TempDir())}
	srv := httptest.NewServer(New(d))
	t.Cleanup(srv.Close)
	return f, srv
}

func TestSendLoopbackTrusted(t *testing.T) {
	_, srv := testHubNotify(t, "tok", "127.0.0.1:8090", dailyNotifyToml, "printf '%s' \"$(cat)\"\n")

	// a loopback peer needs no token even with auth enabled
	res, out := postJSON(t, srv, "/task/daily/send", "", `{"channel":"chan","text":"hi"}`)
	if res.StatusCode != http.StatusOK || out["sent"] != true {
		t.Fatalf("send = %d %v, want 200 sent", res.StatusCode, out)
	}
	if out["detail"] != "hi" {
		t.Errorf("detail = %v, want the script's stdout", out["detail"])
	}
}

func TestSendNonLoopbackBindDegradesToToken(t *testing.T) {
	_, srv := testHubNotify(t, "tok", "0.0.0.0:8090", dailyNotifyToml, "exit 0\n")

	res, _ := postJSON(t, srv, "/task/daily/send", "", `{"channel":"chan","text":"hi"}`)
	if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("non-loopback bind without token = %d, want 401", res.StatusCode)
	}
	res, _ = postJSON(t, srv, "/task/daily/send", "tok", `{"channel":"chan","text":"hi"}`)
	if res.StatusCode != http.StatusOK {
		t.Errorf("non-loopback bind with token = %d, want 200", res.StatusCode)
	}
}

func TestSendUnknownTaskOrChannel(t *testing.T) {
	_, srv := testHubNotify(t, "", "127.0.0.1:8090", dailyNotifyToml, "exit 0\n")
	res, _ := postJSON(t, srv, "/task/daily/send", "", `{"channel":"ghost","text":"hi"}`)
	if res.StatusCode != http.StatusNotFound {
		t.Errorf("unknown channel = %d, want 404", res.StatusCode)
	}
	res, _ = postJSON(t, srv, "/task/ghost/send", "", `{"channel":"chan","text":"hi"}`)
	if res.StatusCode != http.StatusNotFound {
		t.Errorf("unknown task = %d, want 404", res.StatusCode)
	}
}

func TestSendValidation(t *testing.T) {
	_, srv := testHubNotify(t, "", "127.0.0.1:8090", dailyNotifyToml, "exit 0\n")
	res, _ := postJSON(t, srv, "/task/daily/send", "", `{"text":"no channel"}`)
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("missing channel = %d, want 400", res.StatusCode)
	}
	res, _ = postJSON(t, srv, "/task/daily/send", "", `{"channel":"chan","text":""}`)
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("empty text = %d, want 400", res.StatusCode)
	}
}

func TestSendDisabledWhenNoNotifyDir(t *testing.T) {
	_, srv := testHub(t, "")
	res, _ := postJSON(t, srv, "/task/daily/send", "", `{"channel":"chan","text":"hi"}`)
	if res.StatusCode != http.StatusNotFound {
		t.Errorf("notify disabled = %d, want 404", res.StatusCode)
	}
}

func TestSendScriptFailure(t *testing.T) {
	_, srv := testHubNotify(t, "", "127.0.0.1:8090", dailyNotifyToml, "echo boom >&2\nexit 4\n")
	res, out := postJSON(t, srv, "/task/daily/send", "", `{"channel":"chan","text":"hi"}`)
	if res.StatusCode != http.StatusBadGateway {
		t.Fatalf("failing script = %d, want 502", res.StatusCode)
	}
	if out["detail"] != "boom\n" {
		t.Errorf("detail = %v, want the script's stderr", out["detail"])
	}
}

func TestSendRateLimit(t *testing.T) {
	_, srv := testHubNotify(t, "", "127.0.0.1:8090", dailyNotifyToml, "exit 0\n")
	for i := 0; i < 30; i++ {
		res, _ := postJSON(t, srv, "/task/daily/send", "", `{"channel":"chan","text":"hi"}`)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("request %d = %d, want 200", i+1, res.StatusCode)
		}
	}
	res, _ := postJSON(t, srv, "/task/daily/send", "", `{"channel":"chan","text":"hi"}`)
	if res.StatusCode != http.StatusTooManyRequests {
		t.Errorf("request 31 = %d, want 429", res.StatusCode)
	}
}

func TestSendTraversalRejected(t *testing.T) {
	// finding #1: a synced task.toml cannot escape the notify dir
	_, srv := testHubNotify(t, "", "127.0.0.1:8090",
		"[[notify]]\nname = \"chan\"\nscript = \"../evil.sh\"\n", "exit 0\n")
	res, _ := postJSON(t, srv, "/task/daily/send", "", `{"channel":"chan","text":"hi"}`)
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("traversal script = %d, want 400", res.StatusCode)
	}
}

func TestSendCSRFBlocked(t *testing.T) {
	_, srv := testHubNotify(t, "", "127.0.0.1:8090", dailyNotifyToml, "exit 0\n")

	// text/plain cross-origin form posts carry no preflight: the JSON
	// content-type requirement forces one, and a foreign Origin is rejected
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/task/daily/send",
		strings.NewReader(`{"channel":"chan","text":"hi"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "text/plain")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("text/plain = %d, want 415", res.StatusCode)
	}

	req2, err := http.NewRequest(http.MethodPost, srv.URL+"/task/daily/send",
		strings.NewReader(`{"channel":"chan","text":"hi"}`))
	if err != nil {
		t.Fatal(err)
	}
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("Origin", "https://evil.example")
	res2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res2.Body.Close() }()
	if res2.StatusCode != http.StatusForbidden {
		t.Errorf("foreign origin = %d, want 403", res2.StatusCode)
	}
}

func TestSendOpenBindNoTokenForbidden(t *testing.T) {
	// finding #8: an empty token on a non-loopback bind must fail closed
	_, srv := testHubNotify(t, "", "0.0.0.0:8090", dailyNotifyToml, "exit 0\n")
	res, _ := postJSON(t, srv, "/task/daily/send", "", `{"channel":"chan","text":"hi"}`)
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("open bind without token = %d, want 403", res.StatusCode)
	}
}

func TestDispatchMessageTooLong(t *testing.T) {
	// finding #13: oversized messages are rejected before entering memory
	_, srv := testHub(t, "")
	big := `{"message":"` + strings.Repeat("x", 20000) + `"}`
	res, _ := postJSON(t, srv, "/task/daily", "", big)
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("oversized message = %d, want 400", res.StatusCode)
	}
}
