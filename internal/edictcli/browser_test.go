package edictcli

import (
	"errors"
	"reflect"
	"testing"
)

func TestBrowserCommand(t *testing.T) {
	const url = "https://platform.edictlabs.ai/lane/preflight/report#r=e30"
	found := func(string) (string, error) { return "/usr/bin/xdg-open", nil }
	missing := func(string) (string, error) { return "", errors.New("not found") }
	cases := []struct {
		name     string
		goos     string
		env      map[string]string
		lookPath func(string) (string, error)
		wantName string
		wantArgs []string
	}{
		{name: "macOS", goos: "darwin", wantName: "open", wantArgs: []string{url}},
		{name: "Windows", goos: "windows", wantName: "rundll32", wantArgs: []string{"url.dll,FileProtocolHandler", url}},
		{name: "Linux X11", goos: "linux", env: map[string]string{"DISPLAY": ":0"}, lookPath: found, wantName: "xdg-open", wantArgs: []string{url}},
		{name: "Linux Wayland", goos: "linux", env: map[string]string{"WAYLAND_DISPLAY": "wayland-0"}, lookPath: found, wantName: "xdg-open", wantArgs: []string{url}},
		{name: "FreeBSD desktop", goos: "freebsd", env: map[string]string{"DISPLAY": ":0"}, lookPath: found, wantName: "xdg-open", wantArgs: []string{url}},
		{name: "Linux without a display", goos: "linux", lookPath: found},
		{name: "Linux without xdg-open", goos: "linux", env: map[string]string{"DISPLAY": ":0"}, lookPath: missing},
		{name: "macOS over SSH", goos: "darwin", env: map[string]string{"SSH_CONNECTION": "10.0.0.1 22 10.0.0.2 22"}},
		{name: "SSH terminal", goos: "linux", env: map[string]string{"SSH_TTY": "/dev/pts/0", "DISPLAY": ":0"}, lookPath: found},
		{name: "CI", goos: "darwin", env: map[string]string{"CI": "true"}},
		{name: "other system", goos: "plan9"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lookPath := tc.lookPath
			if lookPath == nil {
				lookPath = func(string) (string, error) {
					t.Error("lookPath called where no opener needs it")
					return "", errors.New("unexpected")
				}
			}
			name, args, err := browserCommand(tc.goos, func(k string) string { return tc.env[k] }, lookPath, url)
			if tc.wantName == "" {
				if !errors.Is(err, errNoBrowser) || name != "" || args != nil {
					t.Errorf("got %q %q, %v; want errNoBrowser", name, args, err)
				}
				return
			}
			if err != nil || name != tc.wantName || !reflect.DeepEqual(args, tc.wantArgs) {
				t.Errorf("got %q %q, %v; want %q %q", name, args, err, tc.wantName, tc.wantArgs)
			}
		})
	}
}
