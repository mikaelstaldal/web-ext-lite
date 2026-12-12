// Package lint checks an unpacked WebExtension for problems that Firefox or addons.mozilla.org would reject or
// warn about. It is a subset of addons-linter: the manifest, the files it refers to, locales, and a few risky
// patterns in the code. AMO runs the full addons-linter when the extension is uploaded for signing.
package lint

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/mikaelstaldal/web-ext-lite/internal/manifest"
	"github.com/mikaelstaldal/web-ext-lite/internal/xpi"
)

// Severity of a message.
type Severity string

// The severities, from worst.
const (
	Error   Severity = "error"
	Warning Severity = "warning"
	Notice  Severity = "notice"
)

// Message is one finding.
type Message struct {
	Severity Severity `json:"type"`
	Code     string   `json:"code"`
	Message  string   `json:"message"`
	File     string   `json:"file,omitempty"`
	Line     int      `json:"line,omitempty"`
}

// Result holds every finding.
type Result struct {
	Errors   []Message `json:"errors"`
	Warnings []Message `json:"warnings"`
	Notices  []Message `json:"notices"`
}

// Options change what is checked.
type Options struct {
	// SelfHosted is for add-ons distributed outside AMO, which may have an update_url.
	SelfHosted bool
}

type linter struct {
	dir   string
	m     *manifest.Manifest
	files map[string]bool
	opts  Options
	res   Result
	// localeMsgs caches locales().
	localeMsgs map[string]manifest.Messages
}

func (l *linter) add(sev Severity, code, file string, line int, format string, args ...any) {
	msg := Message{Severity: sev, Code: code, Message: fmt.Sprintf(format, args...), File: file, Line: line}
	switch sev {
	case Error:
		l.res.Errors = append(l.res.Errors, msg)
	case Warning:
		l.res.Warnings = append(l.res.Warnings, msg)
	default:
		l.res.Notices = append(l.res.Notices, msg)
	}
}

func (l *linter) manifestError(code, format string, args ...any) {
	l.add(Error, code, manifest.FileName, 0, format, args...)
}

func (l *linter) manifestWarning(code, format string, args ...any) {
	l.add(Warning, code, manifest.FileName, 0, format, args...)
}

// Run lints the files that filter selects in its source directory.
func Run(filter *xpi.Filter, opts Options) (*Result, error) {
	l := &linter{dir: filter.SourceDir(), opts: opts, files: map[string]bool{}}
	files, err := filter.Files()
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		l.files[f] = true
	}
	if !l.files[manifest.FileName] {
		l.manifestError("MANIFEST_MISSING", "there is no %s in %s", manifest.FileName, l.dir)
		return &l.res, nil
	}
	m, err := manifest.Load(l.dir)
	if err != nil {
		l.manifestError("MANIFEST_JSON_INVALID", "%v", err)
		return &l.res, nil
	}
	l.m = m
	if m.HasBOM {
		l.add(Notice, "MANIFEST_BOM", manifest.FileName, 0, "the manifest starts with a byte order mark")
	}
	l.checkBasics()
	l.checkGecko()
	l.checkBackground()
	l.checkPermissions()
	l.checkCSP()
	l.checkReferencedFiles()
	l.checkLocales()
	for _, f := range files {
		l.checkFile(f)
	}
	return &l.res, nil
}

var knownKeys = map[string]bool{
	"$schema": true, "action": true, "applications": true, "author": true, "background": true,
	"browser_action": true, "browser_specific_settings": true, "chrome_settings_overrides": true,
	"chrome_url_overrides": true, "commands": true, "content_scripts": true, "content_security_policy": true,
	"declarative_net_request": true, "default_locale": true, "description": true, "developer": true,
	"devtools_page": true, "dictionaries": true, "externally_connectable": true, "hidden": true,
	"homepage_url": true, "host_permissions": true, "icons": true, "incognito": true, "l10n_resources": true,
	"manifest_version": true, "name": true, "omnibox": true, "optional_host_permissions": true,
	"optional_permissions": true, "options_page": true, "options_ui": true, "page_action": true,
	"permissions": true, "protocol_handlers": true, "short_name": true, "sidebar_action": true, "storage": true,
	"theme": true, "theme_experiment": true, "user_scripts": true, "version": true, "version_name": true,
	"web_accessible_resources": true,
}

// versionPattern is the version format AMO accepts: up to four dot-separated integers without leading zeros.
var versionPattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})(\.(0|[1-9][0-9]{0,8})){0,3}$`)

func (l *linter) checkBasics() {
	mv := l.m.ManifestVersion()
	if mv != 2 && mv != 3 {
		l.manifestError("MANIFEST_VERSION_INVALID", "manifest_version must be 2 or 3")
	}
	for _, key := range []string{"name", "version"} {
		if l.m.String(key) == "" {
			l.manifestError("MANIFEST_FIELD_REQUIRED", "%q is required and must be a non-empty string", key)
		}
	}
	if v := l.m.String("version"); v != "" && !versionPattern.MatchString(v) {
		l.manifestError("VERSION_FORMAT_INVALID",
			"version %q must be 1 to 4 dot-separated integers without leading zeros, each at most 9 digits", v)
	}
	if n := l.m.String("name"); len([]rune(n)) > 75 {
		l.manifestWarning("MANIFEST_NAME_TOO_LONG", "name is longer than 75 characters")
	}
	keys := make([]string, 0, len(l.m.Raw))
	for k := range l.m.Raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !knownKeys[k] {
			l.manifestWarning("MANIFEST_UNKNOWN_KEY", "Firefox does not support the key %q", k)
		}
	}
	if mv == 3 {
		if l.m.Get("browser_action") != nil {
			l.manifestError("MANIFEST_V3_BROWSER_ACTION", "browser_action is replaced by action in Manifest V3")
		}
		if l.m.Get("applications") != nil {
			l.manifestError("MANIFEST_V3_APPLICATIONS",
				"applications is replaced by browser_specific_settings in Manifest V3")
		}
	} else if mv == 2 && l.m.Get("action") != nil {
		l.manifestWarning("MANIFEST_V2_ACTION", "action is for Manifest V3; Manifest V2 uses browser_action")
	}
}

var (
	idPattern         = regexp.MustCompile(`^(\{[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}\}|[a-zA-Z0-9-._]*@[a-zA-Z0-9-._]+)$`)
	geckoVersionRegex = regexp.MustCompile(`^[0-9]+(\.([0-9]+|\*)){0,3}([ab][0-9]*|pre|esr)?$`)
)

var dataCollection = map[string]bool{
	"none": true, "authenticationInfo": true, "bookmarksInfo": true, "browsingActivity": true,
	"financialAndPaymentInfo": true, "healthInfo": true, "locationInfo": true, "personalCommunications": true,
	"personallyIdentifyingInfo": true, "searchTerms": true, "websiteActivity": true, "websiteContent": true,
	"technicalAndInteraction": true,
}

func (l *linter) checkGecko() {
	g := l.m.GeckoPath()
	id := l.m.ID()
	switch {
	case id == "" && l.m.ManifestVersion() == 3:
		l.manifestError("EXTENSION_ID_REQUIRED", "Manifest V3 extensions need an id in %s.id", g)
	case id == "":
		l.manifestWarning("EXTENSION_ID_MISSING", "there is no add-on id in %s.id", g)
	case len(id) > 255 || !idPattern.MatchString(id):
		l.manifestError("EXTENSION_ID_INVALID", "the add-on id %q must look like an email address or a {GUID}", id)
	}
	if v := l.m.String(g + ".strict_min_version"); v != "" {
		if !geckoVersionRegex.MatchString(v) || strings.Contains(v, "*") {
			l.manifestError("STRICT_MIN_VERSION_INVALID", "strict_min_version %q is not a valid Firefox version", v)
		} else if major, _ := strconv.Atoi(strings.SplitN(v, ".", 2)[0]); l.m.ManifestVersion() == 3 && major < 109 {
			l.manifestWarning("STRICT_MIN_VERSION_MV3", "Manifest V3 needs Firefox 109 or later, not %s", v)
		}
	}
	if v := l.m.String(g + ".strict_max_version"); v != "" && !geckoVersionRegex.MatchString(v) {
		l.manifestError("STRICT_MAX_VERSION_INVALID", "strict_max_version %q is not a valid Firefox version", v)
	}
	if l.m.Get(g+".update_url") != nil && !l.opts.SelfHosted {
		l.manifestWarning("UPDATE_URL", "update_url is for self-hosted add-ons; AMO handles updates (use --self-hosted)")
	}
	dcp := l.m.Get(g + ".data_collection_permissions")
	if dcp == nil {
		l.manifestWarning("DATA_COLLECTION_PERMISSIONS_MISSING",
			"%s.data_collection_permissions is missing; AMO requires it for new extensions", g)
		return
	}
	obj, ok := dcp.(map[string]any)
	if !ok {
		l.manifestError("DATA_COLLECTION_PERMISSIONS_INVALID", "data_collection_permissions must be an object")
		return
	}
	for _, key := range []string{"required", "optional"} {
		list, ok := obj[key].([]any)
		if obj[key] != nil && !ok {
			l.manifestError("DATA_COLLECTION_PERMISSIONS_INVALID", "data_collection_permissions.%s must be an array", key)
			continue
		}
		for _, v := range list {
			s, _ := v.(string)
			if !dataCollection[s] || (key == "optional" && s == "none") ||
				(key == "required" && s == "technicalAndInteraction") {
				l.manifestError("DATA_COLLECTION_PERMISSIONS_INVALID",
					"data_collection_permissions.%s has an invalid value %v", key, v)
			}
			if s == "none" && len(list) > 1 {
				l.manifestError("DATA_COLLECTION_PERMISSIONS_INVALID",
					"\"none\" must be alone in data_collection_permissions.%s", key)
			}
		}
	}
	if obj["required"] == nil {
		l.manifestError("DATA_COLLECTION_PERMISSIONS_INVALID", "data_collection_permissions.required is missing")
	}
}

func (l *linter) checkBackground() {
	bg, ok := l.m.Get("background").(map[string]any)
	if !ok {
		if l.m.Get("background") != nil {
			l.manifestError("BACKGROUND_INVALID", "background must be an object")
		}
		return
	}
	_, hasScripts := bg["scripts"]
	_, hasPage := bg["page"]
	if _, ok := bg["service_worker"]; ok && !hasScripts && !hasPage {
		l.manifestError("BACKGROUND_SERVICE_WORKER",
			"Firefox does not support background.service_worker; add background.scripts or background.page")
	}
	if hasScripts && hasPage {
		l.manifestError("BACKGROUND_INVALID", "background cannot have both scripts and page")
	}
	if p, ok := bg["persistent"].(bool); ok && p && l.m.ManifestVersion() == 3 {
		l.manifestWarning("BACKGROUND_PERSISTENT", "persistent background pages are not supported in Manifest V3")
	}
}

var knownPermissions = map[string]bool{
	"activeTab": true, "alarms": true, "background": true, "bookmarks": true, "browserSettings": true,
	"browsingData": true, "captivePortal": true, "clipboardRead": true, "clipboardWrite": true,
	"contentSettings": true, "contextMenus": true, "contextualIdentities": true, "cookies": true,
	"debugger": true, "declarativeNetRequest": true, "declarativeNetRequestFeedback": true,
	"declarativeNetRequestWithHostAccess": true, "devtools": true, "dns": true, "downloads": true,
	"downloads.open": true, "find": true, "geckoProfiler": true, "geolocation": true, "history": true,
	"identity": true, "idle": true, "management": true, "menus": true, "menus.overrideContext": true,
	"nativeMessaging": true, "notifications": true, "pageCapture": true, "pkcs11": true, "privacy": true,
	"proxy": true, "scripting": true, "search": true, "sessions": true, "storage": true, "tabHide": true,
	"tabs": true, "theme": true, "topSites": true, "trialML": true, "unlimitedStorage": true,
	"userScripts": true, "webNavigation": true, "webRequest": true, "webRequestAuthProvider": true,
	"webRequestBlocking": true, "webRequestFilterResponse": true,
	"webRequestFilterResponse.serviceWorkerScript": true,
}

var matchPattern = regexp.MustCompile(`^(\*|https?|wss?|ftp|data|file)://(\*|\*\.[^/*:]+|[^/*:]+)?(:[0-9*]+)?/.*$`)

func isHostPattern(s string) bool {
	return s == "<all_urls>" || strings.Contains(s, "://")
}

func (l *linter) stringList(key string) []string {
	v := l.m.Get(key)
	if v == nil {
		return nil
	}
	list, ok := v.([]any)
	if !ok {
		l.manifestError("MANIFEST_FIELD_INVALID", "%s must be an array", key)
		return nil
	}
	var out []string
	for _, item := range list {
		s, ok := item.(string)
		if !ok {
			l.manifestError("MANIFEST_FIELD_INVALID", "%s must contain only strings", key)
			continue
		}
		out = append(out, s)
	}
	return out
}

func (l *linter) checkHostPattern(key, p string) {
	if p != "<all_urls>" && !matchPattern.MatchString(p) {
		l.manifestWarning("MANIFEST_HOST_PATTERN_INVALID", "%s has an invalid match pattern %q", key, p)
	}
}

func (l *linter) checkPermissions() {
	mv3 := l.m.ManifestVersion() == 3
	for _, key := range []string{"permissions", "optional_permissions"} {
		for _, p := range l.stringList(key) {
			switch {
			case isHostPattern(p) && mv3:
				l.manifestWarning("MANIFEST_V3_HOST_IN_PERMISSIONS",
					"%s has the host pattern %q; Manifest V3 has host_permissions for that", key, p)
			case isHostPattern(p):
				l.checkHostPattern(key, p)
			case !knownPermissions[p]:
				l.manifestWarning("MANIFEST_PERMISSIONS_UNKNOWN", "%s has a permission %q unknown to Firefox", key, p)
			}
		}
	}
	for _, key := range []string{"host_permissions", "optional_host_permissions"} {
		list := l.stringList(key)
		if len(list) > 0 && !mv3 {
			l.manifestWarning("MANIFEST_V2_HOST_PERMISSIONS", "%s is for Manifest V3; Manifest V2 has them in permissions", key)
		}
		for _, p := range list {
			l.checkHostPattern(key, p)
		}
	}
}

var safeScriptSources = map[string]bool{
	"'self'": true, "'none'": true, "'wasm-unsafe-eval'": true, "http://localhost": true,
	"http://127.0.0.1": true,
}

func (l *linter) checkCSP() {
	csp := l.m.Get("content_security_policy")
	if csp == nil {
		return
	}
	mv3 := l.m.ManifestVersion() == 3
	var policy string
	if mv3 {
		obj, ok := csp.(map[string]any)
		if !ok {
			l.manifestError("CSP_INVALID", "content_security_policy must be an object in Manifest V3")
			return
		}
		policy, _ = obj["extension_pages"].(string)
	} else {
		s, ok := csp.(string)
		if !ok {
			l.manifestError("CSP_INVALID", "content_security_policy must be a string in Manifest V2")
			return
		}
		policy = s
	}
	sev := Warning
	if mv3 {
		sev = Error
	}
	for _, directive := range strings.Split(policy, ";") {
		fields := strings.Fields(directive)
		if len(fields) == 0 {
			continue
		}
		switch strings.ToLower(fields[0]) {
		case "script-src", "default-src", "object-src", "worker-src", "script-src-elem":
		default:
			continue
		}
		for _, src := range fields[1:] {
			s := strings.ToLower(src)
			if host, _, ok := strings.Cut(strings.TrimPrefix(s, "http://"), ":"); ok && s != host {
				s = "http://" + host
			}
			if !safeScriptSources[s] {
				l.add(sev, "CSP_UNSAFE_SOURCE", manifest.FileName, 0,
					"content_security_policy allows %s in %s; extension code must be in the package", src, fields[0])
			}
		}
	}
}

// ref is a file the manifest refers to.
type ref struct {
	key, path string
}

func (l *linter) collectRefs() []ref {
	var refs []ref
	addString := func(key string, v any) {
		if s, ok := v.(string); ok && s != "" {
			refs = append(refs, ref{key, s})
		}
	}
	addIcons := func(key string, v any) {
		switch icons := v.(type) {
		case string:
			addString(key, icons)
		case map[string]any:
			for size, p := range icons {
				addString(key+"."+size, p)
			}
		}
	}
	addList := func(key string, v any) {
		list, _ := v.([]any)
		for i, p := range list {
			addString(fmt.Sprintf("%s[%d]", key, i), p)
		}
	}
	m := l.m
	addIcons("icons", m.Get("icons"))
	for _, a := range []string{"action", "browser_action", "page_action", "sidebar_action"} {
		addIcons(a+".default_icon", m.Get(a+".default_icon"))
		addString(a+".default_popup", m.Get(a+".default_popup"))
		themeIcons, _ := m.Get(a + ".theme_icons").([]any)
		for i, ti := range themeIcons {
			if o, ok := ti.(map[string]any); ok {
				addString(fmt.Sprintf("%s.theme_icons[%d].light", a, i), o["light"])
				addString(fmt.Sprintf("%s.theme_icons[%d].dark", a, i), o["dark"])
			}
		}
	}
	addString("sidebar_action.default_panel", m.Get("sidebar_action.default_panel"))
	addString("options_ui.page", m.Get("options_ui.page"))
	addString("options_page", m.Get("options_page"))
	addString("background.page", m.Get("background.page"))
	addString("background.service_worker", m.Get("background.service_worker"))
	addList("background.scripts", m.Get("background.scripts"))
	addString("devtools_page", m.Get("devtools_page"))
	addString("user_scripts.api_script", m.Get("user_scripts.api_script"))
	addString("storage.managed_schema", m.Get("storage.managed_schema"))
	if o, ok := m.Get("chrome_url_overrides").(map[string]any); ok {
		for k, v := range o {
			addString("chrome_url_overrides."+k, v)
		}
	}
	cs, _ := m.Get("content_scripts").([]any)
	for i, c := range cs {
		if o, ok := c.(map[string]any); ok {
			addList(fmt.Sprintf("content_scripts[%d].js", i), o["js"])
			addList(fmt.Sprintf("content_scripts[%d].css", i), o["css"])
		}
	}
	rr, _ := m.Get("declarative_net_request.rule_resources").([]any)
	for i, r := range rr {
		if o, ok := r.(map[string]any); ok {
			addString(fmt.Sprintf("declarative_net_request.rule_resources[%d].path", i), o["path"])
		}
	}
	addString("theme.images.theme_frame", m.Get("theme.images.theme_frame"))
	addList("theme.images.additional_backgrounds", m.Get("theme.images.additional_backgrounds"))
	return refs
}

func (l *linter) checkReferencedFiles() {
	for _, r := range l.collectRefs() {
		p := r.path
		if strings.Contains(p, "://") || strings.HasPrefix(p, "data:") {
			if strings.HasPrefix(p, "http:") || strings.HasPrefix(p, "https:") {
				l.manifestError("MANIFEST_REMOTE_FILE", "%s refers to the remote %s; it must be in the package", r.key, p)
			}
			continue
		}
		for _, p := range l.localizedPaths(p) {
			if i := strings.IndexAny(p, "?#"); i >= 0 {
				p = p[:i]
			}
			clean := strings.TrimPrefix(path.Clean("/"+p), "/")
			if !l.files[clean] {
				l.manifestError("FILE_NOT_FOUND", "%s refers to %q, which is not in the package", r.key, p)
			}
		}
	}
	l.checkWebAccessibleResources()
}

// localizedPaths returns the distinct values of p in every locale, or just p if it uses no messages. Messages
// missing from a locale come from the default locale; messages missing from both are reported elsewhere.
func (l *linter) localizedPaths(p string) []string {
	if len(manifest.MessageRefs(p)) == 0 {
		return []string{p}
	}
	all := l.locales()
	def := all[l.m.String("default_locale")]
	seen := map[string]bool{}
	var out []string
	for _, msgs := range all {
		missing := false
		v := msgRef.ReplaceAllStringFunc(p, func(ref string) string {
			name := strings.ToLower(msgRef.FindStringSubmatch(ref)[1])
			if text, ok := msgs[name]; ok {
				return text
			}
			if text, ok := def[name]; ok {
				return text
			}
			missing = true
			return ref
		})
		if !missing && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}

var msgRef = regexp.MustCompile(`__MSG_([A-Za-z0-9@_]+?)__`)

// locales returns the messages of every valid locale in the package, loaded once.
func (l *linter) locales() map[string]manifest.Messages {
	if l.localeMsgs != nil {
		return l.localeMsgs
	}
	l.localeMsgs = map[string]manifest.Messages{}
	for f := range l.files {
		if parts := strings.Split(f, "/"); len(parts) == 3 && parts[0] == "_locales" && parts[2] == "messages.json" {
			if msgs, err := manifest.LoadMessages(l.dir, parts[1]); err == nil {
				l.localeMsgs[parts[1]] = msgs
			}
		}
	}
	return l.localeMsgs
}

func (l *linter) checkWebAccessibleResources() {
	war, _ := l.m.Get("web_accessible_resources").([]any)
	check := func(key string, v any) {
		s, ok := v.(string)
		if !ok || strings.ContainsAny(s, "*?") {
			return
		}
		if !l.files[strings.TrimPrefix(path.Clean("/"+s), "/")] {
			l.manifestWarning("FILE_NOT_FOUND", "%s refers to %q, which is not in the package", key, s)
		}
	}
	for i, entry := range war {
		switch e := entry.(type) {
		case string:
			check(fmt.Sprintf("web_accessible_resources[%d]", i), e)
		case map[string]any:
			res, _ := e["resources"].([]any)
			for j, r := range res {
				check(fmt.Sprintf("web_accessible_resources[%d].resources[%d]", i, j), r)
			}
		}
	}
}

func (l *linter) checkLocales() {
	var locales []string
	for f := range l.files {
		if parts := strings.Split(f, "/"); len(parts) == 3 && parts[0] == "_locales" && parts[2] == "messages.json" {
			locales = append(locales, parts[1])
		}
	}
	sort.Strings(locales)
	def := l.m.String("default_locale")
	if def == "" {
		if len(locales) > 0 {
			l.manifestError("DEFAULT_LOCALE_MISSING", "there is a _locales directory but no default_locale")
		}
		return
	}
	var defMsgs manifest.Messages
	for _, loc := range locales {
		msgs, err := manifest.LoadMessages(l.dir, loc)
		if err != nil {
			l.add(Error, "LOCALE_INVALID", "_locales/"+loc+"/messages.json", 0, "%v", err)
			continue
		}
		if loc == def {
			defMsgs = msgs
		}
	}
	if !l.files["_locales/"+def+"/messages.json"] {
		l.manifestError("DEFAULT_LOCALE_FILE_MISSING", "default_locale is %q but _locales/%s/messages.json is missing", def, def)
		return
	}
	if defMsgs == nil {
		return
	}
	var walk func(key string, v any)
	walk = func(key string, v any) {
		switch x := v.(type) {
		case string:
			for _, name := range manifest.MessageRefs(x) {
				if _, ok := defMsgs[strings.ToLower(name)]; !ok {
					l.manifestError("LOCALE_MESSAGE_MISSING", "%s uses the message %q, which is not in the default locale %s",
						key, name, def)
				}
			}
		case map[string]any:
			for k, e := range x {
				walk(strings.TrimPrefix(key+"."+k, "."), e)
			}
		case []any:
			for i, e := range x {
				walk(fmt.Sprintf("%s[%d]", key, i), e)
			}
		}
	}
	walk("", l.m.Raw)
}

// maxJSSize is the size above which AMO does not parse a script.
const maxJSSize = 4 << 20

// maxFileMessages limits the code warnings per file, for minified code.
const maxFileMessages = 20

var codePatterns = []struct {
	re   *regexp.Regexp
	code string
	msg  string
}{
	{regexp.MustCompile(`\beval\s*\(`), "DANGEROUS_EVAL", "eval() runs arbitrary code"},
	{regexp.MustCompile(`\bnew\s+Function\s*\(`), "DANGEROUS_EVAL", "the Function constructor runs arbitrary code"},
	{regexp.MustCompile(`\bset(Timeout|Interval)\s*\(\s*["'\x60]`), "DANGEROUS_EVAL", "a string passed to setTimeout or setInterval is run as code"},
	{regexp.MustCompile(`\.(inner|outer)HTML\s*\+?=($|[^=])`), "UNSAFE_VAR_ASSIGNMENT", "assigning to innerHTML or outerHTML can inject code"},
	{regexp.MustCompile(`\.insertAdjacentHTML\s*\(`), "UNSAFE_VAR_ASSIGNMENT", "insertAdjacentHTML can inject code"},
	{regexp.MustCompile(`\bdocument\.write(ln)?\s*\(`), "UNSAFE_VAR_ASSIGNMENT", "document.write can inject code"},
	{regexp.MustCompile(`\.createContextualFragment\s*\(`), "UNSAFE_VAR_ASSIGNMENT", "createContextualFragment can inject code"},
}

var (
	htmlComment   = regexp.MustCompile(`(?s)<!--.*?-->`)
	notNewline    = regexp.MustCompile(`[^\n]`)
	scriptElement = regexp.MustCompile(`(?is)<script\b([^>]*)>(.*?)(</script\s*>|$)`)
	remoteSrc     = regexp.MustCompile(`(?i)\bsrc\s*=\s*["']?\s*(https?:)?//`)
	scriptSrc     = regexp.MustCompile(`(?i)\bsrc\s*=`)
	dataScript    = regexp.MustCompile(`(?i)\btype\s*=\s*["']?[^"'\s>]*(json|template|text/plain)`)
)

var binaryExt = map[string]bool{".exe": true, ".dll": true, ".so": true, ".dylib": true, ".bat": true,
	".cmd": true, ".sh": true, ".ps1": true, ".jar": true, ".class": true, ".pyc": true}

func (l *linter) checkFile(name string) {
	ext := strings.ToLower(path.Ext(name))
	if binaryExt[ext] {
		l.add(Warning, "FLAGGED_FILE_EXTENSION", name, 0, "executable or binary file; AMO reviews such files closely")
	}
	switch ext {
	case ".js", ".mjs", ".jsm":
		l.checkScript(name)
	case ".html", ".htm", ".xhtml":
		l.checkHTML(name)
	}
}

func (l *linter) readFile(name string) []byte {
	data, err := os.ReadFile(filepath.Join(l.dir, filepath.FromSlash(name)))
	if err != nil {
		l.add(Error, "FILE_UNREADABLE", name, 0, "%v", err)
		return nil
	}
	return data
}

func (l *linter) checkScript(name string) {
	data := l.readFile(name)
	if data == nil {
		return
	}
	if len(data) > maxJSSize {
		l.add(Warning, "FILE_TOO_LARGE", name, 0, "scripts over %d MB are not parsed by AMO's validator", maxJSSize>>20)
		return
	}
	count := 0
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64<<10), maxJSSize)
	for line := 1; sc.Scan(); line++ {
		text := sc.Text()
		trimmed := strings.TrimSpace(text)
		if strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "*") {
			continue
		}
		for _, p := range codePatterns {
			if p.re.MatchString(text) {
				if count++; count > maxFileMessages {
					l.add(Notice, "TOO_MANY_MESSAGES", name, 0, "more code warnings in this file are not shown")
					return
				}
				l.add(Warning, p.code, name, line, "%s", p.msg)
			}
		}
	}
}

func (l *linter) checkHTML(name string) {
	data := l.readFile(name)
	if data == nil {
		return
	}
	sev := Warning
	if l.m.ManifestVersion() == 3 {
		sev = Error
	}
	// Comments are blanked out, keeping newlines so line numbers stay right.
	text := htmlComment.ReplaceAllFunc(data, func(c []byte) []byte {
		return notNewline.ReplaceAll(c, []byte(" "))
	})
	for _, m := range scriptElement.FindAllSubmatchIndex(text, -1) {
		line := 1 + bytes.Count(text[:m[0]], []byte("\n"))
		attrs, body := text[m[2]:m[3]], text[m[4]:m[5]]
		switch {
		case remoteSrc.Match(attrs):
			l.add(sev, "REMOTE_SCRIPT", name, line, "scripts loaded from the network are not allowed")
		case !scriptSrc.Match(attrs) && len(bytes.TrimSpace(body)) > 0 && !dataScript.Match(attrs):
			l.add(Warning, "INLINE_SCRIPT", name, line, "inline scripts are blocked by the content security policy")
		}
	}
}

// Failed tells if the result has errors, or warnings when warningsAsErrors.
func (r *Result) Failed(warningsAsErrors bool) bool {
	return len(r.Errors) > 0 || (warningsAsErrors && len(r.Warnings) > 0)
}

// WriteText writes a human-readable report.
func (r *Result) WriteText(w io.Writer) {
	for _, group := range [][]Message{r.Errors, r.Warnings, r.Notices} {
		for _, m := range group {
			loc := m.File
			if m.Line > 0 {
				loc = fmt.Sprintf("%s:%d", m.File, m.Line)
			}
			fmt.Fprintf(w, "%-7s %s: %s [%s]\n", strings.ToUpper(string(m.Severity)), loc, m.Message, m.Code)
		}
	}
	fmt.Fprintf(w, "errors: %d, warnings: %d, notices: %d\n", len(r.Errors), len(r.Warnings), len(r.Notices))
}

// WriteJSON writes the result as JSON, with a summary.
func (r *Result) WriteJSON(w io.Writer) error {
	out := struct {
		Count   int `json:"count"`
		Summary struct {
			Errors   int `json:"errors"`
			Warnings int `json:"warnings"`
			Notices  int `json:"notices"`
		} `json:"summary"`
		*Result
	}{Result: r}
	out.Summary.Errors, out.Summary.Warnings, out.Summary.Notices = len(r.Errors), len(r.Warnings), len(r.Notices)
	out.Count = len(r.Errors) + len(r.Warnings) + len(r.Notices)
	if out.Errors == nil {
		out.Errors = []Message{}
	}
	if out.Warnings == nil {
		out.Warnings = []Message{}
	}
	if out.Notices == nil {
		out.Notices = []Message{}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}
