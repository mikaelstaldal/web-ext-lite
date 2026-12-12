package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/mikaelstaldal/web-ext-lite/internal/manifest"
	"github.com/mikaelstaldal/web-ext-lite/internal/xpi"
)

const (
	defaultArtifactsDir     = "./web-ext-artifacts"
	defaultFilenameTemplate = "{name}-{version}.zip"
)

// commonOptions are the options most commands share.
type commonOptions struct {
	sourceDir    string
	artifactsDir string
	ignoreFiles  []string
	verbose      bool
}

func (c *commonOptions) register(f *flags) {
	f.String(&c.sourceDir, "source-dir", "s", "DIR", ".", "Directory of the extension")
	f.String(&c.artifactsDir, "artifacts-dir", "a", "DIR", defaultArtifactsDir, "Directory for packages")
	f.List(&c.ignoreFiles, "ignore-files", "i", "GLOB",
		"Files to leave out, as globs relative to the source directory")
	f.Bool(&c.verbose, "verbose", "v", "Show debug output")
}

func (c *commonOptions) filter() (*xpi.Filter, error) {
	if info, err := os.Stat(c.sourceDir); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("the source directory %s does not exist", c.sourceDir)
	}
	return xpi.NewFilter(c.sourceDir, c.ignoreFiles, c.artifactsDir)
}

func buildCommand(_ context.Context, env *environment, args []string) error {
	var opts commonOptions
	var overwrite bool
	var filename string
	f := newFlags("build")
	opts.register(f)
	f.Bool(&overwrite, "overwrite-dest", "o", "Replace an existing package")
	f.String(&filename, "filename", "n", "TEMPLATE", defaultFilenameTemplate,
		"Package file name; {key} is replaced by a manifest value, such as {name} or {version}")
	if err := f.parse(env, args); err != nil {
		return err
	}
	log := &logger{env: env, verbose: opts.verbose}
	dest, err := build(&opts, filename, opts.artifactsDir, overwrite, log)
	if err != nil {
		return err
	}
	log.infof("Your web extension is ready: %s", dest)
	return nil
}

// build packages the extension into outDir and returns the package path.
func build(opts *commonOptions, filenameTemplate, outDir string, overwrite bool, log *logger) (string, error) {
	filter, err := opts.filter()
	if err != nil {
		return "", err
	}
	m, err := manifest.Load(opts.sourceDir)
	if err != nil {
		return "", err
	}
	name, err := packageName(m, opts.sourceDir, filenameTemplate)
	if err != nil {
		return "", err
	}
	files, err := filter.Files()
	if err != nil {
		return "", err
	}
	log.debugf("packaging %d files from %s", len(files), filter.SourceDir())
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", err
	}
	dest := filepath.Join(outDir, name)
	if _, err := os.Stat(dest); err == nil && !overwrite {
		return "", fmt.Errorf("%s already exists (use --overwrite-dest to replace it)", dest)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err := xpi.WriteZip(filter.SourceDir(), files, dest); err != nil {
		return "", err
	}
	return dest, nil
}

var (
	templateKey = regexp.MustCompile(`\{([A-Za-z0-9._]+?)\}`)
	unsafeChars = regexp.MustCompile(`[^a-z0-9.-]+`)
)

// packageName fills in a file name template from the manifest, with the name localized.
func packageName(m *manifest.Manifest, dir, template string) (string, error) {
	var firstErr error
	name := templateKey.ReplaceAllStringFunc(template, func(key string) string {
		prop := key[1 : len(key)-1]
		v, err := m.StringProperty(prop)
		if err == nil && prop == "name" {
			v, err = m.Localize(dir, v)
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
		return unsafeChars.ReplaceAllString(strings.ToLower(v), "_")
	})
	if firstErr != nil {
		return "", firstErr
	}
	if strings.ContainsAny(name, `/\`) {
		return "", usageErrorf("the file name %q from template %q must not contain a path", name, template)
	}
	if ext := filepath.Ext(name); ext != ".zip" && ext != ".xpi" {
		return "", usageErrorf("the file name %q from template %q must end in .zip or .xpi", name, template)
	}
	return name, nil
}
