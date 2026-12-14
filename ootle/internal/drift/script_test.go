package drift

import (
	"bytes"
	"errors"
	"go/ast"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// fingerprintPackages returns the directories under ootle/, relative to the
// repository root, that record fingerprints (FingerprintFile), sorted.
func fingerprintPackages(t *testing.T) []string {
	t.Helper()
	repo := filepath.Join("..", "..", "..")
	var out []string
	err := filepath.WalkDir(filepath.Join(repo, "ootle"), func(p string, d os.DirEntry, err error) error {
		pkg := filepath.Dir(filepath.Dir(p))
		if err != nil || d.IsDir() || filepath.Join(pkg, filepath.FromSlash(FingerprintFile)) != p {
			return err
		}
		rel, err := filepath.Rel(repo, pkg)
		out = append(out, filepath.ToSlash(rel))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	if len(out) < 4 {
		t.Fatalf("found only %d packages that record fingerprints: %v; the scan is broken", len(out), out)
	}
	return out
}

// TestFingerprintPackagesRunDriftTest (R2-DRIFT-7): every package that
// records fingerprints declares a TestUpstreamDrift that a plain `go test`
// compiles, so scripts/check-ootle-drift.sh runs it. A drift test behind a
// build tag, renamed or deleted would leave the package's recorded types,
// deps and tables uncompared.
func TestFingerprintPackagesRunDriftTest(t *testing.T) {
	for _, dir := range fingerprintPackages(t) {
		pkgs, err := parseTestFiles(filepath.Join("..", "..", "..", filepath.FromSlash(dir)))
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, pkg := range pkgs {
			for _, f := range pkg.Files {
				for _, decl := range f.Decls {
					if fd, ok := decl.(*ast.FuncDecl); ok && fd.Recv == nil && fd.Name.Name == "TestUpstreamDrift" {
						found = true
					}
				}
			}
		}
		if !found {
			t.Errorf("%s records fingerprints in %s but has no TestUpstreamDrift that `go test` compiles (none, renamed, or behind a build constraint); scripts/check-ootle-drift.sh would not compare it", dir, FingerprintFile)
		}
	}
}

// TestDriftScriptRequiresEachPackagesDriftTest (R2-DRIFT-7): the script
// fails unless every package that records fingerprints ran its own
// TestUpstreamDrift. Other TestUpstreamDrift* tests (rustsrc's
// TestUpstreamDriftSources, a package's extra drift tests) do not stand in
// for a package whose drift test did not run. The script runs with a fake go
// that prints a canned test log.
func TestDriftScriptRequiresEachPackagesDriftTest(t *testing.T) {
	for _, tool := range []string{"bash", "git"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not found: %v", tool, err)
		}
	}
	const module = "github.com/Jagtech-Services/go-tari-grpc-lib/v3"
	pkgs := fingerprintPackages(t)

	// An upstream checkout: any git repository with a commit.
	src := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q"},
		{"-c", "user.name=drift", "-c", "user.email=drift@example.invalid", "commit", "-q", "--allow-empty", "-m", "x"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = src
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Skipf("git %v: %v: %s", args, err, out)
		}
	}

	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte("#!/bin/sh\ncat \"$FAKE_GO_LOG\"\nexit \"${FAKE_GO_STATUS:-0}\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "..", "scripts", "check-ootle-drift.sh"))
	if err != nil {
		t.Fatal(err)
	}
	run := func(t *testing.T, log string) (int, string) {
		t.Helper()
		logFile := filepath.Join(t.TempDir(), "go-test.log")
		if err := os.WriteFile(logFile, []byte(log), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("bash", script)
		cmd.Env = append(os.Environ(),
			"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
			EnvSource+"="+src, EnvUpdate+"=", "FAKE_GO_LOG="+logFile)
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		err := cmd.Run()
		var exit *exec.ExitError
		switch {
		case err == nil:
			return 0, out.String()
		case errors.As(err, &exit):
			return exit.ExitCode(), out.String()
		}
		t.Fatalf("running the script: %v", err)
		return 0, ""
	}
	// logFor returns a passing log in which each package ran the named
	// tests (top level), the way `go test -v` prints them.
	logFor := func(tests func(pkg string) []string) string {
		var b strings.Builder
		for _, pkg := range append([]string{"ootle/internal/rustsrc"}, pkgs...) {
			b.WriteString("=== RUN   TestOther\n--- PASS: TestOther (0.00s)\n")
			for _, name := range tests(pkg) {
				b.WriteString("=== RUN   " + name + "\n    --- PASS: " + name + "/sub (0.00s)\n--- PASS: " + name + " (0.01s)\n")
			}
			b.WriteString("PASS\nok  \t" + module + "/" + pkg + "\t0.042s\n")
		}
		return b.String()
	}
	standard := func(pkg string) []string {
		if pkg == "ootle/internal/rustsrc" {
			return []string{"TestUpstreamDriftSources"}
		}
		return []string{"TestUpstreamDrift"}
	}

	if code, out := run(t, logFor(standard)); code != 0 || !strings.Contains(out, "No drift") {
		t.Fatalf("every package ran its drift test: exit %d, want 0:\n%s", code, out)
	}
	for _, missing := range pkgs {
		t.Run(missing, func(t *testing.T) {
			for name, tests := range map[string]func(string) []string{
				"no drift test": func(pkg string) []string {
					if pkg == missing {
						return nil
					}
					return standard(pkg)
				},
				"only another drift test": func(pkg string) []string {
					if pkg == missing {
						return []string{"TestUpstreamDriftSubmitPath"}
					}
					return standard(pkg)
				},
			} {
				code, out := run(t, logFor(tests))
				if code != 2 || !strings.Contains(out, "did not run in: "+missing) {
					t.Errorf("%s: exit %d, want 2 naming %s:\n%s", name, code, missing, out)
				}
			}
		})
	}
}
