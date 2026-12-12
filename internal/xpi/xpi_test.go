package xpi

import (
	"archive/zip"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestMatchGlob(t *testing.T) {
	cases := []struct {
		pattern, name string
		want          bool
	}{
		{"**/*.zip", "a.zip", true},
		{"**/*.zip", "x/y/a.zip", true},
		{"**/*.zip", "a.zipx", false},
		{"**/.*", ".git", true},
		{"**/.*", "a/.DS_Store", true},
		{"**/.*", "a/b", false},
		{"**/node_modules", "node_modules", true},
		{"**/node_modules", "a/node_modules", true},
		{"*.txt", "a.txt", true},
		{"*.txt", "d/a.txt", false},
		{"*.txt", ".a.txt", false},
		{"src/**", "src/a/b.js", true},
		{"src/**/*.ts", "src/a.ts", true},
		{"src/**/*.ts", "src/a/b/c.ts", true},
		{"src/**/*.ts", "lib/a.ts", false},
		{"README.md", "README.md", true},
		{`web\-ext\-artifacts`, "web-ext-artifacts", true},
		{`a\*b`, "axxb", false},
	}
	for _, c := range cases {
		if got := MatchGlob(c.pattern, c.name); got != c.want {
			t.Errorf("MatchGlob(%q, %q) = %v, want %v", c.pattern, c.name, got, c.want)
		}
	}
}

func write(t *testing.T, root string, files map[string]string) {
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

func TestFilesAndZip(t *testing.T) {
	src := t.TempDir()
	write(t, src, map[string]string{
		"manifest.json":              "{}",
		"bg.js":                      "x",
		"icons/a.png":                "png",
		".git/config":                "no",
		"sub/.hidden":                "no",
		"node_modules/x/index.js":    "no",
		"old.xpi":                    "no",
		"web-ext-artifacts/a-1.zip":  "no",
		"web-ext-artifacts/note.txt": "no",
		"notes.md":                   "no",
		"docs/x.md":                  "yes",
	})
	f, err := NewFilter(src, []string{"notes.md"}, filepath.Join(src, "web-ext-artifacts"))
	if err != nil {
		t.Fatal(err)
	}
	files, err := f.Files()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"bg.js", "docs/x.md", "icons/a.png", "manifest.json"}
	if !reflect.DeepEqual(files, want) {
		t.Fatalf("Files() = %v, want %v", files, want)
	}

	out := t.TempDir()
	dest := filepath.Join(out, "a.zip")
	if err := WriteZip(src, files, dest); err != nil {
		t.Fatal(err)
	}
	r, err := zip.OpenReader(dest)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, zf := range r.File {
		names = append(names, zf.Name)
	}
	r.Close()
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("zip entries = %v, want %v", names, want)
	}

	// The same files give the same bytes and the same content hash.
	dest2 := filepath.Join(out, "b.zip")
	if err := WriteZip(src, files, dest2); err != nil {
		t.Fatal(err)
	}
	b1, _ := os.ReadFile(dest)
	b2, _ := os.ReadFile(dest2)
	if string(b1) != string(b2) {
		t.Error("two packages of the same files differ")
	}
	h1, err := ContentHash(dest)
	if err != nil {
		t.Fatal(err)
	}
	write(t, src, map[string]string{"bg.js": "y"})
	if err := WriteZip(src, files, dest2); err != nil {
		t.Fatal(err)
	}
	h2, _ := ContentHash(dest2)
	if h1 == h2 {
		t.Error("content hash did not change with the contents")
	}
}

func TestFilterIgnoresAbsoluteOutsidePattern(t *testing.T) {
	src := t.TempDir()
	write(t, src, map[string]string{"a.js": "x"})
	f, err := NewFilter(src, []string{"/elsewhere/a.js", filepath.Join(src, "a.js")}, "/elsewhere/artifacts")
	if err != nil {
		t.Fatal(err)
	}
	files, _ := f.Files()
	if len(files) != 0 {
		t.Errorf("Files() = %v, want none", files)
	}
}

func TestSymlinks(t *testing.T) {
	src := t.TempDir()
	other := t.TempDir()
	write(t, other, map[string]string{"lib/x.js": "x"})
	write(t, src, map[string]string{"manifest.json": "{}"})
	if err := os.Symlink(filepath.Join(other, "lib"), filepath.Join(src, "lib")); err != nil {
		t.Skip("no symlinks:", err)
	}
	if err := os.Symlink(src, filepath.Join(src, "loop")); err != nil {
		t.Fatal(err)
	}
	f, _ := NewFilter(src, nil, "")
	if _, err := f.Files(); err == nil {
		t.Fatal("expected a symlink loop error")
	}
	_ = os.Remove(filepath.Join(src, "loop"))
	files, err := f.Files()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(files, []string{"lib/x.js", "manifest.json"}) {
		t.Errorf("Files() = %v", files)
	}
}

func TestBracesAndUnsupportedPatterns(t *testing.T) {
	src := t.TempDir()
	write(t, src, map[string]string{"manifest.json": "{}", "a.pem": "x", "keys/b.key": "x", "c.js": "x",
		"x{y}.txt": "x"})
	f, err := NewFilter(src, []string{"**/*.{pem,key}", "x{y}.txt"}, "")
	if err != nil {
		t.Fatal(err)
	}
	files, _ := f.Files()
	if !reflect.DeepEqual(files, []string{"c.js", "manifest.json"}) {
		t.Errorf("Files() = %v", files)
	}
	got, err := expandBraces("a{b,c{d,e}}f")
	if err != nil || !reflect.DeepEqual(got, []string{"abf", "acdf", "acef"}) {
		t.Errorf("expandBraces = %v, %v", got, err)
	}
	for _, bad := range []string{"!a.js", "@(a|b).js", "*.+(js|ts)", "a{b,c", "[a"} {
		if _, err := NewFilter(src, []string{bad}, ""); err == nil {
			t.Errorf("pattern %q accepted", bad)
		}
	}
}
