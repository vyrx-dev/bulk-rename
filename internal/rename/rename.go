/*
Package rename turns a batch of renames into an order that can be run
without ever overwriting a file the batch still needs.

No file access happens here on purpose: the ordering is the interesting
part, and pure logic is easy to test.

Swaps are the smallest case that breaks. Run "a -> b, b -> a" as written
and b is gone before the second move looks for it. Chains are fine when
reversed (b -> c first, then a -> b needs no parking at all), and a cycle
only needs one file parked under a temporary name to get started.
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

// Plan is the order in which a batch's moves have to run.
//
// Running Moves in order never overwrites a file a later move still needs.
// The first Parks moves only park a file under a temporary name to clear
// the way; the rest are the renames the caller asked for.
type Plan struct {
	Moves []Move
	Parks int
}

// Build checks the request and returns the order to run it in.
//
// The plan is kept as short as it can be: a chain (a -> b, b -> c) runs in
// reverse and needs no parking, a cycle (a -> b, b -> a) parks one file.
//
// newTempName returns the name to park a file under while its cycle is
// broken. It should be in the same directory as the original, so the rename
// stays on one filesystem; a name the plan already uses is never taken,
// whatever the callback hands back. nil means "make one up next to the
// file".
//
// An ambiguous request - two renames wanting the same destination, say -
// is an error.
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

	// both indexes are keyed by clean path: "./b.txt" and "b.txt" are the
	// same file, raw strings would let a rename slip past the checks
	srcIndex := make(map[string]int, len(active))
	dstIndex := make(map[string]int, len(active))
	for i, m := range active {
		srcIndex[filepath.Clean(m.From)] = i
		dstIndex[filepath.Clean(m.To)] = i
	}

	// waiting[i] is the move holding the name move i wants; i can't run
	// before it. -1 means nobody holds it and i can go right away.
	waiting := make([]int, len(active))
	for i, m := range active {
		if owner, ok := srcIndex[filepath.Clean(m.To)]; ok {
			waiting[i] = owner
		} else {
			waiting[i] = -1
		}
	}

	// every name the plan touches; a parking name must never land on one
	taken := make(map[string]bool, len(active)*2)
	for _, m := range active {
		taken[filepath.Clean(m.From)] = true
		taken[filepath.Clean(m.To)] = true
	}

	done := make([]bool, len(active))
	chain := make([]Move, 0, len(active))
	parks := []Move{}

	// Chains first. A move whose destination nobody needs can run right
	// now, and running it frees its own source for whoever wants it next.
	// Following that link from every free move covers everything outside a
	// cycle, in reverse - that's why chains need no parking at all.
	for i := range active {
		if done[i] || waiting[i] != -1 {
			continue
		}

		for j := i; j != -1 && !done[j]; j = next(dstIndex, active[j].From) {
			chain = append(chain, active[j])
			done[j] = true
		}
	}

	// What's left are cycles: every move waits on another one, so no order
	// gets them started. Park one file to break the loop, then walk it like
	// a chain.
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

	// parks go first, so a caller that stops early can tell from Parks
	// whether files are sitting under temporary names
	return Plan{Moves: append(parks, chain...), Parks: len(parks)}, nil
}

// next is the move that wants name as its destination - the one that can
// run once name is vacated. -1 when nobody wants it.
func next(dstIndex map[string]int, name string) int {
	if j, ok := dstIndex[filepath.Clean(name)]; ok {
		return j
	}

	return -1
}

// validate drops no-ops and rejects requests that can't be expressed. Two
// spellings of the same path are the same source: "./a.txt" and "a.txt" are
// one file, not two.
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
			// a self-rename does nothing; dropping it keeps it from looking
			// like a collision with itself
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

// checkOverlaps refuses batches where one path sits inside another path
// that is renamed. Move the directory first and the inner rename has
// nothing left to move; move the inner path first and the batch
// half-applies. There is no order that works, so don't guess at one.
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

		// the same goes for a destination under a renamed source: it would
		// ride along with that rename, or find its parent gone underneath it
		for dir := filepath.Dir(filepath.Clean(m.To)); dir != "." && dir != string(filepath.Separator); dir = filepath.Dir(dir) {
			if sources[dir] {
				return fmt.Errorf("rename: %q is inside %q, which is renamed too; split the batch", m.To, dir)
			}
		}
	}

	return nil
}

// tempName asks the caller for a parking name, or makes one up next to the
// file.
func tempName(original string, newTempName func(string) string) string {
	if newTempName != nil {
		return newTempName(original)
	}

	// keep it next to the original so the later rename stays on one
	// filesystem; it's unique within the batch because sources are
	dir := filepath.Dir(original)

	return filepath.Join(dir, ".bulk-rename-tmp-"+filepath.Base(original))
}

// freshTempName returns a parking name the plan doesn't use yet - parking
// on a requested destination would let the rename asking for it overwrite
// the parked file.
func freshTempName(original string, newTempName func(string) string, taken map[string]bool) (string, error) {
	name := tempName(original, newTempName)

	if !taken[filepath.Clean(name)] {
		return name, nil
	}

	// taken; try numbered variants next to it before giving up
	for n := 2; n < 100; n++ {
		numbered := fmt.Sprintf("%s-%d", name, n)
		if !taken[filepath.Clean(numbered)] {
			return numbered, nil
		}
	}

	return "", fmt.Errorf("rename: no free temporary name next to %q", original)
}
