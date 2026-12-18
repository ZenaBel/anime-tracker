// Package clipboard reads the system clipboard by shelling out to whatever
// tool the platform has (wl-paste, xclip, xsel, pbpaste, PowerShell), so
// the binary stays dependency-free. Reading is best-effort: callers should
// treat an error as "nothing to paste".
package clipboard

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

const (
	readTimeout = 1500 * time.Millisecond
	maxBytes    = 1 << 20
)

// commands lists the read commands to try on goos, in preference order,
// keeping only those whose binary have() reports as installed.
func commands(goos string, have func(string) bool) [][]string {
	var all [][]string
	switch goos {
	case "darwin":
		all = [][]string{{"pbpaste"}}
	case "windows":
		all = [][]string{{"powershell", "-NoProfile", "-Command", "Get-Clipboard -Raw"}}
	default:
		all = [][]string{
			{"wl-paste", "--no-newline"},
			{"xclip", "-selection", "clipboard", "-o"},
			{"xsel", "--clipboard", "--output"},
		}
	}
	var out [][]string
	for _, c := range all {
		if have(c[0]) {
			out = append(out, c)
		}
	}
	return out
}

// Read returns the clipboard's text, trying each available tool until one
// succeeds.
func Read(ctx context.Context) (string, error) {
	cmds := commands(runtime.GOOS, func(bin string) bool { _, err := exec.LookPath(bin); return err == nil })
	if len(cmds) == 0 {
		return "", errors.New("no clipboard tool found (install wl-clipboard, xclip or xsel)")
	}
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()

	var lastErr error
	for _, c := range cmds {
		out, err := exec.CommandContext(ctx, c[0], c[1:]...).Output()
		if err != nil {
			lastErr = err
			continue
		}
		if len(out) > maxBytes {
			return "", errors.New("clipboard is too large")
		}
		return strings.TrimSpace(string(out)), nil
	}
	return "", lastErr
}
