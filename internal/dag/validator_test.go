package dag

import (
	"testing"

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
