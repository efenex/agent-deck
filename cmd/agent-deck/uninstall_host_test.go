package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// fakeUninstallHost keeps the uninstaller inside temp dirs: it never runs brew
// or sudo, it only records what it was asked to do.
type fakeUninstallHost struct {
	candidates []string
	brew       bool
	readOnly   string // directory reported as needing sudo

	brewRemoved int
	sudoRemoved []string
}

func (f *fakeUninstallHost) binaryCandidates(string) []string { return f.candidates }
func (f *fakeUninstallHost) brewInstalled() bool              { return f.brew }
func (f *fakeUninstallHost) brewUninstall() error             { f.brewRemoved++; return nil }
func (f *fakeUninstallHost) dirWritable(dir string) bool      { return dir != f.readOnly }
func (f *fakeUninstallHost) sudoRemove(path string) error {
	f.sudoRemoved = append(f.sudoRemoved, path)
	return nil
}

// fakeUninstall installs a fake host whose only binary candidates are under
// home, and restores the previous one when the test ends.
func fakeUninstall(t *testing.T, home string) *fakeUninstallHost {
	t.Helper()
	fake := &fakeUninstallHost{candidates: []string{
		filepath.Join(home, ".local", "bin", "agent-deck"),
		filepath.Join(home, "bin", "agent-deck"),
	}}
	previous := uninstallSys
	uninstallSys = fake
	t.Cleanup(func() { uninstallSys = previous })
	return fake
}

// stubHostCommands puts sudo and brew stubs first on PATH. The returned func
// fails the test if either one ran.
func stubHostCommands(t *testing.T) (assertNotRun func()) {
	t.Helper()
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran")
	for _, name := range []string{"sudo", "brew"} {
		script := fmt.Sprintf("#!/bin/sh\necho \"%s $*\" >> '%s'\nexit 1\n", name, marker)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return func() {
		t.Helper()
		if ran, err := os.ReadFile(marker); err == nil {
			t.Errorf("host command was executed under go test:\n%s", ran)
		}
	}
}

func wantUninstallPanic(t *testing.T, want string, fn func()) {
	t.Helper()
	defer func() {
		t.Helper()
		got := fmt.Sprint(recover())
		if !strings.Contains(got, "under go test") || !strings.Contains(got, want) {
			t.Errorf("panic = %q, want a go test refusal mentioning %q", got, want)
		}
	}()
	fn()
}

// noSuchInstall is outside the temp dir and cannot be a real install. Anything
// that reaches the real filesystem code uses it, so that a regressed guard
// fails the test instead of deleting a binary.
const noSuchInstall = "/agent-deck-guard-test-nonexistent/agent-deck"

func TestUninstallGuard_RealHostRunsNoHostCommandUnderTest(t *testing.T) {
	assertNotRun := stubHostCommands(t)
	host := realUninstallHost{}
	target := filepath.Join(t.TempDir(), "agent-deck")

	wantUninstallPanic(t, "sudo rm -f", func() { _ = host.sudoRemove(target) })
	wantUninstallPanic(t, "brew list", func() { host.brewInstalled() })
	wantUninstallPanic(t, "brew uninstall", func() { _ = host.brewUninstall() })
	assertNotRun()
}

func TestUninstallGuard_PathsOutsideTempDirAreRefused(t *testing.T) {
	link := filepath.Join(t.TempDir(), "escape")
	if err := os.Symlink("/", link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		"/usr/local/bin/agent-deck",
		"/usr/local/bin/.agent-deck-write-test",
		"/etc/agent-deck",
		os.TempDir(),
		filepath.Join(link, "agent-deck"),
		filepath.Join(os.TempDir(), "..", "agent-deck"),
	} {
		wantUninstallPanic(t, "outside the temp dir", func() { guardUninstallPath(path) })
	}
	wantUninstallPanic(t, "outside the temp dir", func() { _ = removeUninstallLocation(noSuchInstall) })
	wantUninstallPanic(t, "outside the temp dir", func() { realUninstallHost{}.dirWritable(filepath.Dir(noSuchInstall)) })

	// Inside the temp dir is allowed, whether or not the path exists, and so is
	// a link that points outside: removing it leaves the target alone.
	guardUninstallPath(filepath.Join(t.TempDir(), "not", "yet", "there"))
	guardUninstallPath(link)
}

// A test that forgets to inject a fake must stop before anything is touched.
func TestUninstallGuard_UninjectedUninstallPanics(t *testing.T) {
	setupTask6XDGEnv(t)
	assertNotRun := stubHostCommands(t)
	// This test runs with the real host. Stop here if the path guard is not
	// active, before it can reach a real install.
	wantUninstallPanic(t, "outside the temp dir", func() { guardUninstallPath(noSuchInstall) })
	if t.Failed() {
		t.FailNow()
	}

	wantUninstallPanic(t, "brew list", func() {
		_ = captureStdoutForTask6(t, func() { handleUninstall([]string{"-y", "--keep-tmux-config"}) })
	})
	assertNotRun()
}

// Even with brew and sudo faked, a candidate outside the temp dir is refused
// before it is looked at, whether or not a binary is installed there.
func TestUninstallGuard_OutsideCandidateIsRefused(t *testing.T) {
	home, _, _, _ := setupTask6XDGEnv(t)
	fake := fakeUninstall(t, home)
	fake.candidates = []string{"/usr/local/bin/agent-deck"}
	fake.readOnly = "/usr/local/bin"

	wantUninstallPanic(t, "/usr/local/bin/agent-deck", func() {
		_ = captureStdoutForTask6(t, func() { handleUninstall([]string{"-y", "--keep-tmux-config"}) })
	})
	if len(fake.sudoRemoved) != 0 {
		t.Errorf("sudoRemove called for %v", fake.sudoRemoved)
	}
}

func TestUninstall_PrivilegedRemovalGoesThroughHost(t *testing.T) {
	home, _, _, _ := setupTask6XDGEnv(t)
	systemDir := filepath.Join(t.TempDir(), "system-bin")
	systemBinary := filepath.Join(systemDir, "agent-deck")
	userBinary := filepath.Join(home, ".local", "bin", "agent-deck")
	mustWrite(t, systemBinary, "binary")
	mustWrite(t, userBinary, "binary")
	assertNotRun := stubHostCommands(t)

	fake := fakeUninstall(t, home)
	fake.candidates = []string{systemBinary, userBinary}
	fake.readOnly = systemDir
	fake.brew = true

	_ = captureStdoutForTask6(t, func() { handleUninstall([]string{"-y", "--keep-tmux-config"}) })

	if want := []string{systemBinary}; !slices.Equal(fake.sudoRemoved, want) {
		t.Errorf("sudoRemove calls = %v, want %v", fake.sudoRemoved, want)
	}
	if fake.brewRemoved != 1 {
		t.Errorf("brewUninstall calls = %d, want 1", fake.brewRemoved)
	}
	if _, err := os.Lstat(userBinary); !os.IsNotExist(err) {
		t.Errorf("writable binary should be removed directly, lstat err=%v", err)
	}
	assertNotRun()
}

func TestUninstall_ProductionBinaryCandidates(t *testing.T) {
	want := []string{"/h/.local/bin/agent-deck", "/usr/local/bin/agent-deck", "/h/bin/agent-deck"}
	if got := (realUninstallHost{}).binaryCandidates("/h"); !slices.Equal(got, want) {
		t.Errorf("binaryCandidates = %v, want %v", got, want)
	}
}

// The guard only holds while sudo is run from the guarded host.
func TestUninstallGuard_SudoIsRunOnlyByTheGuardedHost(t *testing.T) {
	sudoExec := regexp.MustCompile(`exec\.Command(Context)?\([^)\n]*"sudo"`)
	var found []string
	for _, root := range []string{"..", "../../internal"} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			source, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if sudoExec.Match(source) {
				found = append(found, path)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if want := []string{"../agent-deck/uninstall_host.go"}; !slices.Equal(found, want) {
		t.Errorf("files that exec sudo = %v, want only %v", found, want)
	}
}
