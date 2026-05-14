// Tests covered:
//   - TestValidateNoCycles: table-driven walk of the basic shapes.
//   - TestValidateNoCycles_SelfLoop: a task that depends on itself.
//   - TestValidateNoCycles_DisconnectedComponents: two independent DAGs in
//     one Tasks slice both succeed; a cycle in either component is caught.
//   - TestValidateNoCycles_LargeChain: 1000-node linear chain runs in
//     O(V+E) and succeeds.
//
// Not covered: the validator's error messages aren't asserted beyond
// existence -- the wording is in the function and not part of the
// public contract.

package dag

import (
	"fmt"
	"testing"
	"time"

	karov1alpha1 "github.com/joe2far/karo/api/v1alpha1"
)

func TestValidateNoCycles(t *testing.T) {
	tests := []struct {
		name    string
		tasks   []karov1alpha1.Task
		wantErr bool
	}{
		{
			name:    "empty graph",
			tasks:   nil,
			wantErr: false,
		},
		{
			name: "single task no deps",
			tasks: []karov1alpha1.Task{
				{ID: "a"},
			},
			wantErr: false,
		},
		{
			name: "linear chain",
			tasks: []karov1alpha1.Task{
				{ID: "a"},
				{ID: "b", Deps: []string{"a"}},
				{ID: "c", Deps: []string{"b"}},
			},
			wantErr: false,
		},
		{
			name: "diamond",
			tasks: []karov1alpha1.Task{
				{ID: "a"},
				{ID: "b", Deps: []string{"a"}},
				{ID: "c", Deps: []string{"a"}},
				{ID: "d", Deps: []string{"b", "c"}},
			},
			wantErr: false,
		},
		{
			name: "two-node cycle",
			tasks: []karov1alpha1.Task{
				{ID: "a", Deps: []string{"b"}},
				{ID: "b", Deps: []string{"a"}},
			},
			wantErr: true,
		},
		{
			name: "three-node cycle",
			tasks: []karov1alpha1.Task{
				{ID: "a", Deps: []string{"c"}},
				{ID: "b", Deps: []string{"a"}},
				{ID: "c", Deps: []string{"b"}},
			},
			wantErr: true,
		},
		{
			name: "mixed: independent chain plus a cycle elsewhere",
			tasks: []karov1alpha1.Task{
				{ID: "ok-1"},
				{ID: "ok-2", Deps: []string{"ok-1"}},
				{ID: "bad-1", Deps: []string{"bad-2"}},
				{ID: "bad-2", Deps: []string{"bad-1"}},
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateNoCycles(tt.tasks)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ValidateNoCycles() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestValidateNoCycles_SelfLoop(t *testing.T) {
	// A task that depends on itself is the smallest possible cycle.
	// The H1 fix in internal/runtime/tools.go relies on this case being
	// rejected so karo_add_task can't accept "id: c, deps: [c]".
	err := ValidateNoCycles([]karov1alpha1.Task{
		{ID: "c", Deps: []string{"c"}},
	})
	if err == nil {
		t.Fatal("expected cycle error for self-loop; got nil")
	}
}

func TestValidateNoCycles_DisconnectedComponents(t *testing.T) {
	t.Run("two clean components", func(t *testing.T) {
		err := ValidateNoCycles([]karov1alpha1.Task{
			{ID: "a"},
			{ID: "b", Deps: []string{"a"}},
			{ID: "x"},
			{ID: "y", Deps: []string{"x"}},
		})
		if err != nil {
			t.Fatalf("unexpected cycle error in two clean components: %v", err)
		}
	})
	t.Run("clean + cyclic", func(t *testing.T) {
		err := ValidateNoCycles([]karov1alpha1.Task{
			{ID: "a"},
			{ID: "b", Deps: []string{"a"}},
			{ID: "x", Deps: []string{"y"}},
			{ID: "y", Deps: []string{"x"}},
		})
		if err == nil {
			t.Fatal("expected cycle error when a disconnected component is cyclic; got nil")
		}
	})
}

func TestValidateNoCycles_LargeChain(t *testing.T) {
	// 1000-task linear chain: a -> b -> c -> ... Kahn's algorithm is
	// O(V+E); a 1000-node chain is 1000 nodes and 999 edges, which should
	// resolve in single-digit milliseconds. Anything close to a second
	// here is a regression toward quadratic behaviour.
	const N = 1000
	tasks := make([]karov1alpha1.Task, 0, N)
	for i := 0; i < N; i++ {
		task := karov1alpha1.Task{ID: fmt.Sprintf("t%d", i)}
		if i > 0 {
			task.Deps = []string{fmt.Sprintf("t%d", i-1)}
		}
		tasks = append(tasks, task)
	}
	start := time.Now()
	if err := ValidateNoCycles(tasks); err != nil {
		t.Fatalf("clean chain reported a cycle: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 250*time.Millisecond {
		t.Errorf("1000-node chain took %v -- suspicious for Kahn's O(V+E)", elapsed)
	}
}
