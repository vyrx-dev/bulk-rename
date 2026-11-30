package cmd

import (
	"os"
	"reflect"
	"testing"
)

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
