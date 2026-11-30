package cmd

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/vyrx-dev/bulk-rename/internal/rename"
)

// runPassthrough hands everything to mv(1) and gets out of the way.
func runPassthrough(cmd *cobra.Command) error {
	args := cmd.Flags().Args()

	if len(args) == 0 {
		if cmd.Flags().Changed("processor") {
			return errors.New("no processor given")
		}

		return errors.New("no arguments given")
	}

	m, err := newMover(cmd)
	if err != nil {
		return err
	}

	if m.dryRun {
		return m.mv(args...)
	}

	if m.createDirs {
		if err := prepareDestination(cmd, args); err != nil {
			return err
		}
	}

	if err := runMV(m.mvFlags, args...); err != nil {
		return err
	}

	if m.cleanDirs {
		return cleanup(args)
	}

	return nil
}

// applyMoves asks the planner for a safe order and then executes it.
func applyMoves(cmd *cobra.Command, moves []rename.Move) error {
	// -t makes mv move every operand into a directory - in a bulk run that
	// would move both ends of each pair instead of renaming. -T means
	// plain pair semantics and can stay.
	if cmd.Flags().Changed("target-directory") {
		return errors.New("--target-directory is not supported for bulk renames")
	}

	plan, err := rename.Build(moves, tempName)
	if err != nil {
		return err
	}

	if len(plan.Moves) == 0 {
		return nil
	}

	m, err := newMover(cmd)
	if err != nil {
		return err
	}

	for i, step := range plan.Moves {
		if err := m.move(step.From, step.To); err != nil {
			// parks run first, so if the run stops here some files are
			// sitting under temporary names - say so, a hidden file is the
			// kind of thing nobody looks for
			if i > 0 && plan.Parks > 0 {
				fmt.Fprintln(os.Stderr, "bulk-rename: the run stopped early, files parked for it stay under .bulk-rename-tmp-* names")
			}

			return err
		}
	}

	// prune only after the whole plan ran: a directory that's empty halfway
	// through may still be the target of a later move
	if m.cleanDirs && !m.dryRun {
		for _, mv := range moves {
			if err := pruneEmptyDirs(mv.From, mv.To); err != nil {
				return err
			}
		}
	}

	return nil
}

// mover executes the individual moves of a plan.
type mover struct {
	mvFlags    []string
	dryRun     bool
	createDirs bool
	cleanDirs  bool
}

// newMover reads the move options for this run.
func newMover(cmd *cobra.Command) (*mover, error) {
	dryRun, err := cmd.Flags().GetBool("dry-run")
	if err != nil {
		return nil, err
	}

	createDirs, err := cmd.Flags().GetBool("createdirs")
	if err != nil {
		return nil, err
	}

	cleanDirs, err := cmd.Flags().GetBool("cleandirs")
	if err != nil {
		return nil, err
	}

	return &mover{
		mvFlags:    mvFlagArgs(cmd),
		dryRun:     dryRun,
		createDirs: createDirs,
		cleanDirs:  cleanDirs,
	}, nil
}

// mv makes one call to mv, or, in a dry run, prints the call instead.
func (m *mover) mv(args ...string) error {
	if m.dryRun {
		full := make([]string, 0, len(m.mvFlags)+len(args)+2)
		full = append(full, "mv")
		full = append(full, m.mvFlags...)
		full = append(full, "--")
		full = append(full, args...)

		fmt.Println(strings.Join(full, " "))
		return nil
	}

	return runMV(m.mvFlags, args...)
}

// move moves src to dest, creating missing directories on the way.
func (m *mover) move(src, dest string) error {
	if src == dest {
		return nil
	}

	if m.createDirs && !m.dryRun {
		if err := createParentDirs(dest); err != nil {
			return err
		}
	}

	return m.mv(src, dest)
}

// mvFlagArgs collects the flags to forward to mv, rebuilt from the parsed
// command rather than filtered out of os.Args - "-e=vim" is one argument, a
// string filter would miss it.
func mvFlagArgs(cmd *cobra.Command) []string {
	args := []string{}

	cmd.Flags().Visit(func(f *pflag.Flag) {
		if ownFlags[f.Name] {
			return
		}

		// pass --backup and --update on without a value: the placeholder is
		// ours, mv would take it for the real thing
		if f.NoOptDefVal != "" && f.Value.String() == f.NoOptDefVal {
			args = append(args, "--"+f.Name)
			return
		}

		// mv rejects "--force=true", so bools go without a value; one that
		// was explicitly turned off is mv's default anyway, don't forward it
		if f.Value.Type() == "bool" {
			if f.Value.String() == "true" {
				args = append(args, "--"+f.Name)
			}
			return
		}

		args = append(args, "--"+f.Name+"="+f.Value.String())
	})

	return args
}

// runMV calls the real mv(1). A failure comes back untouched as
// *exec.ExitError, so Execute can exit with mv's status.
func runMV(flags []string, args ...string) error {
	bin, err := mvBinary()
	if err != nil {
		return err
	}

	// "--" keeps names that start with a dash from being read as options
	argv := make([]string, 0, len(flags)+len(args)+1)
	argv = append(argv, flags...)
	argv = append(argv, "--")
	argv = append(argv, args...)

	cmd := exec.Command(bin, argv...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	return cmd.Run()
}

// mvBinary returns the mv binary to use: $BULK_RENAME_MV when set,
// otherwise the mv found in the PATH.
func mvBinary() (string, error) {
	if custom, ok := os.LookupEnv("BULK_RENAME_MV"); ok {
		return custom, nil
	}

	return exec.LookPath("mv")
}

// tempName makes up a parking name next to original.
//
// The file is created and removed again just to hold the name while the
// plan is built. It has to stay in the same directory, otherwise the later
// rename could cross filesystems and become a copy.
func tempName(original string) string {
	dir := filepath.Dir(original)

	f, err := os.CreateTemp(dir, ".bulk-rename-tmp-*")
	if err != nil {
		return filepath.Join(dir, ".bulk-rename-tmp-"+filepath.Base(original))
	}

	name := f.Name()
	f.Close()
	os.Remove(name)

	return name
}

// prepareDestination creates the directory the destination needs; with -t
// the destination is the flag value, otherwise the last argument.
func prepareDestination(cmd *cobra.Command, args []string) error {
	if dir, err := cmd.Flags().GetString("target-directory"); err == nil && dir != "" {
		return os.MkdirAll(dir, 0o755)
	}

	if len(args) < 2 {
		return nil
	}

	return createParentDirs(args[len(args)-1])
}

// cleanup removes the directories that became empty after the move.
func cleanup(args []string) error {
	if len(args) < 2 {
		return nil
	}

	dest := args[len(args)-1]

	// every source may leave an empty directory behind
	for _, src := range args[:len(args)-1] {
		if err := pruneEmptyDirs(src, dest); err != nil {
			return err
		}
	}

	return nil
}

// createParentDirs creates the directory that will hold dest.
func createParentDirs(dest string) error {
	dir := filepath.Dir(dest)

	if dir == "." || dir == "" {
		return nil
	}

	return os.MkdirAll(dir, 0o755)
}

// pruneEmptyDirs removes the directories that became empty because their
// last file was moved away. It never walks above the working directory, so
// nothing outside the tree the user is working in can disappear.
func pruneEmptyDirs(src, dest string) error {
	wd, err := os.Getwd()
	if err != nil {
		return err
	}

	destAbs, err := filepath.Abs(dest)
	if err != nil {
		return err
	}

	for dir := filepath.Dir(src); dir != "." && dir != string(filepath.Separator); dir = filepath.Dir(dir) {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return err
		}

		// only directories below the working directory
		if !strings.HasPrefix(abs, wd+string(filepath.Separator)) {
			return nil
		}

		// never the directory that holds the destination now
		if strings.HasPrefix(destAbs, abs+string(filepath.Separator)) {
			return nil
		}

		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) > 0 {
			return nil
		}

		if err := os.Remove(dir); err != nil {
			return nil
		}
	}

	return nil
}
