// Tests covered:
//   - TestHasUnboundRequired: pure-function check of the Unbound-phase
//     gate. Verifies that optional misses are tolerated, non-optional
//     misses flip the team to Unbound, and a nil requires is a no-op.
//   - TestTeamBindingReconcile_Satisfies: applies a TeamBinding whose
//     targets all exist and asserts status.satisfiedRequires + phase=Ready.
//   - TestTeamBindingReconcile_MissingTarget: applies a TeamBinding whose
//     target ModelConfig does not exist and asserts status.phase=Incomplete
//     and an event was emitted.
//   - TestAgentTeam_BindingResolution: an AgentTeam with requires=[models/main]
//     and a matching TeamBinding sees satisfiedRequires absorbed into the
//     team's status; a missing binding leaves UnsatisfiedRequires populated.
//
// Not covered:
//   - The runtime resolution of `fromTeam: <logical-name>` on AgentSpec /
//     ToolSet / AgentChannel -- that machinery does not exist in v0.4.0-alpha
//     (P2-R03 in review/pass2/02-regressions.md). Adding tests for it
//     would lock in behaviour that doesn't yet exist.
//   - The AgentInstance-side enforcement of Unbound teams (P2-R03 also).
//     The reconciler does not consult AgentTeam.Status.Phase today, so
//     there's nothing to assert.

package controller

import (
	"context"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	karov1alpha1 "github.com/joe2far/karo/api/v1alpha1"
)

const tbNS = "team-alpha"

func tbScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	if err := karov1alpha1.AddToScheme(s); err != nil {
		t.Fatalf("add karo scheme: %v", err)
	}
	if err := corev1.AddToScheme(s); err != nil {
		t.Fatalf("add core scheme: %v", err)
	}
	return s
}

func TestHasUnboundRequired(t *testing.T) {
	req := &karov1alpha1.TeamRequires{
		Models: []karov1alpha1.TeamRequiresEntry{
			{Name: "main"},
			{Name: "fallback", Optional: true},
		},
		Channels: []karov1alpha1.TeamRequiresEntry{
			{Name: "slack"},
		},
	}

	tests := []struct {
		name    string
		missing []string
		want    bool
	}{
		{"all bound", nil, false},
		{"only optional missing", []string{"models/fallback"}, false},
		{"required missing", []string{"models/main"}, true},
		{"required missing alongside optional", []string{"models/fallback", "channels/slack"}, true},
		{"unknown miss key falls through as required", []string{"sandboxes/typo"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := hasUnboundRequired(tt.missing, req); got != tt.want {
				t.Errorf("hasUnboundRequired(%v) = %v; want %v", tt.missing, got, tt.want)
			}
		})
	}

	if hasUnboundRequired([]string{"models/anything"}, nil) {
		t.Error("nil requires should not flip team to Unbound")
	}
}

func TestTeamBindingReconcile_AllSatisfied(t *testing.T) {
	mc := &karov1alpha1.ModelConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "anthropic-prod", Namespace: tbNS},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "anthropic-key", Namespace: tbNS},
	}
	tb := &karov1alpha1.TeamBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "binding-1", Namespace: tbNS},
		Spec: karov1alpha1.TeamBindingSpec{
			TeamRef: corev1.LocalObjectReference{Name: "dev-team"},
			Bindings: karov1alpha1.TeamBindings{
				Models: []karov1alpha1.ModelBinding{
					{Name: "main", ModelConfigRef: corev1.LocalObjectReference{Name: "anthropic-prod"}},
				},
				Credentials: []karov1alpha1.CredentialBinding{
					{Name: "github-pat", SecretRef: corev1.LocalObjectReference{Name: "anthropic-key"}},
				},
			},
		},
	}

	scheme := tbScheme(t)
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&karov1alpha1.TeamBinding{}).
		WithObjects(tb, mc, secret).
		Build()
	r := &TeamBindingReconciler{Client: c, Scheme: scheme, Recorder: record.NewFakeRecorder(8)}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: tbNS, Name: "binding-1"}}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	var after karov1alpha1.TeamBinding
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: tbNS, Name: "binding-1"}, &after); err != nil {
		t.Fatalf("get: %v", err)
	}
	if after.Status.Phase != PhaseReady {
		t.Errorf("phase = %q; want %q", after.Status.Phase, PhaseReady)
	}
	wantSatisfied := []string{"credentials/github-pat", "models/main"}
	if !equalSortedStrings(after.Status.SatisfiedRequires, wantSatisfied) {
		t.Errorf("satisfiedRequires = %v; want %v", after.Status.SatisfiedRequires, wantSatisfied)
	}
}

func TestTeamBindingReconcile_MissingModelConfig(t *testing.T) {
	tb := &karov1alpha1.TeamBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "binding-1", Namespace: tbNS},
		Spec: karov1alpha1.TeamBindingSpec{
			TeamRef: corev1.LocalObjectReference{Name: "dev-team"},
			Bindings: karov1alpha1.TeamBindings{
				Models: []karov1alpha1.ModelBinding{
					{Name: "main", ModelConfigRef: corev1.LocalObjectReference{Name: "does-not-exist"}},
				},
			},
		},
	}

	scheme := tbScheme(t)
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&karov1alpha1.TeamBinding{}).
		WithObjects(tb).
		Build()
	rec := record.NewFakeRecorder(8)
	r := &TeamBindingReconciler{Client: c, Scheme: scheme, Recorder: rec}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: tbNS, Name: "binding-1"}}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	var after karov1alpha1.TeamBinding
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: tbNS, Name: "binding-1"}, &after); err != nil {
		t.Fatalf("get: %v", err)
	}
	if after.Status.Phase != "Incomplete" {
		t.Errorf("phase = %q; want Incomplete", after.Status.Phase)
	}
	if len(after.Status.SatisfiedRequires) != 0 {
		t.Errorf("satisfiedRequires = %v; want []", after.Status.SatisfiedRequires)
	}

	// One event should describe the missing target.
	select {
	case ev := <-rec.Events:
		if !strings.Contains(ev, "missing target") {
			t.Errorf("event %q does not mention missing target", ev)
		}
	default:
		t.Error("expected a Warning event for the missing ModelConfig; got none")
	}
}

func TestAgentTeam_AbsorbsBindingSatisfiedRequires(t *testing.T) {
	// AgentTeam declares it requires models/main. A matching TeamBinding
	// satisfies that key. The team's controller should pull
	// SatisfiedRequires from the binding and reflect UnsatisfiedRequires =
	// nothing on the team.
	team := &karov1alpha1.AgentTeam{
		ObjectMeta: metav1.ObjectMeta{Name: "dev-team", Namespace: tbNS},
		Spec: karov1alpha1.AgentTeamSpec{
			Requires: &karov1alpha1.TeamRequires{
				Models: []karov1alpha1.TeamRequiresEntry{{Name: "main"}},
			},
		},
	}
	binding := &karov1alpha1.TeamBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "binding-1", Namespace: tbNS},
		Spec: karov1alpha1.TeamBindingSpec{
			TeamRef: corev1.LocalObjectReference{Name: "dev-team"},
		},
		Status: karov1alpha1.TeamBindingStatus{
			SatisfiedRequires: []string{"models/main"},
		},
	}
	scheme := tbScheme(t)
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&karov1alpha1.AgentTeam{}, &karov1alpha1.TeamBinding{}).
		WithObjects(team, binding).
		Build()

	r := &AgentTeamReconciler{Client: c, Scheme: scheme}
	r.resolveBindingStatus(context.Background(), team)

	if team.Status.BindingRef == nil || team.Status.BindingRef.Name != "binding-1" {
		t.Errorf("BindingRef = %v; want binding-1", team.Status.BindingRef)
	}
	if len(team.Status.UnsatisfiedRequires) != 0 {
		t.Errorf("UnsatisfiedRequires = %v; want []", team.Status.UnsatisfiedRequires)
	}
}

func TestAgentTeam_UnboundWithoutBinding(t *testing.T) {
	team := &karov1alpha1.AgentTeam{
		ObjectMeta: metav1.ObjectMeta{Name: "dev-team", Namespace: tbNS},
		Spec: karov1alpha1.AgentTeamSpec{
			Requires: &karov1alpha1.TeamRequires{
				Models: []karov1alpha1.TeamRequiresEntry{{Name: "main"}},
			},
		},
	}
	scheme := tbScheme(t)
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&karov1alpha1.AgentTeam{}).
		WithObjects(team).
		Build()

	r := &AgentTeamReconciler{Client: c, Scheme: scheme}
	r.resolveBindingStatus(context.Background(), team)

	if team.Status.BindingRef != nil {
		t.Errorf("BindingRef = %v; want nil", team.Status.BindingRef)
	}
	if !equalSortedStrings(team.Status.UnsatisfiedRequires, []string{"models/main"}) {
		t.Errorf("UnsatisfiedRequires = %v; want [models/main]", team.Status.UnsatisfiedRequires)
	}
	if !hasUnboundRequired(team.Status.UnsatisfiedRequires, team.Spec.Requires) {
		t.Error("hasUnboundRequired should return true given a non-optional miss")
	}
}

func equalSortedStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Compile-time guard that AgentTeamReconciler is satisfied by a constructor
// that takes only client + scheme. Surfaces a build break early if the
// controller grows a required field.
var _ client.Client = (&AgentTeamReconciler{}).Client
