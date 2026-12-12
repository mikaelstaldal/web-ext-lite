package firefox

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// flatpakPrefix selects a Firefox installed with Flatpak, as in "flatpak:org.mozilla.firefox".
const flatpakPrefix = "flatpak:"

// Options describe how to start Firefox.
type Options struct {
	// Binary is a path, a command on $PATH, "flatpak:<app id>", or "" for the system's Firefox.
	Binary string
	// ProfileDir is the profile directory.
	ProfileDir string
	// DebuggerPort is the port of the remote debugger server, on localhost.
	DebuggerPort int
	// Args are extra command-line arguments.
	Args []string
	// ExtensionDirs are the directories Firefox must be able to read, for Flatpak.
	ExtensionDirs []string
	// Stdout and Stderr receive Firefox's output; nil discards it.
	Stdout, Stderr io.Writer
}

// DefaultBinary returns the usual location of Firefox on this system.
func DefaultBinary() string {
	switch runtime.GOOS {
	case "darwin":
		return "/Applications/Firefox.app/Contents/MacOS/firefox"
	case "windows":
		for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)"} {
			if dir := os.Getenv(env); dir != "" {
				p := filepath.Join(dir, "Mozilla Firefox", "firefox.exe")
				if _, err := os.Stat(p); err == nil {
					return p
				}
			}
		}
		return "firefox.exe"
	default:
		return "firefox"
	}
}

// Command makes the command that starts Firefox, without starting it.
func Command(o Options) (*exec.Cmd, error) {
	args := []string{
		"-start-debugger-server", strconv.Itoa(o.DebuggerPort),
		"-foreground", "-no-remote",
		"-profile", o.ProfileDir,
	}
	args = append(args, o.Args...)
	binary := o.Binary
	if binary == "" {
		binary = DefaultBinary()
	}
	if appID, ok := strings.CutPrefix(binary, flatpakPrefix); ok {
		if appID == "" {
			return nil, errors.New("missing Flatpak application id after \"flatpak:\"")
		}
		fp := []string{"run", "--filesystem=" + o.ProfileDir}
		for _, d := range o.ExtensionDirs {
			fp = append(fp, "--filesystem="+d+":ro")
		}
		fp = append(fp, "--share=network", "--die-with-parent", appID)
		args = append(fp, args...)
		binary = "flatpak"
	}
	path, err := exec.LookPath(binary)
	if err != nil {
		return nil, fmt.Errorf("cannot find Firefox (use --firefox): %w", err)
	}
	cmd := exec.Command(path, args...)
	cmd.Env = append(os.Environ(), "XPCOM_DEBUG_BREAK=stack", "NS_TRACE_MALLOC_DISABLE_STACKS=1")
	cmd.Stdout = o.Stdout
	cmd.Stderr = o.Stderr
	setProcessGroup(cmd)
	return cmd, nil
}

// FreePort returns a TCP port on localhost that was free a moment ago.
func FreePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer func() { _ = l.Close() }()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// IsSnap tells if a Firefox binary is, or runs, the Snap package. Snap confinement gives Firefox its own /tmp
// and hides dot-directories in $HOME from it, so profiles and extensions must be elsewhere.
func IsSnap(binary string) bool {
	if runtime.GOOS != "linux" || strings.HasPrefix(binary, flatpakPrefix) {
		return false
	}
	if binary == "" {
		binary = DefaultBinary()
	}
	path, err := exec.LookPath(binary)
	if err != nil {
		return false
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	if strings.HasPrefix(path, "/snap/") || filepath.Base(path) == "snap" {
		return true
	}
	// Ubuntu's /usr/bin/firefox is a small script that runs /snap/bin/firefox.
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 8192)
	n, _ := io.ReadFull(f, head)
	head = head[:n]
	return bytes.HasPrefix(head, []byte("#!")) && bytes.Contains(head, []byte("/snap/bin/firefox"))
}

// SnapProfileBase returns a directory for temporary profiles that the Firefox Snap can read and write.
func SnapProfileBase() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, "snap", "firefox", "common", "web-ext-lite")
	return dir, os.MkdirAll(dir, 0o700)
}
