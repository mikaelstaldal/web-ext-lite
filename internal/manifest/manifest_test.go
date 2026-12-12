package manifest

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseWithCommentsAndBOM(t *testing.T) {
	data := "\xEF\xBB\xBF{\n  // a comment\n  \"name\": \"a // not a comment\", /* block\n comment */\n  \"manifest_version\": 3,\n" +
		"  \"version\": \"1.2\", \"esc\": \"q\\\"//\",\n" +
		"  \"browser_specific_settings\": {\"gecko\": {\"id\": \"x@example.com\"}}\n}\n"
	m, err := Parse([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	if !m.HasBOM {
		t.Error("HasBOM = false")
	}
	if got := m.String("name"); got != "a // not a comment" {
		t.Errorf("name = %q", got)
	}
	if got := m.String("esc"); got != `q"//` {
		t.Errorf("esc = %q", got)
	}
	if m.ManifestVersion() != 3 {
		t.Errorf("ManifestVersion = %d", m.ManifestVersion())
	}
	if m.ID() != "x@example.com" {
		t.Errorf("ID = %q", m.ID())
	}
}

func TestParseErrors(t *testing.T) {
	for _, data := range []string{"[]", "{", "{} {}", "{/* x", `{"a": 1,}`} {
		if _, err := Parse([]byte(data)); err == nil {
			t.Errorf("Parse(%q) succeeded", data)
		}
	}
}

func TestApplicationsID(t *testing.T) {
	m, _ := Parse([]byte(`{"applications": {"gecko": {"id": "old@example.com"}}}`))
	if m.ID() != "old@example.com" {
		t.Errorf("ID = %q", m.ID())
	}
}

func TestStringProperty(t *testing.T) {
	m, _ := Parse([]byte(`{"name": "N", "version": "1.0", "n": 3, "e": "", "o": {}}`))
	if s, err := m.StringProperty("n"); err != nil || s != "3" {
		t.Errorf("n = %q, %v", s, err)
	}
	for _, p := range []string{"e", "o", "missing", "name.x"} {
		if _, err := m.StringProperty(p); err == nil {
			t.Errorf("StringProperty(%q) succeeded", p)
		}
	}
}

func TestLocalize(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "_locales", "en"), 0o755); err != nil {
		t.Fatal(err)
	}
	msgs := `{"extName": {"message": "My Ext"}, "other": {"message": "O"}}`
	if err := os.WriteFile(filepath.Join(dir, "_locales", "en", "messages.json"), []byte(msgs), 0o644); err != nil {
		t.Fatal(err)
	}
	m, _ := Parse([]byte(`{"name": "__MSG_extname__", "default_locale": "en"}`))
	got, err := m.Localize(dir, m.String("name"))
	if err != nil || got != "My Ext" {
		t.Errorf("Localize = %q, %v", got, err)
	}
	if _, err := m.Localize(dir, "__MSG_missing__"); err == nil {
		t.Error("Localize of a missing message succeeded")
	}
	m2, _ := Parse([]byte(`{"name": "__MSG_extName__"}`))
	if _, err := m2.Localize(dir, m2.String("name")); err == nil {
		t.Error("Localize without default_locale succeeded")
	}
}
