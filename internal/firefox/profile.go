package firefox

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// ProfileRoots returns the directories where Firefox may keep profiles.ini, most likely first.
func ProfileRoots() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	switch runtime.GOOS {
	case "darwin":
		return []string{filepath.Join(home, "Library", "Application Support", "Firefox")}
	case "windows":
		if appData := os.Getenv("APPDATA"); appData != "" {
			return []string{filepath.Join(appData, "Mozilla", "Firefox")}
		}
		return nil
	default:
		config := os.Getenv("XDG_CONFIG_HOME")
		if config == "" {
			config = filepath.Join(home, ".config")
		}
		return []string{
			filepath.Join(home, ".mozilla", "firefox"),
			filepath.Join(config, "mozilla", "firefox"),
			filepath.Join(home, "snap", "firefox", "common", ".mozilla", "firefox"),
			filepath.Join(home, ".var", "app", "org.mozilla.firefox", ".mozilla", "firefox"),
		}
	}
}

// ProfileEntry is a profile listed in profiles.ini.
type ProfileEntry struct {
	Name    string
	Path    string // absolute
	Default bool
}

// ReadProfilesINI reads the profiles listed in root/profiles.ini. A profile is a default if it is marked as
// such, or is the default of an installation.
func ReadProfilesINI(root string) ([]ProfileEntry, error) {
	f, err := os.Open(filepath.Join(root, "profiles.ini"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	type section struct {
		name   string
		values map[string]string
	}
	var sections []section
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case line == "" || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "#"):
		case strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]"):
			sections = append(sections, section{name: line[1 : len(line)-1], values: map[string]string{}})
		case len(sections) > 0:
			if k, v, ok := strings.Cut(line, "="); ok {
				sections[len(sections)-1].values[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	resolve := func(p string, relative bool) string {
		if relative {
			return filepath.Join(root, filepath.FromSlash(p))
		}
		return p
	}
	installDefaults := map[string]bool{}
	for _, s := range sections {
		if strings.HasPrefix(s.name, "Install") && s.values["Default"] != "" {
			// Installation defaults are relative to the root unless absolute.
			p := s.values["Default"]
			installDefaults[filepath.Clean(resolve(p, !filepath.IsAbs(p)))] = true
		}
	}
	var entries []ProfileEntry
	for _, s := range sections {
		if !strings.HasPrefix(s.name, "Profile") || s.values["Path"] == "" {
			continue
		}
		p := filepath.Clean(resolve(s.values["Path"], s.values["IsRelative"] == "1"))
		entries = append(entries, ProfileEntry{
			Name:    s.values["Name"],
			Path:    p,
			Default: s.values["Default"] == "1" || installDefaults[p],
		})
	}
	return entries, nil
}

// ResolveProfile returns the directory of a profile given as a path or as a name from profiles.ini.
func ResolveProfile(pathOrName string) (string, error) {
	if info, err := os.Stat(pathOrName); err == nil && info.IsDir() {
		return filepath.Abs(pathOrName)
	}
	for _, root := range ProfileRoots() {
		entries, err := ReadProfilesINI(root)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.Name == pathOrName {
				return e.Path, nil
			}
		}
	}
	return "", fmt.Errorf("profile %q is neither a directory nor a profile name in profiles.ini", pathOrName)
}

// IsDefaultProfile tells if a profile is one of the user's default profiles, which must not be modified.
func IsDefaultProfile(pathOrName string) bool {
	if pathOrName == "default" || pathOrName == "default-release" || pathOrName == "dev-edition-default" {
		return true
	}
	abs, err := filepath.Abs(pathOrName)
	if err != nil {
		return false
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	for _, root := range ProfileRoots() {
		entries, err := ReadProfilesINI(root)
		if err != nil {
			continue
		}
		for _, e := range entries {
			p := e.Path
			if real, err := filepath.EvalSymlinks(p); err == nil {
				p = real
			}
			if e.Default && (e.Name == pathOrName || p == abs) {
				return true
			}
		}
	}
	return false
}

// lockFiles are skipped when copying a profile, so the copy can be used while the original is open.
var lockFiles = map[string]bool{"lock": true, ".parentlock": true, "parent.lock": true}

// CopyProfile copies the regular files and directories of a profile into dest, which must exist.
func CopyProfile(src, dest string) error {
	return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil || rel == "." {
			return err
		}
		target := filepath.Join(dest, rel)
		switch {
		case d.IsDir():
			return os.MkdirAll(target, 0o700)
		case d.Type().IsRegular() && !lockFiles[d.Name()]:
			return copyFile(path, target)
		}
		return nil
	})
}

func copyFile(src, dest string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
