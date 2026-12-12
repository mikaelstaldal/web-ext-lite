// Package manifest reads the manifest.json of a WebExtension.
package manifest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// FileName is the name of the manifest file in the root of an extension.
const FileName = "manifest.json"

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// Manifest is a parsed manifest.json.
type Manifest struct {
	// Raw is the whole manifest as decoded JSON.
	Raw map[string]any
	// HasBOM tells if the file started with a UTF-8 byte order mark.
	HasBOM bool
}

// Load reads and parses the manifest.json in dir. Like Firefox, it allows comments.
func Load(dir string) (*Manifest, error) {
	data, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%s not found in %s", FileName, dir)
		}
		return nil, err
	}
	m, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Join(dir, FileName), err)
	}
	return m, nil
}

// Parse parses the contents of a manifest.json.
func Parse(data []byte) (*Manifest, error) {
	raw, hasBOM, err := ParseJSONObject(data)
	if err != nil {
		return nil, err
	}
	return &Manifest{Raw: raw, HasBOM: hasBOM}, nil
}

// ParseJSONObject parses JSON that may have comments and a byte order mark, and must be an object.
func ParseJSONObject(data []byte) (map[string]any, bool, error) {
	hasBOM := bytes.HasPrefix(data, utf8BOM)
	data = bytes.TrimPrefix(data, utf8BOM)
	data, err := StripComments(data)
	if err != nil {
		return nil, hasBOM, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, hasBOM, fmt.Errorf("invalid JSON: %w", err)
	}
	if dec.More() {
		return nil, hasBOM, errors.New("invalid JSON: unexpected data after the top-level value")
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, hasBOM, errors.New("invalid JSON: the top-level value is not an object")
	}
	return obj, hasBOM, nil
}

// StripComments replaces // and /* */ comments outside strings with spaces, keeping line numbers.
func StripComments(data []byte) ([]byte, error) {
	out := make([]byte, 0, len(data))
	inString := false
	for i := 0; i < len(data); i++ {
		c := data[i]
		switch {
		case inString:
			out = append(out, c)
			if c == '\\' && i+1 < len(data) {
				i++
				out = append(out, data[i])
			} else if c == '"' {
				inString = false
			}
		case c == '"':
			inString = true
			out = append(out, c)
		case c == '/' && i+1 < len(data) && data[i+1] == '/':
			for i < len(data) && data[i] != '\n' {
				out = append(out, ' ')
				i++
			}
			if i < len(data) {
				out = append(out, '\n')
			}
		case c == '/' && i+1 < len(data) && data[i+1] == '*':
			end := bytes.Index(data[i+2:], []byte("*/"))
			if end < 0 {
				return nil, errors.New("invalid JSON: unterminated comment")
			}
			for _, b := range data[i : i+2+end+2] {
				if b == '\n' {
					out = append(out, '\n')
				} else {
					out = append(out, ' ')
				}
			}
			i += 2 + end + 1
		default:
			out = append(out, c)
		}
	}
	return out, nil
}

// Get returns the value at a dot-separated path, or nil.
func (m *Manifest) Get(path string) any {
	var v any = m.Raw
	for _, key := range strings.Split(path, ".") {
		obj, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = obj[key]
	}
	return v
}

// String returns the string at a dot-separated path, or "" if it is missing or not a string.
func (m *Manifest) String(path string) string {
	s, _ := m.Get(path).(string)
	return s
}

// ManifestVersion returns manifest_version, or 0 if it is missing or not an integer.
func (m *Manifest) ManifestVersion() int {
	if n, ok := m.Raw["manifest_version"].(json.Number); ok {
		if i, err := strconv.Atoi(n.String()); err == nil {
			return i
		}
	}
	return 0
}

// GeckoPath returns the key holding the Gecko settings: browser_specific_settings, or the older applications.
func (m *Manifest) GeckoPath() string {
	if m.Get("browser_specific_settings") == nil && m.Get("applications") != nil {
		return "applications.gecko"
	}
	return "browser_specific_settings.gecko"
}

// ID returns the add-on id from the Gecko settings, or "".
func (m *Manifest) ID() string {
	return m.String(m.GeckoPath() + ".id")
}

// StringProperty returns the value at path as a string, for a string or a number. It fails if the value is
// missing, of another type, or empty.
func (m *Manifest) StringProperty(path string) (string, error) {
	var s string
	switch v := m.Get(path).(type) {
	case string:
		s = v
	case json.Number:
		s = v.String()
	default:
		return "", fmt.Errorf("manifest key %q is missing or has an invalid type", path)
	}
	if s == "" {
		return "", fmt.Errorf("manifest key %q is empty", path)
	}
	return s, nil
}

var msgPattern = regexp.MustCompile(`__MSG_([A-Za-z0-9@_]+?)__`)

// MessageRefs returns the message names referenced as __MSG_name__ in s.
func MessageRefs(s string) []string {
	var names []string
	for _, m := range msgPattern.FindAllStringSubmatch(s, -1) {
		names = append(names, m[1])
	}
	return names
}

// Messages is a parsed _locales/<locale>/messages.json, keyed by lower-case message name.
type Messages map[string]string

// LoadMessages reads _locales/<locale>/messages.json in dir.
func LoadMessages(dir, locale string) (Messages, error) {
	path := filepath.Join(dir, "_locales", locale, "messages.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	raw, _, err := ParseJSONObject(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	msgs := Messages{}
	for name, v := range raw {
		entry, ok := v.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s: message %q is not an object", path, name)
		}
		text, ok := entry["message"].(string)
		if !ok {
			return nil, fmt.Errorf("%s: message %q has no \"message\" string", path, name)
		}
		msgs[strings.ToLower(name)] = text
	}
	return msgs, nil
}

// Localize replaces __MSG_name__ references in s with messages from the default locale in dir.
func (m *Manifest) Localize(dir, s string) (string, error) {
	if len(MessageRefs(s)) == 0 {
		return s, nil
	}
	locale := m.String("default_locale")
	if locale == "" {
		return "", fmt.Errorf("%q uses messages but the manifest has no default_locale", s)
	}
	msgs, err := LoadMessages(dir, locale)
	if err != nil {
		return "", err
	}
	var missing error
	out := msgPattern.ReplaceAllStringFunc(s, func(ref string) string {
		name := msgPattern.FindStringSubmatch(ref)[1]
		text, ok := msgs[strings.ToLower(name)]
		if !ok {
			missing = fmt.Errorf("the default locale %s has no message %q", locale, name)
		}
		return text
	})
	return out, missing
}
