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
anymore.

The fix is to pick an order in which every move finds its destination
vacated: a chain (a -> b, b -> c) simply runs backwards, and a cycle parks
one file under a temporary name to break the loop. This package computes
that plan. Running it is the caller's job.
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

// Plan is an executable order for a batch of renames.
//
// Running Moves in order is always safe: no move ever overwrites a file
// that a later move still needs. Moves[:Parks] only park a file under a
// temporary name to clear the way; the rest perform the renames the
// caller asked for.
type Plan struct {
	Moves []Move
	Parks int
}

// Build validates the requested moves and returns an executable plan.
//
// The plan is the shortest one the package can build: a chain of renames
// (a -> b, b -> c) runs in reverse order and needs no parking at all,
// and a cycle (a -> b, b -> a) parks a single file.
//
// newTempName returns a path for parking a file while the cycle it belongs
// to is broken. It should return a path in the same directory as the original
// file, so that the later rename stays on the same filesystem. A name the
// plan already uses is never taken, whatever the callback returns. When it is
// nil, a name next to the original file is used.
//
// Build returns an error when the request is ambiguous, for example when two
// renames target the same file.
func Build(moves []Move, newTempName func(original string) string) (Plan, error) {
	active, err := validate(moves)
	if err != nil {
		return Plan{}, err
	}

	if err := checkOverlaps(active); err != nil {
		return Plan{}, err
	}

	if len(active) == 0 {
		return Plan{}, nil
	}

	// srcIndex maps a cleaned source path to the move that owns it, dstIndex
	// maps a cleaned destination path to the move that will produce it.
	// "b.txt" and "./b.txt" are the same file, so the raw strings must never
	// be used as keys.
	srcIndex := make(map[string]int, len(active))
	dstIndex := make(map[string]int, len(active))
	for i, m := range active {
		srcIndex[filepath.Clean(m.From)] = i
		dstIndex[filepath.Clean(m.To)] = i
	}

	// waiting[i] is the move whose source currently holds the name move i
	// wants as its destination; move i cannot run before it. -1 means
	// nobody needs that name and the move can run right away.
	waiting := make([]int, len(active))
	for i, m := range active {
		if owner, ok := srcIndex[filepath.Clean(m.To)]; ok {
			waiting[i] = owner
		} else {
			waiting[i] = -1
		}
	}

	// taken holds every name the plan touches, so a parking name can never
	// land on one of them.
	taken := make(map[string]bool, len(active)*2)
	for _, m := range active {
		taken[filepath.Clean(m.From)] = true
		taken[filepath.Clean(m.To)] = true
	}

	done := make([]bool, len(active))
	chain := make([]Move, 0, len(active))
	parks := []Move{}

	// Phase 1: the chains.
	//
	// A move whose destination nobody needs can run right away, and once it
	// has run its own source name is free for whoever wants it next.
	// Following that link from every free move covers every rename outside
	// a cycle - in reverse order, which is why chains need no parking.
	for i := range active {
		if done[i] || waiting[i] != -1 {
			continue
		}

		for j := i; j != -1 && !done[j]; j = next(dstIndex, active[j].From) {
			chain = append(chain, active[j])
			done[j] = true
		}
	}

	// Phase 2: the cycles.
	//
	// Every move that is still undone waits for another one in a loop, so
	// no order could get it started. Parking a single file breaks the loop;
	// the rest then runs as an ordinary chain.
	for i := range active {
		if done[i] {
			continue
		}

		tmp, err := freshTempName(active[i].From, newTempName, taken)
		if err != nil {
			return Plan{}, err
		}

		// the move now starts at the temporary name, and the name it used
		// to hold is free for whoever asked for it
		parked := active[i].From
		active[i].From = tmp
		taken[filepath.Clean(tmp)] = true

		parks = append(parks, Move{From: parked, To: tmp})

		for j := next(dstIndex, parked); j != -1 && !done[j]; j = next(dstIndex, active[j].From) {
			chain = append(chain, active[j])
			done[j] = true
		}
	}

	// the parking moves go first, so a caller that stops early can tell
	// from Parks whether files sit under temporary names
	return Plan{Moves: append(parks, chain...), Parks: len(parks)}, nil
}

// next returns the move that wants name as its destination, the one that
// can run once name has been vacated. -1 when nobody wants it.
func next(dstIndex map[string]int, name string) int {
	if j, ok := dstIndex[filepath.Clean(name)]; ok {
		return j
	}

	return -1
}

// validate drops no-op moves and rejects requests that cannot be expressed.
//
// Two spellings of the same path are the same path: "./a.txt" and "a.txt"
// are one source, not two.
func validate(moves []Move) ([]Move, error) {
	active := make([]Move, 0, len(moves))

	seenFrom := make(map[string]bool, len(moves))
	seenTo := make(map[string]bool, len(moves))

	for _, m := range moves {
		if m.From == "" || m.To == "" {
			return nil, fmt.Errorf("rename: source and destination must both be set")
		}

		from, to := filepath.Clean(m.From), filepath.Clean(m.To)

		if from == to {
			// Renaming a file to itself does nothing. Skipping it keeps the
			// rest of the algorithm simple, because a self-rename would
			// otherwise look like a collision with itself.
			continue
		}

		if seenFrom[from] {
			return nil, fmt.Errorf("rename: %q is renamed more than once", m.From)
		}

		if seenTo[to] {
			return nil, fmt.Errorf("rename: %q is the destination of more than one rename", m.To)
		}

		seenFrom[from] = true
		seenTo[to] = true

		active = append(active, m)
	}

	return active, nil
}

// checkOverlaps rejects sources that sit inside other sources.
//
// Moving the directory first would make the inner rename impossible, and
// moving the inner file first leaves a batch that can only half-apply.
// There is no order that works, so the request is refused instead of
// guessed at.
func checkOverlaps(active []Move) error {
	sources := make(map[string]bool, len(active))
	for _, m := range active {
		sources[filepath.Clean(m.From)] = true
	}

	for _, m := range active {
		for dir := filepath.Dir(filepath.Clean(m.From)); dir != "." && dir != string(filepath.Separator); dir = filepath.Dir(dir) {
			if sources[dir] {
				return fmt.Errorf("rename: %q is inside %q, which is renamed too; split the batch", m.From, dir)
			}
		}
	}

	return nil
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

// freshTempName returns a parking name that the plan does not touch already.
//
// A file parked on a requested destination would be overwritten by the very
// rename asking for that name, so a colliding name is never used.
func freshTempName(original string, newTempName func(string) string, taken map[string]bool) (string, error) {
	name := tempName(original, newTempName)

	if !taken[filepath.Clean(name)] {
		return name, nil
	}

	// the first idea is taken; numbered variants next to it keep the file
	// in its directory without asking the caller again
	for n := 2; n < 100; n++ {
		numbered := fmt.Sprintf("%s-%d", name, n)
		if !taken[filepath.Clean(numbered)] {
			return numbered, nil
		}
	}

	return "", fmt.Errorf("rename: no free temporary name next to %q", original)
}
