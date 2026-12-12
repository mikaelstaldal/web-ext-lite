// Package xpi selects the files of an extension and packages them as a zip.
package xpi

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// DefaultIgnored are the patterns that are always excluded: packages, hidden files and folders, and node_modules.
var DefaultIgnored = []string{"**/*.xpi", "**/*.zip", "**/.*", "**/node_modules"}

// Filter decides which files of a source directory belong to the extension.
type Filter struct {
	sourceDir string
	patterns  []string
}

// NewFilter makes a filter for sourceDir with the default patterns, the given extra patterns (relative to
// sourceDir, or absolute), and artifactsDir if it is inside sourceDir.
func NewFilter(sourceDir string, ignore []string, artifactsDir string) (*Filter, error) {
	abs, err := filepath.Abs(sourceDir)
	if err != nil {
		return nil, err
	}
	f := &Filter{sourceDir: abs}
	f.patterns = append(f.patterns, DefaultIgnored...)
	for _, p := range ignore {
		if err := f.add(p); err != nil {
			return nil, err
		}
	}
	if artifactsDir != "" {
		if a, err := filepath.Abs(artifactsDir); err == nil {
			if rel, ok := inside(abs, a); ok {
				f.patterns = append(f.patterns, escapeGlob(filepath.ToSlash(rel)))
			}
		}
	}
	return f, nil
}

// unsupported matches glob syntax of minimatch that this filter does not implement: extglobs such as @(a|b).
var unsupported = regexp.MustCompile(`[@!+*?]\(`)

// add adds a pattern. Braces are expanded, as in "*.{pem,key}". Syntax that would be silently misread, such as
// negation or extglobs, is an error, so that a file meant to be left out is never packaged by mistake.
func (f *Filter) add(pattern string) error {
	if strings.HasPrefix(pattern, "!") || unsupported.MatchString(pattern) {
		return fmt.Errorf("unsupported ignore pattern %q: negation and extglobs are not supported", pattern)
	}
	expanded, err := expandBraces(pattern)
	if err != nil {
		return fmt.Errorf("invalid ignore pattern %q: %w", pattern, err)
	}
	for _, p := range expanded {
		if filepath.IsAbs(p) {
			rel, ok := inside(f.sourceDir, p)
			if !ok {
				continue // outside the source directory, so it cannot match
			}
			p = rel
		}
		p = path.Clean(filepath.ToSlash(p))
		p = strings.TrimPrefix(p, "./")
		for _, seg := range strings.Split(p, "/") {
			if _, err := path.Match(seg, ""); err != nil {
				return fmt.Errorf("invalid ignore pattern %q: %w", pattern, err)
			}
		}
		f.patterns = append(f.patterns, p)
	}
	return nil
}

// expandBraces expands {a,b} alternatives, which may nest, into separate patterns. A brace group without a
// comma, or an escaped brace, is kept literally.
func expandBraces(pattern string) ([]string, error) {
	depth, open := 0, -1
	commas := []int{}
	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case '\\':
			i++
		case '{':
			if depth == 0 {
				open = i
				commas = commas[:0]
			}
			depth++
		case ',':
			if depth == 1 {
				commas = append(commas, i)
			}
		case '}':
			if depth == 0 {
				continue
			}
			depth--
			if depth > 0 || len(commas) == 0 {
				continue
			}
			prefix, suffix := pattern[:open], pattern[i+1:]
			var out []string
			start := open + 1
			for _, end := range append(commas, i) {
				alts, err := expandBraces(prefix + pattern[start:end] + suffix)
				if err != nil {
					return nil, err
				}
				out = append(out, alts...)
				start = end + 1
			}
			return out, nil
		}
	}
	if depth > 0 {
		return nil, fmt.Errorf("unbalanced {")
	}
	return []string{pattern}, nil
}

// inside returns target relative to dir, if target is strictly inside dir.
func inside(dir, target string) (string, bool) {
	rel, err := filepath.Rel(dir, target)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
}

// escapeGlob makes a pattern that matches name literally.
func escapeGlob(name string) string {
	var b strings.Builder
	for _, r := range name {
		if strings.ContainsRune(`*?[\`, r) {
			b.WriteRune('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Wanted tells if the file or directory at rel (slash-separated, relative to the source directory) is included.
// A directory that is not wanted is skipped with all its contents.
func (f *Filter) Wanted(rel string) bool {
	for _, p := range f.patterns {
		if MatchGlob(p, rel) {
			return false
		}
	}
	return true
}

// MatchGlob matches a slash-separated name against a pattern where "**" matches any number of path segments
// and the other segments are matched with path.Match. As in minimatch, wildcards do not match a leading dot.
func MatchGlob(pattern, name string) bool {
	return matchSegments(strings.Split(pattern, "/"), strings.Split(name, "/"))
}

func matchSegments(pat, name []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			rest := pat[1:]
			for i := 0; i <= len(name); i++ {
				if matchSegments(rest, name[i:]) {
					return true
				}
				if i < len(name) && strings.HasPrefix(name[i], ".") {
					return false
				}
			}
			return false
		}
		if len(name) == 0 || !matchSegment(pat[0], name[0]) {
			return false
		}
		pat, name = pat[1:], name[1:]
	}
	return len(name) == 0
}

func matchSegment(pat, name string) bool {
	if strings.HasPrefix(name, ".") && !strings.HasPrefix(pat, ".") && pat != name {
		return false
	}
	ok, err := path.Match(pat, name)
	return err == nil && ok
}

// Files lists the wanted regular files in the source directory as sorted slash-separated relative paths.
// Symbolic links are followed.
func (f *Filter) Files() ([]string, error) {
	var files []string
	visited := map[string]bool{}
	var walk func(rel string) error
	walk = func(rel string) error {
		dir := filepath.Join(f.sourceDir, filepath.FromSlash(rel))
		real, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return err
		}
		if visited[real] {
			return fmt.Errorf("%s: symbolic link loop", dir)
		}
		visited[real] = true
		defer delete(visited, real)
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			child := e.Name()
			if rel != "" {
				child = rel + "/" + e.Name()
			}
			if !f.Wanted(child) {
				continue
			}
			info, err := os.Stat(filepath.Join(dir, e.Name()))
			if err != nil {
				return err
			}
			switch {
			case info.IsDir():
				if err := walk(child); err != nil {
					return err
				}
			case info.Mode().IsRegular():
				files = append(files, child)
			}
		}
		return nil
	}
	if err := walk(""); err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}

// SourceDir returns the absolute source directory.
func (f *Filter) SourceDir() string {
	return f.sourceDir
}
