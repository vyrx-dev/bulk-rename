package rename

import (
	"reflect"
	"strings"
	"testing"
)

// TestBuild checks the plan that Build produces for a set of renames.
//
// The table is written as "what the user asked for" -> "what we have to
// execute". The expected plan is the full list of moves, including the
// temporary ones, in the order they have to run.
func TestBuild(t *testing.T) {
	tests := []struct {
		name  string
		moves []Move
		want  Plan
	}{
		{
			name:  "single rename needs no temporary name",
			moves: []Move{{From: "a.txt", To: "b.txt"}},
			want:  Plan{{From: "a.txt", To: "b.txt"}},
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
			want: Plan{
				{From: "a.txt", To: "x.txt"},
				{From: "b.txt", To: "y.txt"},
			},
		},
		{
			name: "a swap parks both files first",
			moves: []Move{
				{From: "a.txt", To: "b.txt"},
				{From: "b.txt", To: "a.txt"},
			},
			want: Plan{
				{From: "a.txt", To: "a.txt.tmp"},
				{From: "b.txt", To: "b.txt.tmp"},
				{From: "a.txt.tmp", To: "b.txt"},
				{From: "b.txt.tmp", To: "a.txt"},
			},
		},
		{
			name: "a chain parks the middle file",
			moves: []Move{
				{From: "a.txt", To: "b.txt"},
				{From: "b.txt", To: "c.txt"},
			},
			want: Plan{
				{From: "b.txt", To: "b.txt.tmp"},
				{From: "a.txt", To: "b.txt"},
				{From: "b.txt.tmp", To: "c.txt"},
			},
		},
		{
			name: "a cycle parks every file",
			moves: []Move{
				{From: "a.txt", To: "b.txt"},
				{From: "b.txt", To: "c.txt"},
				{From: "c.txt", To: "a.txt"},
			},
			want: Plan{
				{From: "a.txt", To: "a.txt.tmp"},
				{From: "b.txt", To: "b.txt.tmp"},
				{From: "c.txt", To: "c.txt.tmp"},
				{From: "a.txt.tmp", To: "b.txt"},
				{From: "b.txt.tmp", To: "c.txt"},
				{From: "c.txt.tmp", To: "a.txt"},
			},
		},
		{
			name: "an unrelated rename is left alone",
			moves: []Move{
				{From: "a.txt", To: "b.txt"},
				{From: "b.txt", To: "a.txt"},
				{From: "c.txt", To: "d.txt"},
			},
			want: Plan{
				{From: "a.txt", To: "a.txt.tmp"},
				{From: "b.txt", To: "b.txt.tmp"},
				{From: "a.txt.tmp", To: "b.txt"},
				{From: "b.txt.tmp", To: "a.txt"},
				{From: "c.txt", To: "d.txt"},
			},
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

// TestPlanIsSafe walks the produced plan and checks that no move ever
// overwrites a file that a later move still needs.
//
// This is the property the whole package exists for, so it is worth testing
// on top of the table above.
func TestPlanIsSafe(t *testing.T) {
	moves := []Move{
		{From: "a.txt", To: "b.txt"},
		{From: "b.txt", To: "c.txt"},
		{From: "c.txt", To: "a.txt"},
		{From: "d.txt", To: "e.txt"},
	}

	newTempName := func(original string) string {
		return original + ".tmp"
	}

	plan, err := Build(moves, newTempName)
	if err != nil {
		t.Fatalf("Build() returned an unexpected error: %v", err)
	}

	// names holds every name that is currently taken. We start with the
	// original files and update it as the plan runs.
	names := map[string]bool{
		"a.txt": true,
		"b.txt": true,
		"c.txt": true,
		"d.txt": true,
	}

	for i, m := range plan {
		if names[m.To] {
			t.Errorf("move %d (%q -> %q) overwrites a file that is still needed", i, m.From, m.To)
		}

		delete(names, m.From)
		names[m.To] = true
	}
}
