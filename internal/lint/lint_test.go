package lint

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/mikaelstaldal/web-ext-lite/internal/xpi"
)

const goodManifest = `{
  "manifest_version": 3,
  "name": "__MSG_name__",
  "version": "1.2.0",
  "default_locale": "en",
  "browser_specific_settings": {"gecko": {"id": "good@example.com", "strict_min_version": "142.0",
    "data_collection_permissions": {"required": ["none"]}}},
  "permissions": ["storage", "notifications"],
  "host_permissions": ["<all_urls>", "https://*.example.com/*", "http://127.0.0.1/*"],
  "optional_host_permissions": ["*://*/*"],
  "background": {"scripts": ["bg.js"], "type": "module"},
  "action": {"default_popup": "popup.html?x=1", "default_icon": {"16": "icons/16.png"}},
  "icons": {"48": "icons/48.png"},
  "options_ui": {"page": "/options.html"},
  "content_scripts": [{"matches": ["<all_urls>"], "js": ["cs.js"]}],
  "web_accessible_resources": [{"resources": ["icons/*.png"], "matches": ["<all_urls>"]}],
  "content_security_policy": {"extension_pages": "script-src 'self'; object-src 'none'"}
}`

func setup(t *testing.T, files map[string]string) *xpi.Filter {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f, err := xpi.NewFilter(dir, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func goodFiles() map[string]string {
	return map[string]string{
		"manifest.json":             goodManifest,
		"_locales/en/messages.json": `{"name": {"message": "Good"}}`,
		"bg.js":                     "const el = document.createElement('p');\nel.textContent = 'x';\nif (a === b) {}\n",
		"cs.js":                     "// el.innerHTML = x in a comment\n",
		"popup.html":                `<!doctype html><script type="module" src="popup.js"></script>`,
		"popup.js":                  "",
		"options.html":              "<!doctype html>",
		"icons/16.png":              "",
		"icons/48.png":              "",
	}
}

func codes(msgs []Message) []string {
	var out []string
	for _, m := range msgs {
		out = append(out, m.Code)
	}
	sort.Strings(out)
	return out
}

func TestGoodExtension(t *testing.T) {
	res, err := Run(setup(t, goodFiles()), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Errors)+len(res.Warnings)+len(res.Notices) > 0 {
		t.Errorf("unexpected messages: %+v", res)
	}
}

func TestBadExtension(t *testing.T) {
	files := goodFiles()
	files["manifest.json"] = `{
  // comments are fine
  "manifest_version": 3,
  "name": "x",
  "version": "1.0a1",
  "default_locale": "en",
  "browser_specific_settings": {"gecko": {"id": "not an id", "strict_min_version": "*",
    "update_url": "https://example.com/u.json",
    "data_collection_permissions": {"required": ["none", "healthInfo"]}}},
  "permissions": ["storage", "https://example.com/*", "bogus"],
  "host_permissions": ["example.com"],
  "background": {"service_worker": "sw.js"},
  "browser_action": {},
  "description": "__MSG_missing__",
  "icons": {"48": "icons/missing.png", "96": "https://example.com/i.png"},
  "content_security_policy": {"extension_pages": "script-src 'self' https://cdn.example.com 'unsafe-eval'"},
  "unknown_key": 1
}`
	files["_locales/fr/messages.json"] = `{"name": {}}`
	files["bg.js"] = "eval(x);\nel.innerHTML = y;\nel.innerHTML += z;\nsetTimeout('code', 1);\n"
	files["page.html"] = `<script src="https://cdn.example.com/x.js"></script><script>alert(1)</script>` +
		`<script type="application/ld+json">{}</script>`
	files["tool.sh"] = ""
	res, err := Run(setup(t, files), Options{})
	if err != nil {
		t.Fatal(err)
	}
	wantErrors := []string{
		"BACKGROUND_SERVICE_WORKER", "CSP_UNSAFE_SOURCE", "CSP_UNSAFE_SOURCE", "DATA_COLLECTION_PERMISSIONS_INVALID",
		"EXTENSION_ID_INVALID", "FILE_NOT_FOUND", "FILE_NOT_FOUND", "LOCALE_INVALID", "LOCALE_MESSAGE_MISSING",
		"MANIFEST_REMOTE_FILE", "MANIFEST_V3_BROWSER_ACTION", "REMOTE_SCRIPT", "STRICT_MIN_VERSION_INVALID",
		"VERSION_FORMAT_INVALID",
	}
	if got := codes(res.Errors); strings.Join(got, " ") != strings.Join(wantErrors, " ") {
		t.Errorf("errors = %v\nwant %v", got, wantErrors)
	}
	wantWarnings := []string{
		"DANGEROUS_EVAL", "DANGEROUS_EVAL", "FLAGGED_FILE_EXTENSION", "INLINE_SCRIPT", "MANIFEST_HOST_PATTERN_INVALID",
		"MANIFEST_PERMISSIONS_UNKNOWN", "MANIFEST_UNKNOWN_KEY", "MANIFEST_V3_HOST_IN_PERMISSIONS",
		"UNSAFE_VAR_ASSIGNMENT", "UNSAFE_VAR_ASSIGNMENT", "UPDATE_URL",
	}
	if got := codes(res.Warnings); strings.Join(got, " ") != strings.Join(wantWarnings, " ") {
		t.Errorf("warnings = %v\nwant %v", got, wantWarnings)
	}
	for _, m := range res.Warnings {
		if m.Code == "DANGEROUS_EVAL" && m.File == "bg.js" && m.Line != 1 && m.Line != 4 {
			t.Errorf("eval warning on line %d", m.Line)
		}
	}
	if !res.Failed(false) {
		t.Error("Failed = false")
	}
}

func TestMissingManifestAndID(t *testing.T) {
	res, _ := Run(setup(t, map[string]string{"a.js": ""}), Options{})
	if got := codes(res.Errors); len(got) != 1 || got[0] != "MANIFEST_MISSING" {
		t.Errorf("errors = %v", got)
	}
	res, _ = Run(setup(t, map[string]string{"manifest.json": "{,}"}), Options{})
	if got := codes(res.Errors); len(got) != 1 || got[0] != "MANIFEST_JSON_INVALID" {
		t.Errorf("errors = %v", got)
	}
	res, _ = Run(setup(t, map[string]string{"manifest.json": `{"manifest_version": 3, "name": "a", "version": "1"}`}), Options{})
	if got := codes(res.Errors); len(got) != 1 || got[0] != "EXTENSION_ID_REQUIRED" {
		t.Errorf("errors = %v", got)
	}
	res, _ = Run(setup(t, map[string]string{"manifest.json": `{"manifest_version": 2, "name": "a", "version": "1",
		"applications": {"gecko": {"id": "a@b", "update_url": "https://x/"}}, "_locales": 1}`,
		"_locales/en/messages.json": "{}"}), Options{SelfHosted: true})
	if got := codes(res.Errors); len(got) != 1 || got[0] != "DEFAULT_LOCALE_MISSING" {
		t.Errorf("errors = %v", got)
	}
	if got := codes(res.Warnings); strings.Join(got, " ") != "DATA_COLLECTION_PERMISSIONS_MISSING MANIFEST_UNKNOWN_KEY" {
		t.Errorf("warnings = %v", got)
	}
}

func TestReports(t *testing.T) {
	res := &Result{Warnings: []Message{{Severity: Warning, Code: "C", Message: "m", File: "f.js", Line: 3}}}
	var b bytes.Buffer
	res.WriteText(&b)
	if !strings.Contains(b.String(), "WARNING f.js:3: m [C]") || !strings.Contains(b.String(), "warnings: 1") {
		t.Errorf("text = %q", b.String())
	}
	b.Reset()
	if err := res.WriteJSON(&b); err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(b.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out["count"] != 1.0 || out["errors"] == nil {
		t.Errorf("json = %s", b.String())
	}
	if res.Failed(false) || !res.Failed(true) {
		t.Error("Failed is wrong")
	}
}

func TestHTMLScanning(t *testing.T) {
	files := goodFiles()
	files["popup.html"] = "<!doctype html>\n<!-- <script src=\"https://example.com/a.js\"></script> -->\n" +
		"<script\n  src=\"https://cdn.example.com/b.js\"></script>\n<script>\n  alert(1);\n</script>\n" +
		"<script type=\"module\" src=\"popup.js\"></script>\n"
	res, err := Run(setup(t, files), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Errors) != 1 || res.Errors[0].Code != "REMOTE_SCRIPT" || res.Errors[0].Line != 3 {
		t.Errorf("errors = %+v", res.Errors)
	}
	if len(res.Warnings) != 1 || res.Warnings[0].Code != "INLINE_SCRIPT" || res.Warnings[0].Line != 5 {
		t.Errorf("warnings = %+v", res.Warnings)
	}
}

func TestLocalizedFileReferences(t *testing.T) {
	files := goodFiles()
	files["manifest.json"] = strings.Replace(goodManifest, `"popup.html?x=1"`, `"__MSG_popup__"`, 1)
	files["_locales/en/messages.json"] = `{"name": {"message": "Good"}, "popup": {"message": "popup.html"}}`
	files["_locales/sv/messages.json"] = `{"popup": {"message": "missing.html"}}`
	res, err := Run(setup(t, files), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Errors) != 1 || res.Errors[0].Code != "FILE_NOT_FOUND" || !strings.Contains(res.Errors[0].Message, "missing.html") {
		t.Errorf("errors = %+v", res.Errors)
	}
}
