// Package firefox prepares a profile and runs Firefox with the remote debugger enabled.
package firefox

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// DefaultPrefs are set in every profile: they enable the remote debugger and unsigned add-ons, and turn off
// updates, telemetry and first-run pages. They are the preferences web-ext sets for Firefox desktop.
var DefaultPrefs = map[string]any{
	"browser.dom.window.dump.enabled":            true,
	"datareporting.policy.dataSubmissionEnabled": false,
	"devtools.debugger.remote-enabled":           true,
	"devtools.debugger.prompt-connection":        false,
	"devtools.browserconsole.contentMessages":    true,
	"extensions.logging.enabled":                 false,
	"extensions.checkCompatibility.nightly":      false,
	"extensions.update.enabled":                  false,
	"extensions.update.notifyUser":               false,
	"extensions.enabledScopes":                   5,
	"extensions.getAddons.cache.enabled":         false,
	"extensions.installDistroAddons":             false,
	"extensions.autoDisableScopes":               10,
	"app.update.enabled":                         false,
	"xpinstall.signatures.required":              false,
	"browser.link.open_newwindow":                3,
	"browser.startup.homepage":                   "about:blank",
	"startup.homepage_welcome_url":               "about:blank",
	"startup.homepage_welcome_url.additional":    "",
	"devtools.errorconsole.enabled":              true,
	"devtools.chrome.enabled":                    true,
	"devtools.debugger.show-content-scripts":     true,
	"urlclassifier.updateinterval":               172800,
	"browser.safebrowsing.provider.0.gethashURL": "http://localhost/safebrowsing-dummy/gethash",
	"browser.safebrowsing.provider.0.keyURL":     "http://localhost/safebrowsing-dummy/newkey",
	"browser.safebrowsing.provider.0.updateURL":  "http://localhost/safebrowsing-dummy/update",
	"browser.selfsupport.url":                    "https://localhost/selfrepair",
	"browser.reader.detectedFirstArticle":        true,
	"datareporting.policy.firstRunURL":           "",
	"termsofuse.bypassNotification":              true,
	"browser.shell.checkDefaultBrowser":          false,
	"browser.aboutwelcome.enabled":               false,
}

// nonOverridable are the preferences that --pref cannot change, since running depends on them.
var nonOverridable = []string{
	"devtools.debugger.remote-enabled",
	"devtools.debugger.prompt-connection",
	"xpinstall.signatures.required",
}

var prefName = regexp.MustCompile(`^[\w{@}.-]+$`)

// ParsePref parses a "name=value" preference. Integers and true/false become numbers and booleans.
func ParsePref(s string) (string, any, error) {
	name, value, ok := strings.Cut(s, "=")
	if !ok {
		return "", nil, fmt.Errorf("incomplete preference %q: expected name=value", s)
	}
	if !prefName.MatchString(name) {
		return "", nil, fmt.Errorf("invalid preference name %q", name)
	}
	for _, n := range nonOverridable {
		if n == name {
			return "", nil, fmt.Errorf("the preference %s cannot be changed", name)
		}
	}
	if i, err := strconv.ParseInt(value, 10, 32); err == nil && strconv.FormatInt(i, 10) == value {
		return name, int(i), nil
	}
	if value == "true" || value == "false" {
		return name, value == "true", nil
	}
	return name, value, nil
}

// WriteUserJS writes prefs to user.js in the profile directory, replacing any earlier values of the same
// preferences and keeping the other lines.
func WriteUserJS(profileDir string, prefs map[string]any) error {
	path := filepath.Join(profileDir, "user.js")
	var kept []byte
	if old, err := os.ReadFile(path); err == nil {
		for _, line := range bytes.SplitAfter(old, []byte("\n")) {
			if name, ok := userPrefName(string(line)); ok {
				if _, replaced := prefs[name]; replaced {
					continue
				}
			}
			kept = append(kept, line...)
		}
		if len(kept) > 0 && kept[len(kept)-1] != '\n' {
			kept = append(kept, '\n')
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	names := make([]string, 0, len(prefs))
	for name := range prefs {
		names = append(names, name)
	}
	sort.Strings(names)
	var b bytes.Buffer
	b.Write(kept)
	for _, name := range names {
		value, err := json.Marshal(prefs[name])
		if err != nil {
			return err
		}
		jname, _ := json.Marshal(name)
		fmt.Fprintf(&b, "user_pref(%s, %s);\n", jname, value)
	}
	return os.WriteFile(path, b.Bytes(), 0o644)
}

var userPrefLine = regexp.MustCompile(`^\s*user_pref\(\s*"((?:[^"\\]|\\.)*)"`)

func userPrefName(line string) (string, bool) {
	m := userPrefLine.FindStringSubmatch(line)
	if m == nil {
		return "", false
	}
	var name string
	if err := json.Unmarshal([]byte(`"`+m[1]+`"`), &name); err != nil {
		return "", false
	}
	return name, true
}
