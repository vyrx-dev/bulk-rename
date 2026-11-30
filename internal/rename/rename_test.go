package rename

import (
	"math/rand"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// TestBuild checks the plan for a set of renames: the table says what was
// asked for and what has to run, parking moves included.
func TestBuild(t *testing.T) {
	tests := []struct {
		name  string
		moves []Move
		want  Plan
	}{
		{
			name:  "single rename needs no temporary name",
			moves: []Move{{From: "a.txt", To: "b.txt"}},
			want:  Plan{Moves: []Move{{From: "a.txt", To: "b.txt"}}},
		},
		{
			name:  "renaming a file to itself is dropped",
			moves: []Move{{From: "a.txt", To: "a.txt"}},
			want:  Plan{},
		},
		{
			name: "renames into a free name need no temporary name",
			moves: []Move{
				{From: "a.txt", To: "x.txt"},
				{From: "b.txt", To: "y.txt"},
			},
			want: Plan{Moves: []Move{
				{From: "a.txt", To: "x.txt"},
				{From: "b.txt", To: "y.txt"},
			}},
		},
		{
			name: "a chain runs in reverse and needs no parking",
			moves: []Move{
				{From: "a.txt", To: "b.txt"},
				{From: "b.txt", To: "c.txt"},
			},
			want: Plan{Moves: []Move{
				{From: "b.txt", To: "c.txt"},
				{From: "a.txt", To: "b.txt"},
			}},
		},
		{
			name: "a swap parks one file",
			moves: []Move{
				{From: "a.txt", To: "b.txt"},
				{From: "b.txt", To: "a.txt"},
			},
			want: Plan{Parks: 1, Moves: []Move{
				{From: "a.txt", To: "a.txt.tmp"},
				{From: "b.txt", To: "a.txt"},
				{From: "a.txt.tmp", To: "b.txt"},
			}},
		},
		{
			name: "a cycle parks one file",
			moves: []Move{
				{From: "a.txt", To: "b.txt"},
				{From: "b.txt", To: "c.txt"},
				{From: "c.txt", To: "a.txt"},
			},
			want: Plan{Parks: 1, Moves: []Move{
				{From: "a.txt", To: "a.txt.tmp"},
				{From: "c.txt", To: "a.txt"},
				{From: "b.txt", To: "c.txt"},
				{From: "a.txt.tmp", To: "b.txt"},
			}},
		},
		{
			name:  "a rename spelled differently on both sides is a no-op",
			moves: []Move{{From: "a.txt", To: "./a.txt"}},
			want:  Plan{},
		},
		{
			name: "an aliased swap is still a swap",
			moves: []Move{
				{From: "a.txt", To: "b.txt"},
				{From: "./b.txt", To: "a.txt"},
			},
			want: Plan{Parks: 1, Moves: []Move{
				{From: "a.txt", To: "a.txt.tmp"},
				{From: "./b.txt", To: "a.txt"},
				{From: "a.txt.tmp", To: "b.txt"},
			}},
		},
		{
			name: "two cycles park one file each",
			moves: []Move{
				{From: "a.txt", To: "b.txt"},
				{From: "b.txt", To: "a.txt"},
				{From: "c.txt", To: "d.txt"},
				{From: "d.txt", To: "c.txt"},
			},
			want: Plan{Parks: 2, Moves: []Move{
				{From: "a.txt", To: "a.txt.tmp"},
				{From: "c.txt", To: "c.txt.tmp"},
				{From: "b.txt", To: "a.txt"},
				{From: "a.txt.tmp", To: "b.txt"},
				{From: "d.txt", To: "c.txt"},
				{From: "c.txt.tmp", To: "d.txt"},
			}},
		},
		{
			name: "an unrelated rename is left alone",
			moves: []Move{
				{From: "a.txt", To: "b.txt"},
				{From: "b.txt", To: "a.txt"},
				{From: "c.txt", To: "d.txt"},
			},
			want: Plan{Parks: 1, Moves: []Move{
				{From: "a.txt", To: "a.txt.tmp"},
				{From: "c.txt", To: "d.txt"},
				{From: "b.txt", To: "a.txt"},
				{From: "a.txt.tmp", To: "b.txt"},
			}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// The name generator in this test is predictable, so we can
			// spell out the expected plan.
			newTempName := func(original string) string {
				return original + ".tmp"
			}

			got, err := Build(tt.moves, newTempName)
			if err != nil {
				t.Fatalf("Build() returned an unexpected error: %v", err)
			}

			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Build() mismatch\n got: %v\nwant: %v", got, tt.want)
			}
		})
	}
}

// TestBuildErrors checks that impossible requests are rejected.
func TestBuildErrors(t *testing.T) {
	tests := []struct {
		name    string
		moves   []Move
		wantErr string
	}{
		{
			name:    "empty source",
			moves:   []Move{{From: "", To: "b.txt"}},
			wantErr: "source and destination",
		},
		{
			name:    "empty destination",
			moves:   []Move{{From: "a.txt", To: ""}},
			wantErr: "source and destination",
		},
		{
			name:    "same source twice",
			moves:   []Move{{From: "a.txt", To: "b.txt"}, {From: "a.txt", To: "c.txt"}},
			wantErr: "renamed more than once",
		},
		{
			name:    "same destination twice",
			moves:   []Move{{From: "a.txt", To: "b.txt"}, {From: "c.txt", To: "b.txt"}},
			wantErr: "destination of more than one rename",
		},
		{
			name:    "same source twice under different spellings",
			moves:   []Move{{From: "a.txt", To: "b.txt"}, {From: "./a.txt", To: "c.txt"}},
			wantErr: "renamed more than once",
		},
		{
			name:    "same destination twice under different spellings",
			moves:   []Move{{From: "a.txt", To: "b.txt"}, {From: "c.txt", To: "./b.txt"}},
			wantErr: "destination of more than one rename",
		},
		{
			name:    "a source inside another source",
			moves:   []Move{{From: "d", To: "e"}, {From: "d/f", To: "g"}},
			wantErr: "is inside",
		},
		{
			name:    "a destination inside another source",
			moves:   []Move{{From: "d", To: "e"}, {From: "x", To: "d/f"}},
			wantErr: "is inside",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Build(tt.moves, nil)
			if err == nil {
				t.Fatalf("Build() returned no error, want one containing %q", tt.wantErr)
			}

			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("Build() error = %q, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

// TestBuildKeepsEveryFile runs each plan against a fake directory: every
// file a rename takes away has to arrive at its destination, however the
// paths are spelled and however the renames interlock.
//
// Batches that Build rejects are skipped; the tables above cover rejections.
func TestBuildKeepsEveryFile(t *testing.T) {
	newTempName := func(original string) string {
		return original + ".tmp"
	}

	batches := [][]Move{
		{{From: "a", To: "b"}, {From: "b", To: "a"}},
		{{From: "a", To: "b"}, {From: "./b", To: "a"}},
		{{From: "a", To: "b"}, {From: "b", To: "c"}, {From: "c", To: "a"}},
		{{From: "a", To: "b"}, {From: "b", To: "c"}, {From: "d", To: "e"}},
		{{From: "a", To: "./b"}, {From: "dir/../b", To: "c"}},
		{{From: "a", To: "x/1"}, {From: "b", To: "x/2"}, {From: "c", To: "x/3"}},
	}

	// random batches from a pool of aliased spellings, so the walk also
	// covers combinations nobody thought of when writing the table above
	rnd := rand.New(rand.NewSource(7))
	pool := []string{"a", "b", "c", "./a", "b/../c", "d/x", "d/y", "./d/x", "d/x/../x", "e"}

	for i := 0; i < 200; i++ {
		batch := []Move{}
		seenFrom := map[string]bool{}
		seenTo := map[string]bool{}

		for len(batch) < 2+rnd.Intn(6) {
			from, to := pool[rnd.Intn(len(pool))], pool[rnd.Intn(len(pool))]
			src, dst := filepath.Clean(from), filepath.Clean(to)

			if src == dst || seenFrom[src] || seenTo[dst] {
				continue
			}

			seenFrom[src] = true
			seenTo[dst] = true
			batch = append(batch, Move{From: from, To: to})
		}

		batches = append(batches, batch)
	}

	for _, batch := range batches {
		plan, err := Build(batch, newTempName)
		if err != nil {
			continue
		}

		// the simulated directory: one entry per file, holding the name
		// the file started under
		fs := map[string]string{}
		for _, m := range batch {
			fs[filepath.Clean(m.From)] = m.From
		}

		for _, step := range plan.Moves {
			src, dst := filepath.Clean(step.From), filepath.Clean(step.To)

			content, ok := fs[src]
			if !ok {
				t.Fatalf("the plan moves %q, which does not exist at that point\nbatch: %v\nplan:  %v", step.From, batch, plan)
			}

			if _, exists := fs[dst]; exists {
				t.Fatalf("the plan overwrites %q, which is still there\nbatch: %v\nplan:  %v", step.To, batch, plan)
			}

			delete(fs, src)
			fs[dst] = content
		}

		// every file that was asked to move must have arrived somewhere,
		// carrying its own content
		for _, m := range batch {
			if filepath.Clean(m.From) == filepath.Clean(m.To) {
				continue
			}

			if got := fs[filepath.Clean(m.To)]; got != m.From {
				t.Errorf("after the plan %q holds %q, want the content of %q\nbatch: %v\nplan:  %v",
					m.To, got, m.From, batch, plan)
			}
		}
	}
}

// TestBuildParksAroundTakenNames checks that a parking name never collides
// with a name the plan itself uses.
func TestBuildParksAroundTakenNames(t *testing.T) {
	// the parking name the callback would pick is a requested destination
	moves := []Move{
		{From: "a.txt", To: "b.txt"},
		{From: "b.txt", To: "a.txt"},
		{From: "c.txt", To: "a.txt.tmp"},
	}

	newTempName := func(original string) string {
		return original + ".tmp"
	}

	plan, err := Build(moves, newTempName)
	if err != nil {
		t.Fatalf("Build() returned an unexpected error: %v", err)
	}

	if plan.Parks != 1 {
		t.Fatalf("Parks = %d, want 1", plan.Parks)
	}

	if got, want := plan.Moves[0].To, "a.txt.tmp-2"; got != want {
		t.Errorf("the file was parked as %q, want %q", got, want)
	}
}
