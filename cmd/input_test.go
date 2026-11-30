package cmd

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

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
