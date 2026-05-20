// Tests covered:
//   - TestResolveTeamSkillBundle_Empty: nil team and team-with-no-skills
//     both return an empty slice. The dispatcher must treat the absence
//     of a team-skill bundle as "no prefix" rather than as an error so
//     existing teams (which don't set spec.skills) keep behaving the
//     same way after this change lands.
//   - TestResolveTeamSkillBundle_OrderByKind: an AgentTeam whose
//     spec.skills lists Skills in custom -> karpathy -> memory order
//     comes out of resolveTeamSkillBundle in defaults -> stack ->
//     behavior -> memory -> karpathy -> custom order. The fixed order
//     is what lets the team's CLAUDE.md-style bundle be a stable
//     project preamble even as new skills are added.
//   - TestResolveTeamSkillBundle_SkipsMissingAndEmpty: a missing Skill
//     name and a Skill with no inline body are both skipped silently
//     (warning events are emitted, but dispatch is not blocked).
//   - TestResolveSkillPrompt_TeamPrefixesCapability: the composed team
//     bundle is joined to the per-capability skill with
//     teamSkillSeparator. This is the end-to-end shape the harness
//     sees on the mailbox.
//
// Not covered:
//   - ConfigMap-backed Skill prompts. The dispatcher does not resolve
//     them on the hot path today (warning event + skip is the documented
//     behaviour); a future PR that adds a ConfigMap lister to the
//     dispatcher should add a test here.

package controller

import (
	"context"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	karov1alpha1 "github.com/joe2far/karo/api/v1alpha1"
)

func skillComposeScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	if err := karov1alpha1.AddToScheme(s); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	if err := corev1.AddToScheme(s); err != nil {
		t.Fatalf("core scheme: %v", err)
	}
	return s
}

// skillTestNS is the single fixture namespace used across these tests --
// the dispatcher namespace and the Skill / AgentTeam namespaces all
// have to match for the resolver's same-namespace List+Get to find
// anything.
const skillTestNS = "ns"

func newSkill(name, body string, kind karov1alpha1.SkillKind) *karov1alpha1.Skill {
	return &karov1alpha1.Skill{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: skillTestNS},
		Spec: karov1alpha1.SkillSpec{
			Kind:   kind,
			Prompt: karov1alpha1.SystemPromptConfig{Inline: body},
		},
	}
}

func TestResolveTeamSkillBundle_Empty(t *testing.T) {
	scheme := skillComposeScheme(t)
	c := fake.NewClientBuilder().WithScheme(scheme).Build()
	r := &DispatcherReconciler{Client: c, Scheme: scheme, Recorder: record.NewFakeRecorder(8)}
	d := &karov1alpha1.Dispatcher{ObjectMeta: metav1.ObjectMeta{Name: "disp", Namespace: "ns"}}

	if got := r.resolveTeamSkillBundle(context.Background(), d, nil); len(got) != 0 {
		t.Errorf("nil team: want empty, got %v", got)
	}
	team := &karov1alpha1.AgentTeam{ObjectMeta: metav1.ObjectMeta{Name: "t", Namespace: "ns"}}
	if got := r.resolveTeamSkillBundle(context.Background(), d, team); len(got) != 0 {
		t.Errorf("team with no skills: want empty, got %v", got)
	}
}

func TestResolveTeamSkillBundle_OrderByKind(t *testing.T) {
	scheme := skillComposeScheme(t)
	ns := skillTestNS

	skills := []*karov1alpha1.Skill{
		newSkill("zeta", "CUSTOM-BODY", karov1alpha1.SkillKindCustom),
		newSkill("alpha", "KARPATHY-BODY", karov1alpha1.SkillKindKarpathy),
		newSkill("middle", "MEMORY-BODY", karov1alpha1.SkillKindMemory),
		newSkill("first", "DEFAULTS-BODY", karov1alpha1.SkillKindDefaults),
		newSkill("second", "STACK-BODY", karov1alpha1.SkillKindStack),
		newSkill("third", "BEHAVIOR-BODY", karov1alpha1.SkillKindBehavior),
	}
	objs := make([]runtime.Object, 0, len(skills))
	for _, s := range skills {
		objs = append(objs, s)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(objs...).Build()
	r := &DispatcherReconciler{Client: c, Scheme: scheme, Recorder: record.NewFakeRecorder(8)}

	// Deliberately scrambled list order on the team -- the resolver
	// must sort by Skill.spec.kind, not by list position.
	team := &karov1alpha1.AgentTeam{
		ObjectMeta: metav1.ObjectMeta{Name: "team", Namespace: ns},
		Spec: karov1alpha1.AgentTeamSpec{
			Skills: []corev1.LocalObjectReference{
				{Name: "zeta"},
				{Name: "alpha"},
				{Name: "middle"},
				{Name: "third"},
				{Name: "first"},
				{Name: "second"},
			},
		},
	}
	d := &karov1alpha1.Dispatcher{ObjectMeta: metav1.ObjectMeta{Name: "disp", Namespace: ns}}

	got := r.resolveTeamSkillBundle(context.Background(), d, team)
	want := []string{"DEFAULTS-BODY", "STACK-BODY", "BEHAVIOR-BODY", "MEMORY-BODY", "KARPATHY-BODY", "CUSTOM-BODY"}
	if len(got) != len(want) {
		t.Fatalf("len(got)=%d want %d (got=%v)", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("position %d: got %q want %q", i, got[i], want[i])
		}
	}
}

func TestResolveTeamSkillBundle_SkipsMissingAndEmpty(t *testing.T) {
	scheme := skillComposeScheme(t)
	ns := skillTestNS
	good := newSkill("good", "GOOD", karov1alpha1.SkillKindDefaults)
	// Empty inline body should be skipped (configMapRef resolution is
	// not implemented for team skills yet).
	empty := &karov1alpha1.Skill{
		ObjectMeta: metav1.ObjectMeta{Name: "empty", Namespace: ns},
		Spec:       karov1alpha1.SkillSpec{Kind: karov1alpha1.SkillKindStack},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(good, empty).Build()
	r := &DispatcherReconciler{Client: c, Scheme: scheme, Recorder: record.NewFakeRecorder(8)}

	team := &karov1alpha1.AgentTeam{
		ObjectMeta: metav1.ObjectMeta{Name: "team", Namespace: ns},
		Spec: karov1alpha1.AgentTeamSpec{
			Skills: []corev1.LocalObjectReference{
				{Name: "good"},
				{Name: "missing"},
				{Name: "empty"},
			},
		},
	}
	d := &karov1alpha1.Dispatcher{ObjectMeta: metav1.ObjectMeta{Name: "disp", Namespace: ns}}

	got := r.resolveTeamSkillBundle(context.Background(), d, team)
	if len(got) != 1 || got[0] != "GOOD" {
		t.Errorf("want only [GOOD], got %v", got)
	}
}

func TestResolveSkillPrompt_TeamPrefixesCapability(t *testing.T) {
	scheme := skillComposeScheme(t)
	ns := skillTestNS
	teamSkill := newSkill("ts", "TEAM-DEFAULT", karov1alpha1.SkillKindDefaults)
	capSkill := newSkill("cs", "CAP-SKILL", karov1alpha1.SkillKindCustom)
	c := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(teamSkill, capSkill).Build()
	r := &DispatcherReconciler{Client: c, Scheme: scheme, Recorder: record.NewFakeRecorder(8)}

	team := &karov1alpha1.AgentTeam{
		ObjectMeta: metav1.ObjectMeta{Name: "team", Namespace: ns},
		Spec: karov1alpha1.AgentTeamSpec{
			Skills: []corev1.LocalObjectReference{{Name: "ts"}},
		},
	}
	agent := &karov1alpha1.AgentSpec{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: ns},
		Spec: karov1alpha1.AgentSpecSpec{
			Capabilities: []karov1alpha1.AgentCapability{
				{Name: "review", SkillRef: &corev1.LocalObjectReference{Name: "cs"}},
			},
		},
	}
	d := &karov1alpha1.Dispatcher{ObjectMeta: metav1.ObjectMeta{Name: "disp", Namespace: ns}}
	task := karov1alpha1.Task{ID: "t1", Type: "review"}

	got := r.resolveSkillPrompt(context.Background(), d, agent, team, task)
	if !strings.HasPrefix(got, "TEAM-DEFAULT") {
		t.Errorf("expected team prefix, got %q", got)
	}
	if !strings.HasSuffix(got, "CAP-SKILL") {
		t.Errorf("expected capability suffix, got %q", got)
	}
	if !strings.Contains(got, teamSkillSeparator) {
		t.Errorf("expected separator %q between blocks, got %q", teamSkillSeparator, got)
	}
}
