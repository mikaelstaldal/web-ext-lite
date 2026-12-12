package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// TestRealFirefox runs an extension in a real Firefox, which must be in $WEB_EXT_LITE_TEST_FIREFOX. The
// extension's background script calls back to the test, which then reloads it and stops Firefox.
func TestRealFirefox(t *testing.T) {
	binary := os.Getenv("WEB_EXT_LITE_TEST_FIREFOX")
	if binary == "" {
		t.Skip("set WEB_EXT_LITE_TEST_FIREFOX to a Firefox binary to run this test")
	}
	t.Setenv(fakeFirefoxEnv, "")
	t.Setenv("MOZ_HEADLESS", "1")
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	loaded := make(chan string, 10)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		loaded <- r.URL.Query().Get("id")
	})}
	go func() { _ = srv.Serve(l) }()
	defer srv.Close()

	src := t.TempDir()
	writeFiles(t, src, map[string]string{
		"manifest.json": `{
  "manifest_version": 3, "name": "web-ext-lite test", "version": "1.0",
  "browser_specific_settings": {"gecko": {"id": "web-ext-lite-test@example.com",
    "data_collection_permissions": {"required": ["none"]}}},
  "host_permissions": ["http://127.0.0.1/*"],
  "background": {"scripts": ["bg.js"]}
}`,
		"bg.js": fmt.Sprintf("fetch('http://%s/?id=' + browser.runtime.id);\n", l.Addr()),
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdinW.Close()
	env, out, errOut := testEnv(nil)
	env.stdin = stdinR
	done := make(chan int, 1)
	go func() {
		done <- runMain(ctx, env, []string{"run", "-s", src, "--firefox", binary, "--no-reload"})
	}()
	wait := func(what string) {
		t.Helper()
		select {
		case id := <-loaded:
			if id != "web-ext-lite-test@example.com" {
				t.Errorf("%s: id %q", what, id)
			}
		case code := <-done:
			t.Fatalf("%s: run ended with %d\n%s\n%s", what, code, out.String(), errOut.String())
		case <-time.After(90 * time.Second):
			t.Fatalf("%s: timed out\n%s\n%s", what, out.String(), errOut.String())
		}
	}
	wait("first load")
	if _, err := stdinW.WriteString("r\n"); err != nil {
		t.Fatal(err)
	}
	wait("reload")
	// The reload is reported when Firefox replies, which may be after the extension has started again.
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(out.String(), "Reloaded the extension"); {
		if time.Now().After(deadline) {
			t.Fatalf("reload not reported: %s", out.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("run: %d\n%s", code, errOut.String())
		}
	case <-time.After(30 * time.Second):
		t.Fatal("run did not stop")
	}
}
