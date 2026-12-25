package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mikaelstaldal/web-ext-lite/internal/amo/amotest"
)

func TestSignCredentialFiles(t *testing.T) {
	for _, fromEnv := range []bool{false, true} {
		t.Run(map[bool]string{false: "flags", true: "environment"}[fromEnv], func(t *testing.T) {
			srv := amotest.New("key", "secret")
			defer srv.Close()
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{"key": " key\n", "secret": "secret\r\n"})
			vars := map[string]string{"WEB_EXT_API_KEY": "wrong", "WEB_EXT_API_SECRET": "wrong"}
			args := []string{"sign", "-s", extension(t), "--channel", "unlisted",
				"--amo-base-url", srv.APIURL(), "--approval-timeout", "0"}
			if fromEnv {
				vars["WEB_EXT_API_KEY_FILE"] = filepath.Join(dir, "key")
				vars["WEB_EXT_API_SECRET_FILE"] = filepath.Join(dir, "secret")
			} else {
				args = append(args, "--api-key", "wrong", "--api-secret", "wrong",
					"--api-key-file", filepath.Join(dir, "key"), "--api-secret-file", filepath.Join(dir, "secret"))
			}
			env, _, stderr := testEnv(vars)
			if code := runMain(context.Background(), env, args); code != 0 {
				t.Fatalf("sign: %d %s", code, stderr.String())
			}
		})
	}
}

func TestSignCredentialFileErrors(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"empty": " \n"})
	for _, name := range []string{"missing", "empty"} {
		t.Run(name, func(t *testing.T) {
			env, _, stderr := testEnv(nil)
			code := runMain(context.Background(), env, []string{"sign", "--api-key-file",
				filepath.Join(dir, name), "--api-secret", "secret", "--channel", "unlisted"})
			want := "no such file"
			if name == "empty" {
				want = "is empty"
			}
			if code == 0 || !strings.Contains(stderr.String(), want) {
				t.Fatalf("sign: %d %s", code, stderr.String())
			}
		})
	}
}

func TestSignDirectCredentialsOverrideEnvironmentFiles(t *testing.T) {
	srv := amotest.New("key", "secret")
	defer srv.Close()
	env, _, stderr := testEnv(map[string]string{
		"WEB_EXT_API_KEY_FILE":    filepath.Join(t.TempDir(), "missing"),
		"WEB_EXT_API_SECRET_FILE": filepath.Join(t.TempDir(), "missing"),
	})
	code := runMain(context.Background(), env, []string{"sign", "-s", extension(t),
		"--channel", "unlisted", "--amo-base-url", srv.APIURL(), "--approval-timeout", "0",
		"--api-key", "key", "--api-secret", "secret"})
	if code != 0 {
		t.Fatalf("sign: %d %s", code, stderr.String())
	}
}
