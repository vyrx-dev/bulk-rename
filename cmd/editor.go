package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/vyrx-dev/bulk-rename/internal/rename"
)

// runEditor opens an editor with the list of files and uses whatever comes
// back as the new names.
func runEditor(cmd *cobra.Command, files []string) error {
	if len(files) == 0 {
		return errors.New("no files to edit")
	}

	editor, err := editorCommand(cmd)
	if err != nil {
		return err
	}

	workdir, err := os.MkdirTemp("", "bulk-rename-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(workdir)

	listFile := filepath.Join(workdir, "files")

	if err := os.WriteFile(listFile, []byte(strings.Join(files, "\n")+"\n"), 0o600); err != nil {
		return err
	}

	// the editor may come with arguments of its own ("code -w"), so it gets
	// split up before the file name is appended
	parts := append(strings.Fields(editor), listFile)

	editorCmd := exec.Command(parts[0], parts[1:]...)
	editorCmd.Stdin = os.Stdin
	editorCmd.Stdout = os.Stdout
	editorCmd.Stderr = os.Stderr

	if err := editorCmd.Run(); err != nil {
		return fmt.Errorf("editor failed: %w", err)
	}

	edited, err := os.ReadFile(listFile)
	if err != nil {
		return err
	}

	names, err := readLines(bytes.NewReader(edited))
	if err != nil {
		return err
	}

	if len(names) != len(files) {
		return fmt.Errorf("expected %d names, got %d", len(files), len(names))
	}

	moves := make([]rename.Move, 0, len(files))
	for i, name := range names {
		moves = append(moves, rename.Move{From: files[i], To: name})
	}

	return applyMoves(cmd, moves)
}

// editorCommand figures out which editor to use. The flag wins, then
// $EDITOR, then $VISUAL. vi is the last resort so that it works on a bare
// system too.
func editorCommand(cmd *cobra.Command) (string, error) {
	editor, err := cmd.Flags().GetString("editor")
	if err != nil {
		return "", err
	}

	if editor != "" && editor != "$EDITOR" {
		return editor, nil
	}

	for _, env := range []string{"EDITOR", "VISUAL"} {
		if v := os.Getenv(env); v != "" {
			return v, nil
		}
	}

	return "vi", nil
}
