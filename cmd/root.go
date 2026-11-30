/*
bulk-rename wraps mv(1) and adds bulk renames.

Every move is still a real mv(1) call. All this adds is a way to collect
many renames at once and enough ordering logic that nothing gets lost on
the way.

Four modes:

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

	// mv flags: declare them so cobra can parse them, then hand them back
	// to the real mv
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

	// these three take their value optionally: both "mv --backup" and
	// "mv --backup=numbered" are valid, so pflag has to know what an empty
	// value means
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
	// the processor may bring its own flags (sed's -e), so take its command
	// line out before cobra reaches for them
	rest, proc := splitProcessorArgs(os.Args[1:])

	cmd := newRootCmd(proc)
	cmd.SetArgs(rest)

	if err := cmd.Execute(); err != nil {
		// mirror mv's exit status; a signal death has no status of its
		// own, so report it the way a shell would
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

// isPiped reports whether stdin is a pipe rather than a terminal.
//
// A terminal has ModeCharDevice set, a pipe doesn't - that's the usual way
// to tell typed input from piped input.
func isPiped(f *os.File) bool {
	info, err := f.Stat()
	if err != nil {
		return false
	}

	return info.Mode()&os.ModeCharDevice == 0
}
