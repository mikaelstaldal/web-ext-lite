package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/mikaelstaldal/web-ext-lite/internal/amo/amotest"
	"github.com/mikaelstaldal/web-ext-lite/internal/rdp/rdptest"
)

// fakeFirefoxEnv makes the test binary act as Firefox; its value is the file the fake writes its state to.
const fakeFirefoxEnv = "WEB_EXT_LITE_FAKE_FIREFOX"

type fakeState struct {
	Args      []string `json:"args"`
	PrefsOK   bool     `json:"prefsOk"`
	Installed []string `json:"installed"`
	Reloads   int      `json:"reloads"`
}

func TestMain(m *testing.M) {
	if state := os.Getenv(fakeFirefoxEnv); state != "" {
		os.Exit(fakeFirefox(state, os.Args[1:]))
	}
	connectRetry = 10 * time.Millisecond
	watchInterval = 20 * time.Millisecond
	stopTimeout = 5 * time.Second
	os.Exit(m.Run())
}

// fakeFirefox serves the debugger protocol on the port it is given and records what happens. With
// FAKE_MODE=exit-after-install it quits after the install, with FAKE_MODE=fail it fails at once.
func fakeFirefox(statePath string, args []string) int {
	mode := os.Getenv("FAKE_MODE")
	if mode == "fail" {
		return 3
	}
	var port, profile string
	for i := 0; i+1 < len(args); i++ {
		switch args[i] {
		case "-start-debugger-server":
			port = args[i+1]
		case "-profile":
			profile = args[i+1]
		}
	}
	userJS, _ := os.ReadFile(filepath.Join(profile, "user.js"))
	st := fakeState{Args: args, PrefsOK: bytes.Contains(userJS, []byte(`user_pref("devtools.debugger.remote-enabled", true);`))}
	l, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		return 4
	}
	srv := &rdptest.Server{AddonID: "fake@example.com"}
	go srv.Serve(l)
	term := make(chan os.Signal, 1)
	signal.Notify(term, syscall.SIGTERM)
	for {
		st.Installed, st.Reloads = srv.Installed(), srv.Reloads()
		data, _ := json.Marshal(st)
		_ = os.WriteFile(statePath+".tmp", data, 0o644)
		_ = os.Rename(statePath+".tmp", statePath)
		if mode == "exit-after-install" && len(st.Installed) > 0 {
			return 0
		}
		select {
		case <-term:
			return 0
		case <-time.After(10 * time.Millisecond):
		}
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func testEnv(vars map[string]string) (*environment, *syncBuffer, *syncBuffer) {
	out, errOut := &syncBuffer{}, &syncBuffer{}
	return &environment{
		stdin: strings.NewReader(""), stdout: out, stderr: errOut,
		getenv: func(k string) string { return vars[k] },
	}, out, errOut
}

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

const testManifest = `{
  "manifest_version": 3,
  "name": "__MSG_extName__",
  "version": "1.2.3",
  "default_locale": "en",
  "browser_specific_settings": {"gecko": {"id": "test@example.com",
    "data_collection_permissions": {"required": ["none"]}}},
  "background": {"scripts": ["bg.js"]}
}`

func extension(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"manifest.json":             testManifest,
		"_locales/en/messages.json": `{"extName": {"message": "My Test Ext"}}`,
		"bg.js":                     "console.log(1);\n",
	})
	return dir
}

func zipNames(t *testing.T, path string) []string {
	t.Helper()
	r, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var names []string
	for _, f := range r.File {
		names = append(names, f.Name)
	}
	sort.Strings(names)
	return names
}

func TestUsage(t *testing.T) {
	env, out, errOut := testEnv(nil)
	if code := runMain(context.Background(), env, nil); code != 2 || !strings.Contains(errOut.String(), "Commands:") {
		t.Errorf("no args: %d %q", code, errOut.String())
	}
	if code := runMain(context.Background(), env, []string{"bogus"}); code != 2 {
		t.Errorf("unknown command: %d", code)
	}
	if code := runMain(context.Background(), env, []string{"build", "--help"}); code != 0 ||
		!strings.Contains(out.String(), "-s, --source-dir DIR") {
		t.Errorf("build --help: %d %q", code, out.String())
	}
	if code := runMain(context.Background(), env, []string{"build", "--bogus"}); code != 2 {
		t.Errorf("bad option: %d", code)
	}
	if code := runMain(context.Background(), env, []string{"build", "extra"}); code != 2 {
		t.Errorf("positional argument: %d", code)
	}
}

func TestBuild(t *testing.T) {
	src := extension(t)
	writeFiles(t, src, map[string]string{".amo-upload-uuid": "{}", "notes.txt": "x"})
	out := t.TempDir()
	env, stdout, stderr := testEnv(map[string]string{"WEB_EXT_ARTIFACTS_DIR": out})
	code := runMain(context.Background(), env, []string{"build", "-s", src, "-i", "*.txt"})
	if code != 0 {
		t.Fatalf("build: %d %s", code, stderr.String())
	}
	dest := filepath.Join(out, "my_test_ext-1.2.3.zip")
	if !strings.Contains(stdout.String(), dest) {
		t.Errorf("output %q", stdout.String())
	}
	if got := strings.Join(zipNames(t, dest), " "); got != "_locales/en/messages.json bg.js manifest.json" {
		t.Errorf("entries: %s", got)
	}
	if code := runMain(context.Background(), env, []string{"build", "-s", src}); code != 1 ||
		!strings.Contains(stderr.String(), "--overwrite-dest") {
		t.Errorf("second build: %d %s", code, stderr.String())
	}
	if code := runMain(context.Background(), env, []string{"build", "-s", src, "--overwrite-dest",
		"--filename", "{browser_specific_settings.gecko.id}.xpi"}); code != 0 {
		t.Errorf("template build: %d %s", code, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(out, "test_example.com.xpi")); err != nil {
		t.Error(err)
	}
	for _, bad := range []string{"{name}.txt", "../{name}.zip", "{nothing}.zip"} {
		if code := runMain(context.Background(), env, []string{"build", "-s", src, "-n", bad}); code == 0 {
			t.Errorf("template %q accepted", bad)
		}
	}
}

func TestBuildExcludesArtifactsInsideSource(t *testing.T) {
	src := extension(t)
	env, _, stderr := testEnv(nil)
	art := filepath.Join(src, "out")
	writeFiles(t, art, map[string]string{"old.txt": "x"})
	if code := runMain(context.Background(), env, []string{"build", "-s", src, "-a", art}); code != 0 {
		t.Fatalf("build: %s", stderr.String())
	}
	if got := strings.Join(zipNames(t, filepath.Join(art, "my_test_ext-1.2.3.zip")), " "); strings.Contains(got, "out/") {
		t.Errorf("artifacts packaged: %s", got)
	}
}

func TestLint(t *testing.T) {
	src := extension(t)
	env, out, _ := testEnv(nil)
	if code := runMain(context.Background(), env, []string{"lint", "-s", src}); code != 0 {
		t.Errorf("lint of a good extension: %d\n%s", code, out.String())
	}
	writeFiles(t, src, map[string]string{"bg.js": "eval(x)\n"})
	if code := runMain(context.Background(), env, []string{"lint", "-s", src}); code != 0 {
		t.Errorf("warnings fail without -w: %d", code)
	}
	if code := runMain(context.Background(), env, []string{"lint", "-s", src, "-w"}); code != 1 {
		t.Errorf("warnings do not fail with -w: %d", code)
	}
	out2 := &syncBuffer{}
	env.stdout = out2
	writeFiles(t, src, map[string]string{"manifest.json": `{"manifest_version": 3}`})
	if code := runMain(context.Background(), env, []string{"lint", "-s", src, "--output", "json"}); code != 1 {
		t.Errorf("errors do not fail: %d", code)
	}
	var res map[string]any
	if err := json.Unmarshal([]byte(out2.String()), &res); err != nil {
		t.Errorf("json output: %v\n%s", err, out2.String())
	}
}

func TestSign(t *testing.T) {
	srv := amotest.New("key", "secret")
	defer srv.Close()
	src := extension(t)
	out := t.TempDir()
	source := filepath.Join(t.TempDir(), "src.zip")
	writeFiles(t, filepath.Dir(source), map[string]string{"src.zip": "source", "meta.json": `{"version": {"license": "MIT"}}`})
	env, stdout, stderr := testEnv(map[string]string{"WEB_EXT_API_KEY": "key", "WEB_EXT_API_SECRET": "secret"})
	args := []string{"sign", "-s", src, "-a", out, "--channel", "unlisted", "--amo-base-url", srv.APIURL(),
		"--upload-source-code", source, "--amo-metadata", filepath.Join(filepath.Dir(source), "meta.json")}
	if code := runMain(context.Background(), env, args); code != 0 {
		t.Fatalf("sign: %d\n%s\n%s", code, stdout.String(), stderr.String())
	}
	if b, err := os.ReadFile(filepath.Join(out, "signed-1.0.xpi")); err != nil || string(b) != "signed xpi" {
		t.Errorf("signed file: %q %v", b, err)
	}
	if srv.Uploads() != 1 || len(srv.Sources()) != 1 {
		t.Errorf("uploads %d, sources %v", srv.Uploads(), srv.Sources())
	}
	if v := srv.Submitted()[0]["version"].(map[string]any); v["license"] != "MIT" || v["upload"] != "uuid1" {
		t.Errorf("submitted %v", v)
	}
	// Signing the same files again reuses the upload.
	if code := runMain(context.Background(), env, args); code != 0 {
		t.Fatalf("second sign: %s", stderr.String())
	}
	if srv.Uploads() != 1 {
		t.Errorf("uploaded again: %d", srv.Uploads())
	}
	// Changed files are uploaded again.
	writeFiles(t, src, map[string]string{"bg.js": "changed"})
	if code := runMain(context.Background(), env, args); code != 0 || srv.Uploads() != 2 {
		t.Errorf("third sign: %d, uploads %d", code, srv.Uploads())
	}
	if errs := srv.Errors(); len(errs) > 0 {
		t.Errorf("server saw problems: %v", errs)
	}

	env2, _, stderr2 := testEnv(nil)
	if code := runMain(context.Background(), env2, []string{"sign", "-s", src, "--channel", "unlisted"}); code != 2 ||
		!strings.Contains(stderr2.String(), "--api-key") {
		t.Errorf("sign without keys: %d %s", code, stderr2.String())
	}
}

func TestSignResumesAfterApprovalTimeout(t *testing.T) {
	srv := amotest.New("key", "secret")
	defer srv.Close()
	srv.NeverSigned = true
	src := extension(t)
	out := t.TempDir()
	env, stdout, stderr := testEnv(map[string]string{"WEB_EXT_API_KEY": "key", "WEB_EXT_API_SECRET": "secret"})
	args := []string{"sign", "-s", src, "-a", out, "--channel", "unlisted", "--amo-base-url", srv.APIURL(),
		"--approval-timeout", "50"}
	if code := runMain(context.Background(), env, args); code != 1 || !strings.Contains(stderr.String(), "timed out") {
		t.Fatalf("first sign: %d\n%s\n%s", code, stdout.String(), stderr.String())
	}
	cache, _ := os.ReadFile(filepath.Join(src, uploadCacheFile))
	if strings.Contains(string(cache), "key") || strings.Contains(string(cache), "secret") {
		t.Errorf("credentials in the cache: %s", cache)
	}
	srv.NeverSigned = false
	if code := runMain(context.Background(), env, args[:len(args)-2]); code != 0 {
		t.Fatalf("resumed sign: %d\n%s", code, stderr.String())
	}
	if srv.Uploads() != 1 || len(srv.Submitted()) != 1 {
		t.Errorf("uploads %d, submissions %d", srv.Uploads(), len(srv.Submitted()))
	}
	if _, err := os.Stat(filepath.Join(out, "signed-1.0.xpi")); err != nil {
		t.Error(err)
	}
	if errs := srv.Errors(); len(errs) > 0 {
		t.Errorf("server saw problems: %v", errs)
	}
}

func TestSignNoWait(t *testing.T) {
	srv := amotest.New("key", "secret")
	defer srv.Close()
	srv.NeverSigned = true
	env, stdout, stderr := testEnv(nil)
	args := []string{"sign", "-s", extension(t), "-a", t.TempDir(), "--channel", "listed", "--api-key", "key",
		"--api-secret", "secret", "--amo-base-url", srv.APIURL(), "--approval-timeout", "0"}
	if code := runMain(context.Background(), env, args); code != 0 || !strings.Contains(stdout.String(), "/edit/42") {
		t.Errorf("sign: %d\n%s\n%s", code, stdout.String(), stderr.String())
	}
}

type runResult struct {
	code   int
	stdout *syncBuffer
	stderr *syncBuffer
}

func startRun(t *testing.T, ctx context.Context, mode string, stdin io.Reader, extra ...string) (string, <-chan runResult) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(t.TempDir(), "state.json")
	t.Setenv(fakeFirefoxEnv, state)
	t.Setenv("FAKE_MODE", mode)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	env, out, errOut := testEnv(nil)
	env.stdin = stdin
	src := extension(t)
	args := append([]string{"run", "-s", src, "--firefox", exe, "--pref", "custom.pref=7", "-u", "https://example.com/"}, extra...)
	done := make(chan runResult, 1)
	go func() { done <- runResult{runMain(ctx, env, args), out, errOut} }()
	return state, done
}

func readState(t *testing.T, path string, cond func(fakeState) bool) fakeState {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var st fakeState
		if data, err := os.ReadFile(path); err == nil && json.Unmarshal(data, &st) == nil && cond(st) {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for the fake Firefox; last state: %+v", st)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRunReloadsAndStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stdinR, stdinW := io.Pipe()
	state, done := startRun(t, ctx, "", stdinR)
	st := readState(t, state, func(s fakeState) bool { return len(s.Installed) == 1 })
	if !st.PrefsOK {
		t.Error("user.js lacks the debugger preferences")
	}
	args := strings.Join(st.Args, " ")
	if !strings.Contains(args, "--url https://example.com/") || !strings.Contains(args, "-no-remote") {
		t.Errorf("Firefox args: %s", args)
	}
	src := st.Installed[0]
	userJS, err := os.ReadFile(filepath.Join(profileArg(st.Args), "user.js"))
	if err != nil || !strings.Contains(string(userJS), `user_pref("custom.pref", 7);`) {
		t.Errorf("user.js: %s %v", userJS, err)
	}

	// A changed file reloads the extension.
	time.Sleep(3 * watchInterval)
	writeFiles(t, src, map[string]string{"bg.js": "console.log(2);\n"})
	readState(t, state, func(s fakeState) bool { return s.Reloads == 1 })
	// So does "r" on standard input.
	if _, err := io.WriteString(stdinW, "r\n"); err != nil {
		t.Fatal(err)
	}
	readState(t, state, func(s fakeState) bool { return s.Reloads == 2 })

	cancel()
	select {
	case r := <-done:
		if r.code != 0 {
			t.Errorf("run: %d\n%s", r.code, r.stderr.String())
		}
		if !strings.Contains(r.stdout.String(), "Installed "+src) {
			t.Errorf("stdout: %s", r.stdout.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatal("run did not stop")
	}
	if _, err := os.Stat(profileArg(st.Args)); !os.IsNotExist(err) {
		t.Errorf("temporary profile not removed: %v", err)
	}
	_ = stdinW.Close()
}

func profileArg(args []string) string {
	for i := range args {
		if args[i] == "-profile" && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

func TestRunEndsWhenFirefoxExits(t *testing.T) {
	state, done := startRun(t, context.Background(), "exit-after-install", strings.NewReader(""), "--no-input", "--no-reload")
	select {
	case r := <-done:
		if r.code != 0 || !strings.Contains(r.stdout.String(), "Firefox closed") {
			t.Errorf("run: %d\n%s\n%s", r.code, r.stdout.String(), r.stderr.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatal("run did not end")
	}
	st := readState(t, state, func(fakeState) bool { return true })
	if _, err := os.Stat(profileArg(st.Args)); !os.IsNotExist(err) {
		t.Errorf("temporary profile not removed: %v", err)
	}
}

func TestRunFirefoxFails(t *testing.T) {
	_, done := startRun(t, context.Background(), "fail", strings.NewReader(""), "--no-input")
	select {
	case r := <-done:
		if r.code != 1 || !strings.Contains(r.stderr.String(), "exited before") {
			t.Errorf("run: %d\n%s", r.code, r.stderr.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatal("run did not end")
	}
}

func TestRunOptionChecks(t *testing.T) {
	env, _, _ := testEnv(nil)
	for _, args := range [][]string{
		{"run", "-t", "chromium"},
		{"run", "--pre-install"},
		{"run", "--keep-profile-changes"},
		{"run", "--profile-create-if-missing", "-p", "x"},
		{"run", "--pref", "xpinstall.signatures.required=true"},
	} {
		if code := runMain(context.Background(), env, args); code != 2 {
			t.Errorf("%v: %d", args, code)
		}
	}
}

func TestKeepProfileChanges(t *testing.T) {
	profile := filepath.Join(t.TempDir(), "p")
	state, done := startRun(t, context.Background(), "exit-after-install", strings.NewReader(""),
		"--no-input", "-p", profile, "--keep-profile-changes", "--profile-create-if-missing")
	r := <-done
	if r.code != 0 {
		t.Fatalf("run: %d %s", r.code, r.stderr.String())
	}
	st := readState(t, state, func(fakeState) bool { return true })
	if profileArg(st.Args) != profile {
		t.Errorf("profile %s, want %s", profileArg(st.Args), profile)
	}
	if _, err := os.Stat(filepath.Join(profile, "user.js")); err != nil {
		t.Errorf("kept profile lost: %v", err)
	}
}

func TestEnvName(t *testing.T) {
	if got := envName("source-dir"); got != "WEB_EXT_SOURCE_DIR" {
		t.Error(got)
	}
	if strconv.Itoa(len(commands)) != "4" {
		t.Error("commands")
	}
}
