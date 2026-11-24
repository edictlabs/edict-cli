package edictcli

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
)

// errNoBrowser means this session has no browser edict can open: a remote
// shell, a CI job, or a desktop-less Linux or BSD machine.
var errNoBrowser = errors.New("no browser to open in this session")

// openBrowser opens url in the developer's browser. It is a variable so
// tests can record the URL instead of opening a browser.
var openBrowser = func(url string) error {
	name, args, err := browserCommand(runtime.GOOS, os.Getenv, exec.LookPath, url)
	if err != nil {
		return err
	}
	// The URL is one argument to the platform's opener; no shell parses it.
	cmd := exec.Command(name, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	// The opener hands the URL to the browser and exits on its own; edict
	// does not wait for it, since some openers stay until the browser does.
	return cmd.Process.Release()
}

// browserCommand returns the program and arguments that open url on goos,
// or errNoBrowser when the session has no browser to open: over SSH a
// browser would open on the remote machine's screen, if any, and in CI on
// no one's. On Linux and the BSDs a browser needs a graphical session and
// xdg-open.
func browserCommand(goos string, getenv func(string) string, lookPath func(string) (string, error), url string) (string, []string, error) {
	if getenv("SSH_CONNECTION") != "" || getenv("SSH_TTY") != "" || getenv("CI") != "" {
		return "", nil, errNoBrowser
	}
	switch goos {
	case "darwin":
		return "open", []string{url}, nil
	case "windows":
		return "rundll32", []string{"url.dll,FileProtocolHandler", url}, nil
	case "linux", "freebsd", "openbsd", "netbsd", "dragonfly":
		if getenv("DISPLAY") == "" && getenv("WAYLAND_DISPLAY") == "" {
			return "", nil, errNoBrowser
		}
		if _, err := lookPath("xdg-open"); err != nil {
			return "", nil, errNoBrowser
		}
		return "xdg-open", []string{url}, nil
	default:
		return "", nil, errNoBrowser
	}
}
