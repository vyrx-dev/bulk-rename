package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"

	"github.com/vyrx-dev/bulk-rename/internal/rename"
)

// splitProcessorArgs takes the processor's command line out of the raw
// arguments.
//
// Flags like sed's -e belong to the processor, but cobra would claim them
// as its own, so everything from the processor's name on is handed over
// untouched. The name itself stays in the remaining arguments as a
// positional, so the run still counts as having something to work on.
func splitProcessorArgs(args []string) (rest, proc []string) {
	for i, arg := range args {
		name, next := "", 0

		switch {
		case arg == "-p" || arg == "--processor":
			if i+1 >= len(args) {
				continue
			}

			name, next = args[i+1], i+2
			rest = append([]string{}, args[:i+1]...)
		case strings.HasPrefix(arg, "--processor="):
			name, next = strings.TrimPrefix(arg, "--processor="), i+1
			rest = append([]string{}, args[:i+1]...)
		default:
			continue
		}

		if name == "" {
			continue
		}

		rest = append(rest, name)

		proc = append([]string{name}, args[next:]...)

		// a "--" right behind the name was only there to shield the
		// processor's flags from our own parsing, the processor never
		// wants to see it
		if len(proc) > 1 && proc[1] == "--" {
			proc = append(proc[:1], proc[2:]...)
		}

		return rest, proc
	}

	return args, nil
}

// runProcessor pipes the names through a command and uses its output as the
// new names. The command gets one name per line on stdin and has to print
// the new names the same way.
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

	stdin, err := child.StdinPipe()
	if err != nil {
		return err
	}

	stdout, err := child.StdoutPipe()
	if err != nil {
		return err
	}

	// the processor's stderr goes to our stderr: it must never be mistaken
	// for a file name
	child.Stderr = os.Stderr

	if err := child.Start(); err != nil {
		return err
	}

	go func() {
		defer stdin.Close()

		for _, f := range files {
			fmt.Fprintln(stdin, f)
		}
	}()

	out, err := io.ReadAll(stdout)
	if err != nil {
		return err
	}

	if err := child.Wait(); err != nil {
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
