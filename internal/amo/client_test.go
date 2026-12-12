package amo_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mikaelstaldal/web-ext-lite/internal/amo"
	"github.com/mikaelstaldal/web-ext-lite/internal/amo/amotest"
)

func setup(t *testing.T) (*amotest.Server, *amo.Client, string) {
	t.Helper()
	srv := amotest.New("user:1:2", "secret")
	t.Cleanup(srv.Close)
	c, err := amo.NewClient(srv.APIURL(), "user:1:2", "secret")
	if err != nil {
		t.Fatal(err)
	}
	c.PollInterval = time.Millisecond
	dir := t.TempDir()
	pkg := filepath.Join(dir, "a-1.0.zip")
	if err := os.WriteFile(pkg, []byte("zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	return srv, c, pkg
}

func TestSignFlow(t *testing.T) {
	srv, c, pkg := setup(t)
	ctx := context.Background()
	uuid, err := c.UploadPackage(ctx, pkg, "unlisted")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.WaitForValidation(ctx, uuid, time.Second); err != nil {
		t.Fatal(err)
	}
	v, err := c.SubmitVersion(ctx, "a@example.com", uuid,
		map[string]any{"version": map[string]any{"license": "MIT"}, "categories": []string{"x"}})
	if err != nil {
		t.Fatal(err)
	}
	if v.ID != 42 {
		t.Errorf("version id = %d", v.ID)
	}
	sub := srv.Submitted()[0]
	version := sub["version"].(map[string]any)
	if version["upload"] != uuid || version["license"] != "MIT" || sub["categories"] == nil {
		t.Errorf("submitted %v", sub)
	}
	if err := c.UploadSource(ctx, "a@example.com", v.ID, pkg); err != nil {
		t.Fatal(err)
	}
	fileURL, err := c.WaitForSignedFile(ctx, "a@example.com", v.ID, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	dest, err := c.Download(ctx, fileURL, out)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dest); string(b) != "signed xpi" || filepath.Base(dest) != "signed-1.0.xpi" {
		t.Errorf("downloaded %s: %q", dest, b)
	}
	if errs := srv.Errors(); len(errs) > 0 {
		t.Errorf("server saw problems: %v", errs)
	}
}

func TestValidationFailure(t *testing.T) {
	srv, c, pkg := setup(t)
	srv.Invalid = true
	ctx := context.Background()
	uuid, err := c.UploadPackage(ctx, pkg, "unlisted")
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.WaitForValidation(ctx, uuid, time.Second)
	if err == nil || !strings.Contains(err.Error(), "bad thing") {
		t.Errorf("err = %v", err)
	}
}

func TestApprovalTimeout(t *testing.T) {
	srv, c, _ := setup(t)
	srv.NeverSigned = true
	_, err := c.WaitForSignedFile(context.Background(), "a@example.com", 42, 50*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Errorf("err = %v", err)
	}
}

func TestBadCredentials(t *testing.T) {
	_, c, pkg := setup(t)
	c.APISecret = "wrong"
	_, err := c.UploadPackage(context.Background(), pkg, "unlisted")
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Errorf("err = %v", err)
	}
}

func TestNewClientRejectsBadURL(t *testing.T) {
	for _, u := range []string{"", "ftp://x/", "nohost"} {
		if _, err := amo.NewClient(u, "k", "s"); err == nil {
			t.Errorf("NewClient(%q) succeeded", u)
		}
	}
}

func TestPollDeadlineEndsRequest(t *testing.T) {
	srv, c, _ := setup(t)
	srv.StatusDelay = time.Minute
	start := time.Now()
	_, err := c.WaitForSignedFile(context.Background(), "a@example.com", 42, 100*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Errorf("err = %v", err)
	}
	if time.Since(start) > 10*time.Second {
		t.Errorf("took %s", time.Since(start))
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.WaitForSignedFile(ctx, "a@example.com", 42, time.Second); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: err = %v", err)
	}
}
