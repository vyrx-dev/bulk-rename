package cmd

import (
	"os"
	"path/filepath"
	"testing"
)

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
