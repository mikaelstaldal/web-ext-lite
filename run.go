package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/mikaelstaldal/web-ext-lite/internal/firefox"
	"github.com/mikaelstaldal/web-ext-lite/internal/manifest"
	"github.com/mikaelstaldal/web-ext-lite/internal/rdp"
	"github.com/mikaelstaldal/web-ext-lite/internal/xpi"
)

// Timings of run, variables so tests can shorten them.
var (
	connectTimeout = 60 * time.Second
	connectRetry   = 120 * time.Millisecond
	stopTimeout    = 10 * time.Second
	watchInterval  = 500 * time.Millisecond
)

type runOptions struct {
	commonOptions
	targets            []string
	firefoxBinary      string
	profile            string
	createProfile      bool
	keepProfileChanges bool
	noReload           bool
	noInput            bool
	watchFiles         []string
	watchIgnored       []string
	prefs              []string
	startURLs          []string
	args               []string
	devtools           bool
	browserConsole     bool
	preInstall         bool
}

func runCommand(ctx context.Context, env *environment, args []string) error {
	var o runOptions
	f := newFlags("run")
	o.register(f)
	f.List(&o.targets, "target", "t", "TARGET", "Where to run; only firefox-desktop is supported")
	f.String(&o.firefoxBinary, "firefox", "f", "BINARY", "",
		"Firefox binary: a path, a command, or flatpak:<app id> (default the system's Firefox)")
	f.String(&o.profile, "firefox-profile", "p", "PROFILE", "",
		"Profile directory or name to start from; it is copied unless --keep-profile-changes")
	f.Bool(&o.createProfile, "profile-create-if-missing", "",
		"Create the --firefox-profile directory if it does not exist (needs --keep-profile-changes)")
	f.Bool(&o.keepProfileChanges, "keep-profile-changes", "", "Use --firefox-profile itself instead of a copy")
	f.Bool(&o.noReload, "no-reload", "", "Do not reload the extension when its files change")
	f.Bool(&o.noInput, "no-input", "", "Do not read commands from standard input")
	f.List(&o.watchFiles, "watch-file", "", "FILE", "Watch only these files for changes")
	f.List(&o.watchIgnored, "watch-ignored", "", "GLOB", "Files not to watch for changes")
	f.List(&o.prefs, "pref", "", "NAME=VALUE", "Set a Firefox preference")
	f.List(&o.startURLs, "start-url", "u", "URL", "Open this URL at start")
	f.List(&o.args, "arg", "", "ARG", "Extra Firefox command-line argument")
	f.Bool(&o.devtools, "devtools", "", "Open the developer tools for the extension")
	f.Bool(&o.browserConsole, "browser-console", "", "Open the browser console")
	f.Bool(&o.browserConsole, "bc", "", "Same as --browser-console")
	f.Bool(&o.preInstall, "pre-install", "", "Not supported")
	if err := f.parse(env, args); err != nil {
		return err
	}
	for _, t := range o.targets {
		if t != "firefox-desktop" {
			return usageErrorf("target %q is not supported; only firefox-desktop is", t)
		}
	}
	if o.preInstall {
		return usageErrorf("--pre-install is not supported")
	}
	if o.createProfile && (!o.keepProfileChanges || o.profile == "") {
		return usageErrorf("--profile-create-if-missing needs --firefox-profile and --keep-profile-changes")
	}
	if o.keepProfileChanges && o.profile == "" {
		return usageErrorf("--keep-profile-changes needs --firefox-profile")
	}
	prefs := map[string]any{}
	for k, v := range firefox.DefaultPrefs {
		prefs[k] = v
	}
	for _, p := range o.prefs {
		name, value, err := firefox.ParsePref(p)
		if err != nil {
			return usageErrorf("--pref: %v", err)
		}
		prefs[name] = value
	}
	log := &logger{env: env, verbose: o.verbose}
	return o.run(ctx, env, log, prefs)
}

func (o *runOptions) run(ctx context.Context, env *environment, log *logger, prefs map[string]any) error {
	sourceDir, err := filepath.Abs(o.sourceDir)
	if err != nil {
		return err
	}
	if _, err := manifest.Load(sourceDir); err != nil {
		return err
	}
	snap := firefox.IsSnap(o.firefoxBinary)
	if snap {
		log.debugf("Firefox is a Snap package")
		if home, err := os.UserHomeDir(); err == nil {
			if rel, err := filepath.Rel(home, sourceDir); err == nil && hasHiddenPart(rel) {
				log.warnf("the Firefox Snap cannot read hidden directories in your home directory, such as in %s",
					sourceDir)
			}
		}
	}

	profileDir, cleanup, err := o.prepareProfile(snap, log)
	if err != nil {
		return err
	}
	defer cleanup()
	if err := firefox.WriteUserJS(profileDir, prefs); err != nil {
		return err
	}

	port, err := firefox.FreePort()
	if err != nil {
		return err
	}
	var fxArgs []string
	if o.browserConsole {
		fxArgs = append(fxArgs, "-jsconsole")
	}
	for _, u := range o.startURLs {
		fxArgs = append(fxArgs, "--url", u)
	}
	fxArgs = append(fxArgs, o.args...)
	var output io.Writer
	if o.verbose {
		output = env.stderr
	}
	cmd, err := firefox.Command(firefox.Options{
		Binary: o.firefoxBinary, ProfileDir: profileDir, DebuggerPort: port, Args: fxArgs,
		ExtensionDirs: []string{sourceDir}, Stdout: output, Stderr: output,
	})
	if err != nil {
		return err
	}
	log.debugf("starting %s", strings.Join(cmd.Args, " "))
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("starting Firefox: %w", err)
	}
	// exited is closed when Firefox has exited, with its status in waitErr.
	exited := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = cmd.Wait()
		close(exited)
	}()
	stop := func() {
		select {
		case <-exited:
			return
		default:
		}
		log.debugf("stopping Firefox")
		_ = firefox.Terminate(cmd)
		select {
		case <-exited:
		case <-time.After(stopTimeout):
			_ = firefox.Kill(cmd)
			<-exited
		}
	}
	defer stop()

	client, err := connect(ctx, port, exited, log)
	if err != nil {
		if ctx.Err() != nil {
			log.infof("Stopping Firefox")
			return nil
		}
		return err
	}
	defer func() { _ = client.Close() }()
	client.Logf = log.debugf

	id, err := client.InstallTemporaryAddon(ctx, sourceDir, o.devtools)
	if err != nil {
		if ctx.Err() != nil {
			log.infof("Stopping Firefox")
			return nil
		}
		return fmt.Errorf("installing the extension: %w", err)
	}
	log.infof("Installed %s as a temporary add-on (%s)", sourceDir, id)

	reload := func(reason string) {
		if _, err := manifest.Load(sourceDir); err != nil {
			log.warnf("not reloading: %v", err)
			return
		}
		rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if err := client.ReloadAddon(rctx, id); err != nil {
			log.warnf("reloading failed: %v", err)
			return
		}
		log.infof("Reloaded the extension (%s) at %s", reason, time.Now().Format("15:04:05"))
	}
	if !o.noReload {
		w, err := o.newWatcher(sourceDir)
		if err != nil {
			return err
		}
		go w.run(ctx, func() { reload("files changed") })
	}
	if !o.noInput {
		log.infof("Press R and Enter to reload the extension; press Ctrl-C to quit.")
		go readCommands(env.stdin, func() { reload("asked") })
	} else {
		log.infof("Press Ctrl-C to quit.")
	}

	select {
	case <-exited:
		var exitErr interface{ ExitCode() int }
		if errors.As(waitErr, &exitErr) && exitErr.ExitCode() > 0 {
			return fmt.Errorf("firefox exited with status %d", exitErr.ExitCode())
		}
		log.infof("Firefox closed")
		return nil
	case <-ctx.Done():
		log.infof("Stopping Firefox")
		return nil
	}
}

func hasHiddenPart(rel string) bool {
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if strings.HasPrefix(part, ".") && part != "." {
			return true
		}
	}
	return false
}

// prepareProfile returns the profile directory to use and a function that removes it if it is temporary.
func (o *runOptions) prepareProfile(snap bool, log *logger) (string, func(), error) {
	noop := func() {}
	if o.profile != "" && o.keepProfileChanges {
		if firefox.IsDefaultProfile(o.profile) {
			return "", noop, fmt.Errorf("refusing to change the default profile %q, which would make it unsafe for "+
				"daily use; use another profile", o.profile)
		}
		dir, err := firefox.ResolveProfile(o.profile)
		if err != nil && o.createProfile {
			dir, err = filepath.Abs(o.profile)
			if err == nil {
				log.infof("Creating the profile directory %s", dir)
				err = os.MkdirAll(dir, 0o700)
			}
		}
		if err != nil {
			return "", noop, err
		}
		log.debugf("using the profile %s", dir)
		return dir, noop, nil
	}
	base := ""
	if snap {
		var err error
		if base, err = firefox.SnapProfileBase(); err != nil {
			return "", noop, err
		}
	}
	dir, err := os.MkdirTemp(base, "web-ext-lite-profile-")
	if err != nil {
		return "", noop, err
	}
	cleanup := func() {
		if err := os.RemoveAll(dir); err != nil {
			log.warnf("cannot remove the temporary profile: %v", err)
		}
	}
	if o.profile != "" {
		src, err := firefox.ResolveProfile(o.profile)
		if err == nil {
			log.debugf("copying the profile %s", src)
			err = firefox.CopyProfile(src, dir)
		}
		if err != nil {
			cleanup()
			return "", noop, fmt.Errorf("copying the profile: %w", err)
		}
	}
	log.debugf("using the temporary profile %s", dir)
	return dir, cleanup, nil
}

// connect connects to the debugger server of a starting Firefox, retrying until it listens.
func connect(ctx context.Context, port int, exited <-chan struct{}, log *logger) (*rdp.Client, error) {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	for attempt := 1; ; attempt++ {
		dctx, dcancel := context.WithTimeout(ctx, 5*time.Second)
		client, err := rdp.Dial(dctx, addr)
		dcancel()
		if err == nil {
			log.debugf("connected to the Firefox debugger on %s", addr)
			return client, nil
		}
		if !errors.Is(err, syscall.ECONNREFUSED) && ctx.Err() == nil {
			log.debugf("connecting to the debugger: %v", err)
		}
		select {
		case <-exited:
			return nil, errors.New("firefox exited before its debugger could be reached; " +
				"run with --verbose to see its output")
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return nil, fmt.Errorf("could not connect to the Firefox debugger on %s within %s", addr, connectTimeout)
			}
			return nil, ctx.Err()
		case <-time.After(connectRetry):
		}
	}
}

// readCommands calls reload for each line "r" on standard input, until it ends.
func readCommands(in io.Reader, reload func()) {
	sc := bufio.NewScanner(in)
	for sc.Scan() {
		if strings.EqualFold(strings.TrimSpace(sc.Text()), "r") {
			reload()
		}
	}
}

// watcher polls files for changes.
type watcher struct {
	sourceDir string
	filter    *xpi.Filter
	files     []string // if set, only these, relative to sourceDir
}

func (o *runOptions) newWatcher(sourceDir string) (*watcher, error) {
	ignore := append(append([]string(nil), o.ignoreFiles...), o.watchIgnored...)
	filter, err := xpi.NewFilter(sourceDir, ignore, o.artifactsDir)
	if err != nil {
		return nil, err
	}
	w := &watcher{sourceDir: sourceDir, filter: filter}
	for _, f := range o.watchFiles {
		abs, err := filepath.Abs(f)
		if err != nil {
			return nil, err
		}
		w.files = append(w.files, abs)
	}
	return w, nil
}

type fileState struct {
	size    int64
	modTime time.Time
}

func (w *watcher) snapshot() map[string]fileState {
	snap := map[string]fileState{}
	paths := w.files
	if len(paths) == 0 {
		rel, err := w.filter.Files()
		if err != nil {
			return snap
		}
		for _, r := range rel {
			paths = append(paths, filepath.Join(w.sourceDir, filepath.FromSlash(r)))
		}
	}
	for _, p := range paths {
		if info, err := os.Stat(p); err == nil {
			snap[p] = fileState{info.Size(), info.ModTime()}
		}
	}
	return snap
}

func sameSnapshot(a, b map[string]fileState) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || !w.modTime.Equal(v.modTime) || w.size != v.size {
			return false
		}
	}
	return true
}

// run calls onChange after files change and then stay unchanged for one interval, until ctx is done.
func (w *watcher) run(ctx context.Context, onChange func()) {
	last := w.snapshot()
	pending := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(watchInterval):
		}
		cur := w.snapshot()
		changed := !sameSnapshot(last, cur)
		last = cur
		switch {
		case changed:
			pending = true
		case pending:
			pending = false
			onChange()
		}
	}
}
