package cmd

import (
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// run executes the command with the given arguments, the way main() would.
func run(t *testing.T, args ...string) error {
	t.Helper()

	if args == nil {
		args = []string{}
	}

	rest, proc := splitProcessorArgs(args)

	cmd := newRootCmd(proc)
	cmd.SetArgs(rest)

	return cmd.Execute()
}

// pipedStdin replaces os.Stdin with a pipe holding content, the way a pipe
// on the command line would.
func pipedStdin(t *testing.T, content string) {
	t.Helper()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}

	if _, err := w.WriteString(content); err != nil {
		t.Fatal(err)
	}
	w.Close()

	old := os.Stdin
	os.Stdin = r
	t.Cleanup(func() {
		os.Stdin = old
		r.Close()
	})
}

// devNullStdin replaces os.Stdin with /dev/null, the way a terminal-less
// run without a pipe behaves.
func devNullStdin(t *testing.T) {
	t.Helper()

	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}

	old := os.Stdin
	os.Stdin = f
	t.Cleanup(func() {
		os.Stdin = old
		f.Close()
	})
}

// chdir switches into dir for the duration of the test.
func chdir(t *testing.T, dir string) {
	t.Helper()

	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { os.Chdir(old) })
}

// fakeMV installs a stand-in for mv that records every invocation in a log
// instead of moving anything. It returns the log's path.
func fakeMV(t *testing.T) string {
	t.Helper()

	log := filepath.Join(t.TempDir(), "moves.log")
	script := filepath.Join(t.TempDir(), "fake-mv")

	content := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$MOVES_LOG\"\n"
	if err := os.WriteFile(script, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("BULK_RENAME_MV", script)
	t.Setenv("MOVES_LOG", log)

	return log
}

// readLog splits the fake mv's log into one field slice per invocation.
func readLog(t *testing.T, log string) [][]string {
	t.Helper()

	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("reading the mv log: %v", err)
	}

	text := strings.TrimSpace(string(data))
	if text == "" {
		return nil
	}

	lines := strings.Split(text, "\n")
	calls := make([][]string, len(lines))
	for i, line := range lines {
		calls[i] = strings.Fields(line)
	}

	return calls
}

func TestReadLines(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  []string
	}{
		{"one name per line", "a\nb\n", []string{"a", "b"}},
		{"no trailing newline", "a\nb", []string{"a", "b"}},
		{"empty lines are skipped", "a\n\nb\n", []string{"a", "b"}},
		{"names keep their spaces", "a b c\n", []string{"a b c"}},
		{"carriage returns are trimmed", "a\r\nb\r\n", []string{"a", "b"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := readLines(strings.NewReader(tt.input))
			if err != nil {
				t.Fatalf("readLines() returned an unexpected error: %v", err)
			}

			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("readLines() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestReadNull(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  []string
	}{
		{"find -print0 style", "a\x00b\x00", []string{"a", "b"}},
		{"no trailing separator", "a\x00b", []string{"a", "b"}},
		{"empty names are skipped", "a\x00\x00b\x00", []string{"a", "b"}},
		{"names keep their spaces and tabs", "a b\x00c\td\x00", []string{"a b", "c\td"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := readNull(strings.NewReader(tt.input))
			if err != nil {
				t.Fatalf("readNull() returned an unexpected error: %v", err)
			}

			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("readNull() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestParsePair(t *testing.T) {
	tests := []struct {
		name string
		line string
		src  string
		dest string
		ok   bool
	}{
		{"a tab splits the pair", "a.txt\tb.txt", "a.txt", "b.txt", true},
		{"names keep their spaces", "a b\tc d", "a b", "c d", true},
		{"only the first tab splits", "a\tb\tc", "a", "b\tc", true},
		{"a missing tab is not a pair", "a b", "", "", false},
		{"an empty source is not a pair", "\tb", "", "", false},
		{"an empty destination is not a pair", "a\t", "", "", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src, dest, ok := parsePair(tt.line)
			if src != tt.src || dest != tt.dest || ok != tt.ok {
				t.Errorf("parsePair(%q) = (%q, %q, %v), want (%q, %q, %v)",
					tt.line, src, dest, ok, tt.src, tt.dest, tt.ok)
			}
		})
	}
}

func TestMVFlagArgs(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want []string
	}{
		{"bool flags go without a value", []string{"-f"}, []string{"--force"}},
		{"string flags keep their value", []string{"-S", ".bak"}, []string{"--suffix=.bak"}},
		{"own flags are never forwarded", []string{"-e", "vim", "-0", "--createdirs", "--cleandirs"}, []string{}},
		{"optional flags pass bare when unset", []string{"-u"}, []string{"--update"}},
		{"optional flags pass their value", []string{"--update=none"}, []string{"--update=none"}},
		{"multiple flags keep a stable order", []string{"-f", "-S", ".bak"}, []string{"--force", "--suffix=.bak"}},
		{"bool flags turned off are not forwarded", []string{"--interactive=false"}, []string{}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := newRootCmd(nil)
			if err := cmd.Flags().Parse(tt.args); err != nil {
				t.Fatalf("parsing the arguments: %v", err)
			}

			got := mvFlagArgs(cmd)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("mvFlagArgs() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestResolveMode(t *testing.T) {
	tests := []struct {
		name  string
		piped bool
		args  []string
		want  mode
	}{
		{"a pipe reads pairs", true, nil, modeStdin},
		{"a pipe with the editor flag", true, []string{"-e"}, modeEditor},
		{"a pipe with the processor flag", true, []string{"-p"}, modeProcessor},
		{"no arguments opens the editor", false, nil, modeEditor},
		{"the processor with arguments", false, []string{"-p", "sed", "s/a/b/"}, modeProcessor},
		{"plain arguments behave like mv", false, []string{"a", "b"}, modePassthrough},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.piped {
				pipedStdin(t, "")
			} else {
				devNullStdin(t)
			}

			cmd := newRootCmd(nil)
			if err := cmd.Flags().Parse(tt.args); err != nil {
				t.Fatalf("parsing the arguments: %v", err)
			}

			if got := resolveMode(cmd); got != tt.want {
				t.Errorf("resolveMode() = %d, want %d", got, tt.want)
			}
		})
	}
}

// capturedStderr collects everything written to os.Stderr during the test.
// The returned function drains and returns it.
func capturedStderr(t *testing.T) func() string {
	t.Helper()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}

	old := os.Stderr
	os.Stderr = w
	t.Cleanup(func() { os.Stderr = old })

	return func() string {
		w.Close()

		data, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}

		return string(data)
	}
}

func TestStdinPairsAreApplied(t *testing.T) {
	dir := t.TempDir()
	chdir(t, dir)

	write := func(name, content string) {
		if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("s1", "A")
	write("s2", "B")

	pipedStdin(t, "s1\ts2\ns2\ts1\n")

	if err := run(t); err != nil {
		t.Fatalf("run failed: %v", err)
	}

	// the contents must have been swapped, not lost
	for name, want := range map[string]string{"s1": "B", "s2": "A"} {
		got, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("reading %s: %v", name, err)
		}

		if string(got) != want {
			t.Errorf("%s holds %q, want %q", name, got, want)
		}
	}
}

func TestStdinNullPairsAreApplied(t *testing.T) {
	dir := t.TempDir()
	chdir(t, dir)

	if err := os.WriteFile("a.txt", []byte("A"), 0o644); err != nil {
		t.Fatal(err)
	}

	pipedStdin(t, "a.txt\x00renamed.txt\x00")

	if err := run(t, "-0"); err != nil {
		t.Fatalf("run failed: %v", err)
	}

	if _, err := os.Stat("renamed.txt"); err != nil {
		t.Errorf("renamed.txt: %v", err)
	}
}

func TestStdinNullNeedsPairs(t *testing.T) {
	pipedStdin(t, "a\x00b\x00c\x00")

	err := run(t, "-0")
	if err == nil || !strings.Contains(err.Error(), "needs pairs") {
		t.Errorf("run() = %v, want an error about unpaired names", err)
	}
}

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

func TestStdinSkipsBadLines(t *testing.T) {
	dir := t.TempDir()
	chdir(t, dir)

	if err := os.WriteFile("ok", []byte("A"), 0o644); err != nil {
		t.Fatal(err)
	}

	// "not a pair" carries no tab and must be skipped, not abort the run
	pipedStdin(t, "not a pair\nok\trenamed\n")

	if err := run(t); err != nil {
		t.Fatalf("run failed: %v", err)
	}

	if _, err := os.Stat("renamed"); err != nil {
		t.Errorf("renamed: %v", err)
	}
}

func TestMvRunsInSafeOrder(t *testing.T) {
	log := fakeMV(t)

	pipedStdin(t, "s1\ts2\ns2\ts1\n")

	if err := run(t); err != nil {
		t.Fatalf("run failed: %v", err)
	}

	calls := readLog(t, log)

	// a swap parks both files under a temporary name first, then does the
	// real renames
	if len(calls) != 4 {
		t.Fatalf("mv was called %d times, want 4: %v", len(calls), calls)
	}

	for i, call := range calls {
		// "--" first, so dash-leading names stay operands, then exactly a
		// source and a destination
		if len(call) != 3 || call[0] != "--" {
			t.Errorf("call %d is %q, want -- before a source and a destination", i, call)
		}
	}

	if calls[0][1] != "s1" || calls[1][1] != "s2" {
		t.Errorf("the parked files are %q and %q, want s1 and s2", calls[0], calls[1])
	}

	for _, call := range calls[:2] {
		if !strings.HasPrefix(filepath.Base(call[2]), ".bulk-rename-tmp-") {
			t.Errorf("the file was parked as %q, want a temporary name", call[2])
		}
	}

	if got, want := calls[2], []string{"--", calls[0][2], "s2"}; !reflect.DeepEqual(got, want) {
		t.Errorf("call 2 is %q, want %q", got, want)
	}

	if got, want := calls[3], []string{"--", calls[1][2], "s1"}; !reflect.DeepEqual(got, want) {
		t.Errorf("call 3 is %q, want %q", got, want)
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

func TestEditorMode(t *testing.T) {
	dir := t.TempDir()
	chdir(t, dir)

	for _, name := range []string{"e1", "e2"} {
		if err := os.WriteFile(name, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// an "editor" that prefixes every line of the file it is given
	editor := filepath.Join(t.TempDir(), "fake-editor")
	script := "#!/bin/sh\nsed -i 's/^/new-/' \"$1\"\n"
	if err := os.WriteFile(editor, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("EDITOR", editor)

	pipedStdin(t, "e1\ne2\n")

	if err := run(t, "-e"); err != nil {
		t.Fatalf("run failed: %v", err)
	}

	for _, name := range []string{"new-e1", "new-e2"} {
		if _, err := os.Stat(name); err != nil {
			t.Errorf("%s: %v", name, err)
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

// capturedStdout collects everything written to os.Stdout during the test.
// The returned function drains and returns it.
func capturedStdout(t *testing.T) func() string {
	t.Helper()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}

	old := os.Stdout
	os.Stdout = w
	t.Cleanup(func() { os.Stdout = old })

	return func() string {
		w.Close()

		data, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}

		return string(data)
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

	// the whole plan, every move the run would have made
	if len(lines) != 4 {
		t.Fatalf("the dry run printed %d lines, want 4: %q", len(lines), lines)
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

func TestSplitProcessorArgs(t *testing.T) {
	tests := []struct {
		name string
		args []string
		rest []string
		proc []string
	}{
		{
			name: "no processor",
			args: []string{"-e", "vim", "a", "b"},
			rest: []string{"-e", "vim", "a", "b"},
			proc: nil,
		},
		{
			name: "the processor's flags stay its own",
			args: []string{"-p", "sed", "-e", "s/a/b/"},
			rest: []string{"-p", "sed"},
			proc: []string{"sed", "-e", "s/a/b/"},
		},
		{
			name: "long flag",
			args: []string{"--processor", "tr", "a-z", "A-Z"},
			rest: []string{"--processor", "tr"},
			proc: []string{"tr", "a-z", "A-Z"},
		},
		{
			name: "inline value",
			args: []string{"--processor=sed", "-n", "p"},
			rest: []string{"--processor=sed", "sed"},
			proc: []string{"sed", "-n", "p"},
		},
		{
			name: "a shielding -- behind the name is dropped",
			args: []string{"-p", "sed", "--", "-e", "s/a/b/"},
			rest: []string{"-p", "sed"},
			proc: []string{"sed", "-e", "s/a/b/"},
		},
		{
			name: "flags of ours before the processor stay",
			args: []string{"-f", "-p", "sed", "s/a/b/"},
			rest: []string{"-f", "-p", "sed"},
			proc: []string{"sed", "s/a/b/"},
		},
		{
			name: "a trailing -p alone",
			args: []string{"-f", "-p"},
			rest: []string{"-f", "-p"},
			proc: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rest, proc := splitProcessorArgs(tt.args)

			if !reflect.DeepEqual(rest, tt.rest) {
				t.Errorf("rest = %q, want %q", rest, tt.rest)
			}

			if !reflect.DeepEqual(proc, tt.proc) {
				t.Errorf("proc = %q, want %q", proc, tt.proc)
			}
		})
	}
}

func TestProcessorGetsItsOwnFlags(t *testing.T) {
	dir := t.TempDir()
	chdir(t, dir)

	if err := os.WriteFile("old.txt", []byte("A"), 0o644); err != nil {
		t.Fatal(err)
	}

	pipedStdin(t, "old.txt\n")

	// sed's -e must reach sed, not be claimed as our editor flag
	if err := run(t, "-p", "sed", "-e", "s/^/new-/"); err != nil {
		t.Fatalf("run failed: %v", err)
	}

	if _, err := os.Stat("new-old.txt"); err != nil {
		t.Errorf("new-old.txt: %v", err)
	}
}
