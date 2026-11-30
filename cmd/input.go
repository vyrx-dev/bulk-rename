package cmd

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/vyrx-dev/bulk-rename/internal/rename"
)

// collectFiles returns the files that should be renamed. Either they come
// from stdin or, if there is no pipe, from the current directory.
func collectFiles(cmd *cobra.Command) ([]string, error) {
	if isPiped(os.Stdin) {
		null, err := cmd.Flags().GetBool("null")
		if err != nil {
			return nil, err
		}

		if null {
			return readNull(os.Stdin)
		}

		return readLines(os.Stdin)
	}

	return listDir(".")
}

// readLines reads one name per line.
//
// The names are taken exactly as they are. Splitting them on whitespace
// would break every file that has a space in its name.
func readLines(r io.Reader) ([]string, error) {
	lines := []string{}

	scanner := bufio.NewScanner(r)

	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if line == "" {
			continue
		}

		lines = append(lines, line)
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}

	return lines, nil
}

// readNull reads NUL-separated names, the format find -print0 produces.
//
// Nothing but the separator itself is ever interpreted, so every name is
// taken exactly as written.
func readNull(r io.Reader) ([]string, error) {
	names := []string{}

	br := bufio.NewReader(r)

	for {
		name, err := br.ReadString(0)
		if name = strings.TrimSuffix(name, "\x00"); name != "" {
			names = append(names, name)
		}

		if err != nil {
			if errors.Is(err, io.EOF) {
				return names, nil
			}

			return nil, err
		}
	}
}

// listDir lists a directory, dotfiles included.
func listDir(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}

	return names, nil
}

// runStdin reads rename pairs from stdin: "src<TAB>dest" per line, or, with
// --null, NUL-separated names in src,dest order.
//
// Lines we cannot make sense of are skipped with a warning instead of
// aborting the whole run, one bad line should not throw away the other 900
// renames.
func runStdin(cmd *cobra.Command) error {
	null, err := cmd.Flags().GetBool("null")
	if err != nil {
		return err
	}

	if null {
		return pairsFromNull(cmd)
	}

	lines, err := readLines(os.Stdin)
	if err != nil {
		return err
	}

	moves := make([]rename.Move, 0, len(lines))

	for _, line := range lines {
		src, dest, ok := parsePair(line)
		if !ok {
			fmt.Fprintf(os.Stderr, "bulk-rename: skipping %q: not a src<TAB>dest pair\n", line)
			continue
		}

		moves = append(moves, rename.Move{From: src, To: dest})
	}

	return applyMoves(cmd, moves)
}

// pairsFromNull reads NUL-separated names, alternating source and
// destination.
func pairsFromNull(cmd *cobra.Command) error {
	names, err := readNull(os.Stdin)
	if err != nil {
		return err
	}

	if len(names)%2 != 0 {
		return fmt.Errorf("NUL-separated input needs pairs, got %d names", len(names))
	}

	moves := make([]rename.Move, 0, len(names)/2)

	for i := 0; i < len(names); i += 2 {
		moves = append(moves, rename.Move{From: names[i], To: names[i+1]})
	}

	return applyMoves(cmd, moves)
}

// parsePair splits a line into source and destination.
//
// The separator is a single tab. Guessing anything beyond that would
// silently split names that happen to contain the guessed separator, so a
// line without a proper pair is reported instead.
func parsePair(line string) (src, dest string, ok bool) {
	src, dest, found := strings.Cut(line, "\t")
	if !found || src == "" || dest == "" {
		return "", "", false
	}

	return src, dest, true
}
