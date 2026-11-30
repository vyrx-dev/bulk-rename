package cmd

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestTargetDirectoryIsRejectedInBulkMode(t *testing.T) {
	dir := t.TempDir()
	chdir(t, dir)

	if err := os.WriteFile("a.txt", []byte("A"), 0o644); err != nil {
		t.Fatal(err)
	}

	pipedStdin(t, "a.txt\tb.txt\n")

	err := run(t, "-t", "destdir")
	if err == nil || !strings.Contains(err.Error(), "not supported") {
		t.Errorf("run() = %v, want an error that -t is not supported", err)
	}

	if _, err := os.Stat("destdir"); !os.IsNotExist(err) {
		t.Error("a rejected bulk run must not move anything")
	}
}
func TestMvRunsInSafeOrder(t *testing.T) {
	log := fakeMV(t)

	pipedStdin(t, "s1\ts2\ns2\ts1\n")

	if err := run(t); err != nil {
		t.Fatalf("run failed: %v", err)
	}

	calls := readLog(t, log)

	// a swap parks one file first, then the renames cascade
	if len(calls) != 3 {
		t.Fatalf("mv was called %d times, want 3: %v", len(calls), calls)
	}

	for i, call := range calls {
		// "--" first, so dash-leading names stay operands, then exactly a
		// source and a destination
		if len(call) != 3 || call[0] != "--" {
			t.Errorf("call %d is %q, want -- before a source and a destination", i, call)
		}
	}

	if calls[0][1] != "s1" {
		t.Errorf("call 0 is %q, want s1 parked first", calls[0])
	}

	if !strings.HasPrefix(filepath.Base(calls[0][2]), ".bulk-rename-tmp-") {
		t.Errorf("the file was parked as %q, want a temporary name", calls[0][2])
	}

	if got, want := calls[1], []string{"--", "s2", "s1"}; !reflect.DeepEqual(got, want) {
		t.Errorf("call 1 is %q, want %q", got, want)
	}

	if got, want := calls[2], []string{"--", calls[0][2], "s2"}; !reflect.DeepEqual(got, want) {
		t.Errorf("call 2 is %q, want %q", got, want)
	}
}
func TestMvFlagsAreForwarded(t *testing.T) {
	log := fakeMV(t)

	pipedStdin(t, "s1\ts2\n")

	// -v belongs to mv, --createdirs is ours
	if err := run(t, "-v", "--createdirs"); err != nil {
		t.Fatalf("run failed: %v", err)
	}

	for i, call := range readLog(t, log) {
		// -v belongs to mv and lands before the "--", --createdirs is ours
		// and never reaches mv
		if len(call) != 4 || call[0] != "--verbose" || call[1] != "--" {
			t.Errorf("call %d is %q, want --verbose -- before the move", i, call)
		}
	}
}
func TestCleanDirsWaitsForTheWholePlan(t *testing.T) {
	dir := t.TempDir()
	chdir(t, dir)

	if err := os.MkdirAll("d", 0o755); err != nil {
		t.Fatal(err)
	}

	os.WriteFile("d/f", []byte("F"), 0o644)
	os.WriteFile("a", []byte("A"), 0o644)

	// the first move empties d, the second one still needs it
	pipedStdin(t, "d/f\tx\na\td/y\n")

	if err := run(t, "--cleandirs"); err != nil {
		t.Fatalf("run failed: %v", err)
	}

	if _, err := os.Stat("d/y"); err != nil {
		t.Errorf("d/y: %v", err)
	}

	if _, err := os.Stat("d"); err != nil {
		t.Errorf("d must survive the batch, it received a file: %v", err)
	}
}
func TestCleanDirsPrunesEmptyDirs(t *testing.T) {
	dir := t.TempDir()
	chdir(t, dir)

	if err := os.MkdirAll("d", 0o755); err != nil {
		t.Fatal(err)
	}

	os.WriteFile("d/f", []byte("F"), 0o644)

	pipedStdin(t, "d/f\tx\n")

	if err := run(t, "--cleandirs"); err != nil {
		t.Fatalf("run failed: %v", err)
	}

	if _, err := os.Stat("x"); err != nil {
		t.Errorf("x: %v", err)
	}

	if _, err := os.Stat("d"); !os.IsNotExist(err) {
		t.Errorf("d should have been pruned: %v", err)
	}
}
func TestPassthroughCleansAllSources(t *testing.T) {
	dir := t.TempDir()
	chdir(t, dir)
	devNullStdin(t)

	for _, d := range []string{"d1", "d2", "out"} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	os.WriteFile("d1/f", []byte("A"), 0o644)
	os.WriteFile("d2/g", []byte("B"), 0o644)

	if err := run(t, "--cleandirs", "d1/f", "d2/g", "out"); err != nil {
		t.Fatalf("run failed: %v", err)
	}

	for _, name := range []string{"out/f", "out/g"} {
		if _, err := os.Stat(name); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}

	for _, name := range []string{"d1", "d2"} {
		if _, err := os.Stat(name); !os.IsNotExist(err) {
			t.Errorf("%s should have been pruned: %v", name, err)
		}
	}
}
func TestAbortedPlanNotesParkedFiles(t *testing.T) {
	dir := t.TempDir()
	chdir(t, dir)

	for name, content := range map[string]string{"s1": "A", "s2": "B", "b": "C"} {
		if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	stderr := capturedStderr(t)

	// the swap parks both files, the move into the missing directory then
	// fails and leaves them parked
	pipedStdin(t, "s1\ts2\ns2\ts1\nb\tmissing/z\n")

	if err := run(t); err == nil {
		t.Fatal("run() = nil, want the failing move to surface")
	}

	if out := stderr(); !strings.Contains(out, "parked") {
		t.Errorf("stderr = %q, want a note about parked files", out)
	}
}
func TestDryRun(t *testing.T) {
	dir := t.TempDir()
	chdir(t, dir)

	os.WriteFile("s1", []byte("A"), 0o644)
	os.WriteFile("s2", []byte("B"), 0o644)

	stdout := capturedStdout(t)

	pipedStdin(t, "s1\ts2\ns2\ts1\n")

	if err := run(t, "--dry-run"); err != nil {
		t.Fatalf("run failed: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(stdout()), "\n")

	// the whole plan: one parking move plus the two real renames
	if len(lines) != 3 {
		t.Fatalf("the dry run printed %d lines, want 3: %q", len(lines), lines)
	}

	for _, line := range lines {
		if !strings.HasPrefix(line, "mv -- ") {
			t.Errorf("line %q does not look like an mv call", line)
		}
	}

	// and nothing actually moved
	for name, want := range map[string]string{"s1": "A", "s2": "B"} {
		got, err := os.ReadFile(name)
		if err != nil || string(got) != want {
			t.Errorf("%s was changed by a dry run", name)
		}
	}
}

func TestBulkCreateDirs(t *testing.T) {
	dir := t.TempDir()
	chdir(t, dir)

	if err := os.WriteFile("a.txt", []byte("A"), 0o644); err != nil {
		t.Fatal(err)
	}

	pipedStdin(t, "a.txt\tmissing/deep/b.txt\n")

	if err := run(t, "--createdirs"); err != nil {
		t.Fatalf("run failed: %v", err)
	}

	if _, err := os.Stat("missing/deep/b.txt"); err != nil {
		t.Errorf("missing/deep/b.txt: %v", err)
	}
}

func TestDryRunHasNoSideEffects(t *testing.T) {
	dir := t.TempDir()
	chdir(t, dir)

	if err := os.MkdirAll("d", 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile("d/f", []byte("F"), 0o644); err != nil {
		t.Fatal(err)
	}

	stdout := capturedStdout(t)

	pipedStdin(t, "d/f\tmissing/x\n")

	if err := run(t, "--dry-run", "--createdirs", "--cleandirs"); err != nil {
		t.Fatalf("run failed: %v", err)
	}

	if !strings.Contains(stdout(), "mv -- d/f missing/x") {
		t.Errorf("no mv line printed")
	}

	// nothing created and nothing pruned
	if _, err := os.Stat("missing"); !os.IsNotExist(err) {
		t.Error("a dry run created a directory")
	}

	if _, err := os.Stat("d/f"); err != nil {
		t.Error("a dry run moved a file")
	}
}
