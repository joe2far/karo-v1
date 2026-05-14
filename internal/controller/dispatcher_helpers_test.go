package controller

import (
	"testing"

	karov1alpha1 "github.com/joe2far/karo/api/v1alpha1"
)

// tg builds a TaskGraph fixture with the given generation. The graph name
// is fixed ("alpha") to make the dedup-key assertions easier to read --
// only the inputs that change between subtests need to vary.
func tg(generation int64) *karov1alpha1.TaskGraph {
	out := &karov1alpha1.TaskGraph{}
	out.Name = "alpha"
	out.Generation = generation
	out.Status.TaskStatuses = map[string]karov1alpha1.TaskRuntimeState{}
	return out
}

func TestTaskAssignmentMessageID_StableUnderRetry(t *testing.T) {
	graph := tg(7)
	a := taskAssignmentMessageID(graph, "task-1")
	b := taskAssignmentMessageID(graph, "task-1")
	if a != b {
		t.Fatalf("expected stable ID under identical inputs, got %q vs %q", a, b)
	}
}

func TestTaskAssignmentMessageID_ChangesWithGeneration(t *testing.T) {
	a := taskAssignmentMessageID(tg(1), "task-1")
	b := taskAssignmentMessageID(tg(2), "task-1")
	if a == b {
		t.Errorf("expected ID to change across TaskGraph generations, got %q both", a)
	}
}

func TestTaskAssignmentMessageID_ChangesWithRetryCount(t *testing.T) {
	graph := tg(1)
	a := taskAssignmentMessageID(graph, "task-1")
	graph.Status.TaskStatuses["task-1"] = karov1alpha1.TaskRuntimeState{RetryCount: 1}
	b := taskAssignmentMessageID(graph, "task-1")
	if a == b {
		t.Errorf("expected ID to change after retry, got %q both", a)
	}
}

func TestUpstreamResultArtifact_PicksFirstClosedDepWithArtifact(t *testing.T) {
	graph := tg(1)
	graph.Status.TaskStatuses["design"] = karov1alpha1.TaskRuntimeState{
		Phase:             karov1alpha1.TaskPhaseClosed,
		ResultArtifactRef: "https://github.com/me/repo/pull/42",
	}
	got := upstreamResultArtifact(graph, karov1alpha1.Task{ID: "review", Deps: []string{"design"}})
	if got != "https://github.com/me/repo/pull/42" {
		t.Errorf("got %q want PR URL from closed dep", got)
	}
}

func TestUpstreamResultArtifact_IgnoresOpenDeps(t *testing.T) {
	graph := tg(1)
	graph.Status.TaskStatuses["design"] = karov1alpha1.TaskRuntimeState{
		Phase:             karov1alpha1.TaskPhaseOpen,
		ResultArtifactRef: "https://github.com/me/repo/pull/42",
	}
	got := upstreamResultArtifact(graph, karov1alpha1.Task{ID: "review", Deps: []string{"design"}})
	if got != "" {
		t.Errorf("got %q want empty (dep is Open, not Closed)", got)
	}
}
