/*
bulk-rename is a wrapper around mv(1) that adds bulk operations.

The whole idea is simple: bulk-rename never moves a file itself. Every move
ends up as a call to the real mv(1). All bulk-rename adds is the ability to
collect many renames at once - from stdin, from an editor or from an external
command - and the logic that makes sure they are executed in an order where
nothing gets lost.

There are four modes:

	passthrough  behave exactly like mv(1)         bulk-rename old new
	stdin        read "src<TAB>dest" pairs         fzf -m | bulk-rename
	editor       rename interactively in $EDITOR   ls | bulk-rename -e
	processor    rename through a command          ls | bulk-rename -p sed 's/a/b/'
*/
package cmd

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// set at build time via -ldflags "-X .../cmd.version=<version>"
var version = "dev"

// the flags bulk-rename handles itself, everything else goes to mv
var ownFlags = map[string]bool{
	"editor":     true,
	"processor":  true,
	"null":       true,
	"createdirs": true,
	"cleandirs":  true,
	"dry-run":    true,
	"version":    true,
}

type mode int

const (
	modePassthrough mode = iota
	modeStdin
	modeEditor
	modeProcessor
)

func newRootCmd(processor []string) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "bulk-rename [flags] [source ...] [destination]",
		Short: "Wrapper for mv which allows bulk operations",
		Long: `bulk-rename is a wrapper around mv(1) that adds bulk operations.

Everything bulk-rename does ends up as a call to mv(1), so all mv flags are
supported. bulk-rename additionally understands:

  -e, --editor     rename the files interactively in $EDITOR
  -p, --processor  rename the files through an external command
      --createdirs create missing directories on the fly
      --cleandirs  remove directories that became empty after the move
      --dry-run    print the moves instead of running them

Examples:

  bulk-rename oldfile newfile
  <src dest pairs from another tool> | bulk-rename
  fzf -m | bulk-rename -e
  ls | bulk-rename -p sed 's/old/new/'`,
		SilenceUsage: true,
		// Execute() prints the error itself, otherwise cobra would print it a
		// second time.
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if show, err := cmd.Flags().GetBool("version"); err == nil && show {
				fmt.Printf("bulk-rename %s\n", version)
				return nil
			}

			switch resolveMode(cmd) {
			case modeStdin:
				return runStdin(cmd)
			case modeEditor:
				files, err := collectFiles(cmd)
				if err != nil {
					return err
				}

				return runEditor(cmd, files)
			case modeProcessor:
				files, err := collectFiles(cmd)
				if err != nil {
					return err
				}

				return runProcessor(cmd, files, processor)
			default:
				return runPassthrough(cmd)
			}
		},
	}

	flags := cmd.Flags()

	// mv flags. We declare them so that cobra can parse them, then hand
	// them back to the real mv.
	flags.StringP("backup", "b", "", "make a backup of each existing destination file")
	flags.StringP("update", "u", "", "control which existing files are updated")
	flags.Bool("debug", false, "explain how a file is copied.  Implies -v")
	flags.BoolP("force", "f", false, "do not prompt before overwriting")
	flags.BoolP("interactive", "i", false, "prompt before overwrite")
	flags.BoolP("no-clobber", "n", false, "do not overwrite an existing file")
	flags.Bool("no-copy", false, "do not copy if renaming fails")
	flags.Bool("strip-trailing-slashes", false, "remove any trailing slashes from each SOURCE argument")
	flags.StringP("suffix", "S", "", "override the usual backup suffix")
	flags.StringP("target-directory", "t", "", "move all SOURCE arguments into DIRECTORY")
	flags.BoolP("no-target-directory", "T", false, "treat DEST as a normal file")
	flags.BoolP("verbose", "v", false, "explain what is being done")
	flags.BoolP("context", "Z", false, "set SELinux security context of destination file to default type")
	flags.Bool("version", false, "output version information and exit")

	// bulk-rename flags
	flags.StringP("editor", "e", "", "use editor, default: $EDITOR")
	flags.BoolP("processor", "p", false, "use processor")
	flags.BoolP("null", "0", false, "read NUL-separated names from stdin (as from find -print0)")
	flags.Bool("createdirs", false, "create missing directories")
	flags.Bool("cleandirs", false, "cleanup directories that became empty in the process")
	flags.Bool("dry-run", false, "print the moves instead of running them")

	// These three take their value only optionally, "mv --backup" and
	// "mv --backup=numbered" are both valid. pflag can do that as soon as
	// the flag knows what to use when nothing was given.
	setOptionalValue(flags, "backup", "$VERSION_CONTROL")
	setOptionalValue(flags, "update", "older")
	setOptionalValue(flags, "editor", "$EDITOR")

	return cmd
}

func setOptionalValue(flags *pflag.FlagSet, name, value string) {
	if f := flags.Lookup(name); f != nil {
		f.NoOptDefVal = value
	}
}

// Execute runs the command and picks the exit status.
func Execute() {
	// a processor may carry flags of its own, sed's -e for example, and
	// those must not be parsed as ours. Everything from the processor's
	// name on is taken out of the raw arguments before cobra sees them.
	rest, proc := splitProcessorArgs(os.Args[1:])

	cmd := newRootCmd(proc)
	cmd.SetArgs(rest)

	if err := cmd.Execute(); err != nil {
		// if mv(1) failed, bulk-rename failed with the same status. A mv
		// that was killed by a signal has no status of its own, so it is
		// reported the way a shell would.
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
				os.Exit(128 + int(status.Signal()))
			}

			os.Exit(exit.ExitCode())
		}

		fmt.Fprintln(os.Stderr, "bulk-rename:", err)
		os.Exit(1)
	}
}

// resolveMode picks the mode. The order of the cases matters.
//
//   - stdin is a pipe, so somebody wants to give us a list of files
//   - without any arguments we fall back to the editor over the current dir
//   - everything else is just a mv
func resolveMode(cmd *cobra.Command) mode {
	flags := cmd.Flags()

	piped := isPiped(os.Stdin)
	hasArgs := len(flags.Args()) > 0

	switch {
	case piped && flags.Changed("editor"):
		return modeEditor
	case piped && flags.Changed("processor"):
		return modeProcessor
	case piped:
		return modeStdin
	case !hasArgs && !flags.Changed("processor"):
		return modeEditor
	case flags.Changed("processor") && hasArgs:
		return modeProcessor
	default:
		return modePassthrough
	}
}

// isPiped tells us whether stdin is a pipe or a terminal.
//
// The terminal has the os.ModeCharDevice bit set, a pipe does not. That is
// the usual way to find out if the user typed something or if the data came
// from another program.
func isPiped(f *os.File) bool {
	info, err := f.Stat()
	if err != nil {
		return false
	}

	return info.Mode()&os.ModeCharDevice == 0
}
