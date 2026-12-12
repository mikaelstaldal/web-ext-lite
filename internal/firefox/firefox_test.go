package firefox

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParsePref(t *testing.T) {
	cases := []struct {
		in   string
		name string
		val  any
	}{
		{"a.b=1", "a.b", 1},
		{"a.b=-2", "a.b", -2},
		{"a.b=01", "a.b", "01"},
		{"a.b=true", "a.b", true},
		{"a.b=false", "a.b", false},
		{"a.b=x=y", "a.b", "x=y"},
		{"a.b=", "a.b", ""},
		{"a.b=99999999999", "a.b", "99999999999"},
	}
	for _, c := range cases {
		name, val, err := ParsePref(c.in)
		if err != nil || name != c.name || val != c.val {
			t.Errorf("ParsePref(%q) = %q, %#v, %v", c.in, name, val, err)
		}
	}
	for _, bad := range []string{"noequals", "bad name=1", "xpinstall.signatures.required=true"} {
		if _, _, err := ParsePref(bad); err == nil {
			t.Errorf("ParsePref(%q) succeeded", bad)
		}
	}
}

func TestWriteUserJS(t *testing.T) {
	dir := t.TempDir()
	old := "// keep me\nuser_pref(\"a\", 1);\nuser_pref(\"keep\", \"x\");"
	if err := os.WriteFile(filepath.Join(dir, "user.js"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteUserJS(dir, map[string]any{"a": 2, "s": "q\"\\", "b": true}); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "user.js"))
	want := "// keep me\nuser_pref(\"keep\", \"x\");\n" +
		"user_pref(\"a\", 2);\nuser_pref(\"b\", true);\nuser_pref(\"s\", \"q\\\"\\\\\");\n"
	if string(got) != want {
		t.Errorf("user.js =\n%s\nwant\n%s", got, want)
	}
}

func TestReadProfilesINI(t *testing.T) {
	root := t.TempDir()
	ini := `[Install4F96D1932A9F858E]
Default=Profiles/abc.default-release
Locked=1

[Profile1]
Name=default
IsRelative=1
Path=Profiles/xyz.default
Default=1

[Profile0]
Name=default-release
IsRelative=1
Path=Profiles/abc.default-release

[Profile2]
Name=dev
IsRelative=0
Path=/abs/dev

[General]
StartWithLastProfile=1
`
	if err := os.WriteFile(filepath.Join(root, "profiles.ini"), []byte(ini), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := ReadProfilesINI(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []ProfileEntry{
		{"default", filepath.Join(root, "Profiles", "xyz.default"), true},
		{"default-release", filepath.Join(root, "Profiles", "abc.default-release"), true},
		{"dev", "/abs/dev", false},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}

func TestCopyProfile(t *testing.T) {
	src, dest := t.TempDir(), t.TempDir()
	for name, content := range map[string]string{"prefs.js": "p", "lock": "", "sub/x.sqlite": "s"} {
		p := filepath.Join(src, filepath.FromSlash(name))
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := CopyProfile(src, dest); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dest, "sub", "x.sqlite")); err != nil || string(b) != "s" {
		t.Errorf("copy: %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(dest, "lock")); err == nil {
		t.Error("lock file copied")
	}
}

func TestCommand(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "fx")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexec /snap/bin/firefox \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd, err := Command(Options{Binary: bin, ProfileDir: "/p", DebuggerPort: 1234, Args: []string{"--url", "u"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(cmd.Args[1:], " "); got != "-start-debugger-server 1234 -foreground -no-remote -profile /p --url u" {
		t.Errorf("args = %s", got)
	}
	if !IsSnap(bin) {
		t.Error("IsSnap = false for a script running the snap")
	}
	if _, err := Command(Options{Binary: "flatpak:"}); err == nil {
		t.Error("empty flatpak id accepted")
	}
	if _, err := Command(Options{Binary: filepath.Join(t.TempDir(), "missing")}); err == nil {
		t.Error("missing binary accepted")
	}
}
