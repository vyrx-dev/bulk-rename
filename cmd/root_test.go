package cmd

import (
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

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
