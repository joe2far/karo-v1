package controller

import (
	"testing"

	karov1alpha1 "github.com/joe2far/karo/api/v1alpha1"
)

func tg(name string, generation int64) *karov1alpha1.TaskGraph {
	out := &karov1alpha1.TaskGraph{}
	out.Name = name
	out.Generation = generation
	out.Status.TaskStatuses = map[string]karov1alpha1.TaskRuntimeState{}
	return out
}

func TestTaskAssignmentMessageID_StableUnderRetry(t *testing.T) {
	graph := tg("alpha", 7)
	a := taskAssignmentMessageID(graph, "task-1")
	b := taskAssignmentMessageID(graph, "task-1")
	if a != b {
		t.Fatalf("expected stable ID under identical inputs, got %q vs %q", a, b)
	}
}

func TestTaskAssignmentMessageID_ChangesWithGeneration(t *testing.T) {
	g1 := tg("alpha", 1)
	g2 := tg("alpha", 2)
	a := taskAssignmentMessageID(g1, "task-1")
	b := taskAssignmentMessageID(g2, "task-1")
	if a == b {
		t.Errorf("expected ID to change across TaskGraph generations, got %q both", a)
	}
}

func TestTaskAssignmentMessageID_ChangesWithRetryCount(t *testing.T) {
	graph := tg("alpha", 1)
	a := taskAssignmentMessageID(graph, "task-1")
	graph.Status.TaskStatuses["task-1"] = karov1alpha1.TaskRuntimeState{RetryCount: 1}
	b := taskAssignmentMessageID(graph, "task-1")
	if a == b {
		t.Errorf("expected ID to change after retry, got %q both", a)
	}
}

func TestUpstreamResultArtifact_PicksFirstClosedDepWithArtifact(t *testing.T) {
	graph := tg("alpha", 1)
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
	graph := tg("alpha", 1)
	graph.Status.TaskStatuses["design"] = karov1alpha1.TaskRuntimeState{
		Phase:             karov1alpha1.TaskPhaseOpen,
		ResultArtifactRef: "https://github.com/me/repo/pull/42",
	}
	got := upstreamResultArtifact(graph, karov1alpha1.Task{ID: "review", Deps: []string{"design"}})
	if got != "" {
		t.Errorf("got %q want empty (dep is Open, not Closed)", got)
	}
}
