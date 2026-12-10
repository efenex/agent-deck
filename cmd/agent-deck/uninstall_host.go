package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// uninstallHost is everything the uninstaller reaches on the machine outside
// the user's own directories. Tests must replace uninstallSys: under go test the
// real host panics instead of running brew or sudo, and guardUninstallPath
// panics on any path outside the temp dir. On 2026-12-09 the uninstall tests
// reached /usr/local/bin/agent-deck through NOPASSWD sudo and deleted it.
type uninstallHost interface {
	binaryCandidates(homeDir string) []string
	brewInstalled() bool
	brewUninstall() error
	dirWritable(dir string) bool
	sudoRemove(path string) error
}

var uninstallSys uninstallHost = realUninstallHost{}

type realUninstallHost struct{}

func (realUninstallHost) binaryCandidates(homeDir string) []string {
	return []string{
		filepath.Join(homeDir, ".local", "bin", "agent-deck"),
		"/usr/local/bin/agent-deck",
		filepath.Join(homeDir, "bin", "agent-deck"),
	}
}

func (realUninstallHost) brewInstalled() bool {
	forbidUnderTest("brew list")
	if _, err := exec.LookPath("brew"); err != nil {
		return false
	}
	return exec.Command("brew", "list", "agent-deck").Run() == nil
}

func (realUninstallHost) brewUninstall() error {
	forbidUnderTest("brew uninstall")
	cmd := exec.Command("brew", "uninstall", "agent-deck")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func (realUninstallHost) dirWritable(dir string) bool {
	testFile := filepath.Join(dir, ".agent-deck-write-test")
	guardUninstallPath(testFile)
	f, err := os.Create(testFile)
	if err != nil {
		return false
	}
	f.Close()
	os.Remove(testFile)
	return true
}

func (realUninstallHost) sudoRemove(path string) error {
	forbidUnderTest("sudo rm -f " + path)
	// #nosec G204 -- path comes from the local uninstall scan (binary install
	// paths), not external input. Fixed "sudo rm -f" args are hardcoded.
	cmd := exec.Command("sudo", "rm", "-f", path)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// forbidUnderTest panics when a test binary is about to run a command that
// changes the host. Outside go test it does nothing.
func forbidUnderTest(command string) {
	if testing.Testing() {
		panic(fmt.Sprintf("uninstall: refusing to run %q under go test; replace uninstallSys with a fake", command))
	}
}

// guardUninstallPath panics when a test binary is about to touch a path outside
// the temp dir, where t.TempDir() lives. Symlinked parents are resolved first;
// the final element is not followed, because removing a link leaves its target.
// Outside go test it does nothing.
func guardUninstallPath(path string) {
	if !testing.Testing() {
		return
	}
	abs, err := filepath.Abs(path)
	if err == nil {
		abs = filepath.Join(resolveExisting(filepath.Dir(abs)), filepath.Base(abs))
		for _, root := range []string{os.TempDir(), os.Getenv("GOTMPDIR")} {
			if root == "" {
				continue
			}
			rel, relErr := filepath.Rel(resolveExisting(root), abs)
			if relErr == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return
			}
		}
	}
	panic(fmt.Sprintf("uninstall: refusing to touch %q under go test: it is outside the temp dir", path))
}

// resolveExisting resolves symlinks in the longest existing prefix of path and
// re-appends the rest, so a not-yet-created path still compares correctly.
func resolveExisting(path string) string {
	rest := ""
	for p := filepath.Clean(path); ; p = filepath.Dir(p) {
		resolved, err := filepath.EvalSymlinks(p)
		if err == nil {
			return filepath.Join(resolved, rest)
		}
		if !errors.Is(err, os.ErrNotExist) || p == filepath.Dir(p) {
			return filepath.Clean(path)
		}
		rest = filepath.Join(filepath.Base(p), rest)
	}
}
