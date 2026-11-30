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
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/vyrx-dev/bulk-rename/internal/rename"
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

// listDir lists a directory.
//
// This used to shell out to ls and parse the output, which broke on names
// with spaces and made ls a hard dependency. os.ReadDir does it properly.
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

	// stderr of the processor goes straight to our stderr. The old code used
	// CombinedOutput, which mixes stderr into the result, and a warning
	// printed by the processor then ended up being read as a file name.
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
	// -t moves all operands into a directory, so in a bulk run it would
	// move both ends of every pair instead of renaming. -T, which means
	// plain pair semantics, stays allowed.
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
			// The parking moves run first. When the run stops after one of
			// them, files are sitting under temporary names, and a hidden
			// file is the kind of thing nobody looks for.
			if i > 0 && plan.Parks > 0 {
				fmt.Fprintln(os.Stderr, "bulk-rename: the run stopped early, files parked for it stay under .bulk-rename-tmp-* names")
			}

			return err
		}
	}

	// Pruning waits until the whole plan ran: a directory that is empty
	// halfway through may still be the target of a later move.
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

// newMover reads the move options once, instead of looking them up again
// for every single move.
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

// mvFlagArgs returns the mv flags the user gave us.
//
// The flags are rebuilt from the parsed command instead of being filtered
// out of os.Args. Filtering the raw arguments is fragile, "-e=vim" is a
// single argument and would never be found by a filter that looks for "-e".
func mvFlagArgs(cmd *cobra.Command) []string {
	args := []string{}

	cmd.Flags().Visit(func(f *pflag.Flag) {
		if ownFlags[f.Name] {
			return
		}

		// --backup and --update have an optional value, so they have to be
		// passed on without one. mv would take our placeholder as the real
		// argument otherwise.
		if f.NoOptDefVal != "" && f.Value.String() == f.NoOptDefVal {
			args = append(args, "--"+f.Name)
			return
		}

		// a bool flag must not get a value, mv rejects "--force=true". One
		// that the user explicitly turned off is mv's default, so it is
		// simply not forwarded.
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

// runMV calls the real mv(1).
//
// The error of a failed mv is an *exec.ExitError and is returned unchanged,
// so that Execute can exit with the same status mv would have used.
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

// mvBinary looks for mv.
//
// TODO the old code hardcoded /usr/bin/mv, which does not exist on every
// system (NixOS for example). Looking it up in the PATH is the portable way.
func mvBinary() (string, error) {
	if custom, ok := os.LookupEnv("BULK_RENAME_MV"); ok {
		return custom, nil
	}

	return exec.LookPath("mv")
}

// tempName returns a free name next to the given file.
//
// The file is created and deleted again, so the name is taken while the
// plan is built. It has to be in the same directory as the original, else
// the rename could end up on another filesystem and turn into a copy.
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

// prepareDestination creates the directory the destination needs.
//
// With --target-directory the destination is the flag value, otherwise it
// is the last argument.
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

	// every source may leave an empty directory behind, not just the first
	for _, src := range args[:len(args)-1] {
		if err := pruneEmptyDirs(src, dest); err != nil {
			return err
		}
	}

	return nil
}

// createParentDirs creates the directory that will hold dest.
//
// The old code trimmed a trailing slash before taking the parent, which
// meant that a destination like "newdir/" never got its directory.
func createParentDirs(dest string) error {
	dir := filepath.Dir(dest)

	if dir == "." || dir == "" {
		return nil
	}

	return os.MkdirAll(dir, 0o755)
}

// pruneEmptyDirs removes the directories that became empty because their
// last file was moved away.
//
// The walk stops at the working directory, so nothing outside of the tree
// the user is working in can be removed.
//
// TODO the old code split the path on "/" and joined the parts again, which
// dropped the leading slash of absolute paths. The cleanup did nothing at
// all for them. filepath.Dir fixes that.
func pruneEmptyDirs(src, dest string) error {
	wd, err := os.Getwd()
	if err != nil {
		return err
	}

	destAbs, err := filepath.Abs(dest)
	if err != nil {
		return err
	}

	dir := filepath.Dir(src)

	for {
		if dir == "." || dir == string(filepath.Separator) {
			return nil
		}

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

		dir = filepath.Dir(dir)
	}
}
