/*
Package rename turns a list of requested renames into an ordered plan that
can be executed without ever overwriting a file that still has to be moved.

The package performs no I/O at all. That is deliberate: the interesting part
of a bulk rename is the ordering logic, and pure logic is easy to test.

Here is the problem it solves. Say you want to swap two files:

	a.txt -> b.txt
	b.txt -> a.txt

Running those two moves in order does not work. The first move overwrites
b.txt, and the second move then tries to move a file that is not there
anymore. Longer chains break the same way:

	a.txt -> b.txt
	b.txt -> c.txt
	c.txt -> a.txt

The fix is to move every file whose name somebody else needs out of the way
first, and only then do the real renames. This package computes that plan.
Running it is the caller's job.
*/
package rename

import (
	"fmt"
	"path/filepath"
)

// Move describes a single file that has to be moved.
type Move struct {
	From string
	To   string
}

// Plan is an ordered list of moves.
//
// Executing the moves in order is always safe: no move ever overwrites a
// file that a later move still needs.
//
// The plan usually contains more moves than the caller asked for. Moves that
// park a file under a temporary name are added automatically.
type Plan []Move

// Build validates the requested moves and returns an executable plan.
//
// The returned plan contains the moves the caller asked for, plus temporary
// moves that make the whole thing safe to run.
//
// newTempName returns an unused path for parking a file while its original
// name is needed by another rename. It should return a path in the same
// directory as the original file, so that the later rename stays on the same
// filesystem. When it is nil, a name next to the original file is used.
//
// Build returns an error when the request is ambiguous, for example when two
// renames target the same file.
func Build(moves []Move, newTempName func(original string) string) (Plan, error) {
	active, err := validate(moves)
	if err != nil {
		return nil, err
	}

	if len(active) == 0 {
		return Plan{}, nil
	}

	// fromIndex maps a source path to the index of the move that owns it.
	// It is the backbone of the whole algorithm: it lets us answer the
	// question "who currently holds this name?".
	fromIndex := make(map[string]int, len(active))
	for i, m := range active {
		fromIndex[m.From] = i
	}

	// A move is "blocked" when its source file holds a name that another
	// move wants to use as a destination. Those files have to be moved out
	// of the way first.
	blocked := make([]bool, len(active))
	for _, m := range active {
		if owner, ok := fromIndex[m.To]; ok {
			blocked[owner] = true
		}
	}

	plan := make(Plan, 0, len(active)*2)

	// Phase 1: park every blocked file under a temporary name.
	//
	// Note that this loop only touches the From side. The destination of a
	// move stays exactly as the caller requested it.
	for i, m := range active {
		if !blocked[i] {
			continue
		}

		tmp := tempName(m.From, newTempName)

		plan = append(plan, Move{From: m.From, To: tmp})

		// The move now starts at the temporary name.
		active[i].From = tmp
	}

	// Phase 2: perform the actual renames.
	//
	// By now every destination is either free or was just vacated by phase 1,
	// so these moves can run in any order.
	for _, m := range active {
		plan = append(plan, m)
	}

	return plan, nil
}

// validate drops no-op moves and rejects requests that cannot be expressed.
func validate(moves []Move) ([]Move, error) {
	active := make([]Move, 0, len(moves))

	seenFrom := make(map[string]bool, len(moves))
	seenTo := make(map[string]bool, len(moves))

	for _, m := range moves {
		if m.From == "" || m.To == "" {
			return nil, fmt.Errorf("rename: source and destination must both be set")
		}

		if m.From == m.To {
			// Renaming a file to itself does nothing. Skipping it keeps the
			// rest of the algorithm simple, because a self-rename would
			// otherwise look like a collision with itself.
			continue
		}

		if seenFrom[m.From] {
			return nil, fmt.Errorf("rename: %q is renamed more than once", m.From)
		}

		if seenTo[m.To] {
			return nil, fmt.Errorf("rename: %q is the destination of more than one rename", m.To)
		}

		seenFrom[m.From] = true
		seenTo[m.To] = true

		active = append(active, m)
	}

	return active, nil
}

// tempName asks the caller for a temporary name, or makes one up.
func tempName(original string, newTempName func(string) string) string {
	if newTempName != nil {
		return newTempName(original)
	}

	// The fallback keeps the temporary file next to the original one, so the
	// later rename stays on the same filesystem. The name is unique because
	// the source paths are unique.
	dir := filepath.Dir(original)

	return filepath.Join(dir, ".bulk-rename-tmp-"+filepath.Base(original))
}
