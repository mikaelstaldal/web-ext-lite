// Command web-ext-lite runs, lints, packages and signs Firefox WebExtensions. It is a small replacement for
// the parts of Mozilla's web-ext that most extensions need, with no dependencies outside the Go standard
// library.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"syscall"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = ""

func getVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}

type command struct {
	name, summary string
	run           func(ctx context.Context, env *environment, args []string) error
}

var commands = []command{
	{"run", "Run the extension in Firefox as a temporary add-on", runCommand},
	{"build", "Package the extension as a .zip", buildCommand},
	{"lint", "Check the extension for problems", lintCommand},
	{"sign", "Sign the extension through addons.mozilla.org", signCommand},
}

// environment is what a command may use from the process, so tests can replace it.
type environment struct {
	stdin          io.Reader
	stdout, stderr io.Writer
	getenv         func(string) string
}

// exitError ends the program with a status code, after its message, if any, is printed.
type exitError struct {
	code int
	msg  string
}

func (e *exitError) Error() string { return e.msg }

// usageError is a mistake on the command line.
type usageError struct{ msg string }

func (e *usageError) Error() string { return e.msg }

func usageErrorf(format string, args ...any) error {
	return &usageError{fmt.Sprintf(format, args...)}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	env := &environment{stdin: os.Stdin, stdout: os.Stdout, stderr: os.Stderr, getenv: os.Getenv}
	os.Exit(runMain(ctx, env, os.Args[1:]))
}

func printUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: web-ext-lite <command> [options]\n\nCommands:\n")
	for _, c := range commands {
		fmt.Fprintf(w, "  %-7s %s\n", c.name, c.summary)
	}
	fmt.Fprintf(w, "\nRun \"web-ext-lite <command> --help\" for the options of a command.\n"+
		"Every option can also be set in an environment variable: --source-dir as WEB_EXT_SOURCE_DIR.\n")
}

func runMain(ctx context.Context, env *environment, args []string) int {
	if len(args) == 0 {
		printUsage(env.stderr)
		return 2
	}
	switch args[0] {
	case "-h", "--help", "help":
		printUsage(env.stdout)
		return 0
	case "--version", "version":
		fmt.Fprintln(env.stdout, getVersion())
		return 0
	}
	for _, c := range commands {
		if c.name != args[0] {
			continue
		}
		err := c.run(ctx, env, args[1:])
		var exit *exitError
		var usage *usageError
		switch {
		case err == nil:
			return 0
		case errors.Is(err, flag.ErrHelp):
			return 0
		case errors.As(err, &exit):
			if exit.msg != "" {
				fmt.Fprintln(env.stderr, exit.msg)
			}
			return exit.code
		case errors.As(err, &usage):
			fmt.Fprintf(env.stderr, "web-ext-lite %s: %v\n", c.name, err)
			return 2
		default:
			fmt.Fprintf(env.stderr, "web-ext-lite %s: %v\n", c.name, err)
			return 1
		}
	}
	fmt.Fprintf(env.stderr, "web-ext-lite: unknown command %q\n\n", args[0])
	printUsage(env.stderr)
	return 2
}

// flags is a command's options. Each has a long name, an optional one-letter alias, and an environment
// variable, WEB_EXT_ followed by the long name in upper case with "-" as "_".
type flags struct {
	fs      *flag.FlagSet
	name    string
	options []option
}

type option struct {
	long, short, arg, usage, def string
}

func newFlags(name string) *flags {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return &flags{fs: fs, name: name}
}

func (f *flags) add(v flag.Value, long, short, arg, usage, def string) {
	f.fs.Var(v, long, usage)
	if short != "" {
		f.fs.Var(v, short, usage)
	}
	f.options = append(f.options, option{long, short, arg, usage, def})
}

type stringValue struct{ p *string }

func (s stringValue) String() string {
	if s.p == nil {
		return ""
	}
	return *s.p
}
func (s stringValue) Set(v string) error { *s.p = v; return nil }

type boolValue struct{ p *bool }

func (b boolValue) String() string {
	if b.p == nil {
		return "false"
	}
	return strconv.FormatBool(*b.p)
}
func (b boolValue) Set(v string) error {
	x, err := strconv.ParseBool(v)
	if err != nil {
		return err
	}
	*b.p = x
	return nil
}
func (b boolValue) IsBoolFlag() bool { return true }

type listValue struct{ p *[]string }

func (l listValue) String() string {
	if l.p == nil {
		return ""
	}
	return strings.Join(*l.p, ",")
}
func (l listValue) Set(v string) error { *l.p = append(*l.p, v); return nil }

type intValue struct{ p *int }

func (i intValue) String() string {
	if i.p == nil {
		return "0"
	}
	return strconv.Itoa(*i.p)
}
func (i intValue) Set(v string) error {
	x, err := strconv.Atoi(v)
	if err != nil || x < 0 {
		return fmt.Errorf("%q is not a non-negative integer", v)
	}
	*i.p = x
	return nil
}

func (f *flags) String(p *string, long, short, arg, def, usage string) {
	*p = def
	f.add(stringValue{p}, long, short, arg, usage, def)
}

func (f *flags) Bool(p *bool, long, short, usage string) {
	f.add(boolValue{p}, long, short, "", usage, "")
}

func (f *flags) List(p *[]string, long, short, arg, usage string) {
	f.add(listValue{p}, long, short, arg, usage+" (repeatable)", "")
}

func (f *flags) Int(p *int, long, short, arg string, def int, usage string) {
	*p = def
	shown := ""
	if def >= 0 {
		shown = strconv.Itoa(def)
	}
	f.add(intValue{p}, long, short, arg, usage, shown)
}

func envName(long string) string {
	return "WEB_EXT_" + strings.ToUpper(strings.ReplaceAll(long, "-", "_"))
}

func (f *flags) usage(w io.Writer) {
	fmt.Fprintf(w, "Usage: web-ext-lite %s [options]\n\nOptions:\n", f.name)
	opts := append([]option(nil), f.options...)
	sort.SliceStable(opts, func(i, j int) bool { return opts[i].long < opts[j].long })
	for _, o := range opts {
		name := "    --" + o.long
		if o.short != "" {
			name = "-" + o.short + ", --" + o.long
		}
		if o.arg != "" {
			name += " " + o.arg
		}
		usage := o.usage
		if o.def != "" {
			usage += fmt.Sprintf(" (default %s)", o.def)
		}
		fmt.Fprintf(w, "  %-34s %s\n", name, usage)
	}
	fmt.Fprintf(w, "  %-34s %s\n", "-h, --help", "Show this help")
}

// parse sets the options from the environment, then from args. It fails on positional arguments.
func (f *flags) parse(env *environment, args []string) error {
	for _, o := range f.options {
		if v := env.getenv(envName(o.long)); v != "" {
			if err := f.fs.Lookup(o.long).Value.Set(v); err != nil {
				return usageErrorf("%s: %v", envName(o.long), err)
			}
		}
	}
	if err := f.fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			f.usage(env.stdout)
			return err
		}
		return usageErrorf("%v (see --help)", err)
	}
	if f.fs.NArg() > 0 {
		return usageErrorf("unexpected argument %q (see --help)", f.fs.Arg(0))
	}
	return nil
}

// logger writes progress to stdout, and debug messages to stderr when verbose.
type logger struct {
	env     *environment
	verbose bool
}

func (l *logger) infof(format string, args ...any) {
	fmt.Fprintf(l.env.stdout, format+"\n", args...)
}

func (l *logger) warnf(format string, args ...any) {
	fmt.Fprintf(l.env.stderr, "warning: "+format+"\n", args...)
}

func (l *logger) debugf(format string, args ...any) {
	if l.verbose {
		fmt.Fprintf(l.env.stderr, "[debug] "+format+"\n", args...)
	}
}
