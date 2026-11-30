package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"

	"github.com/vyrx-dev/bulk-rename/internal/rename"
)

// flags of ours that could never belong to a text processor; when they
// trail the processor's command line they are pulled back out
var trailingOwnFlags = map[string]bool{
	"--createdirs": true,
	"--cleandirs":  true,
	"--dry-run":    true,
	"--version":    true,
}

// splitProcessorArgs cuts the processor's command line out of the raw
// arguments.
//
// Flags like sed's -e belong to sed, but cobra would claim them as its own,
// so everything from the processor's name on is passed through untouched.
// The name stays behind as a positional so the run still counts as having
// work to do.
func splitProcessorArgs(args []string) (rest, proc []string) {
	for i, arg := range args {
		name, next := "", 0

		switch {
		case arg == "-p" || arg == "--processor":
			if i+1 >= len(args) {
				continue
			}

			name, next = args[i+1], i+2
		case strings.HasPrefix(arg, "--processor="):
			name, next = strings.TrimPrefix(arg, "--processor="), i+1
		default:
			continue
		}

		if name == "" {
			continue
		}

		// the flag stays in the rest, the name as a positional; whatever
		// follows the name is the processor's own command line
		rest = append(append([]string{}, args[:i+1]...), name)
		proc = append([]string{name}, args[next:]...)

		// a "--" right behind the name was only there to shield the
		// processor's flags from our own parsing, the processor never
		// wants to see it
		if len(proc) > 1 && proc[1] == "--" {
			proc = append(proc[:1], proc[2:]...)
		}

		// "--dry-run" at the end of the line means us, not sed; a silent
		// real run instead of a preview is the one mistake this tool can't
		// afford
		kept := append([]string{}, proc[:1]...)
		for _, arg := range proc[1:] {
			if trailingOwnFlags[arg] {
				rest = append(rest, arg)
				continue
			}

			kept = append(kept, arg)
		}
		proc = kept

		return rest, proc
	}

	return args, nil
}

// runProcessor runs the names through the command and takes its output as
// the new names: one name per line in, one per line out.
func runProcessor(cmd *cobra.Command, files []string, proc []string) error {
	if len(files) == 0 {
		return errors.New("no files to edit")
	}

	if len(proc) == 0 {
		return errors.New("no processor given")
	}

	if _, err := exec.LookPath(proc[0]); err != nil {
		return fmt.Errorf("processor %q not found: %w", proc[0], err)
	}

	child := exec.Command(proc[0], proc[1:]...)

	// one name per line in, the new names one per line out; stderr goes
	// to ours, it must never be mistaken for a name
	child.Stdin = strings.NewReader(strings.Join(files, "\n") + "\n")
	child.Stderr = os.Stderr

	out, err := child.Output()
	if err != nil {
		return err
	}

	names, err := readLines(bytes.NewReader(out))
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
