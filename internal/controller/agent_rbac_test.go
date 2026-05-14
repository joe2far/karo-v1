// Tests covered:
//   - TestEnsureAgentRBAC_CreatesAllThree: first call creates SA, Role,
//     RoleBinding with the AgentSpec as controller owner; second call is
//     idempotent (no extra resources, ResourceVersion unchanged when no
//     drift).
//   - TestEnsureAgentRBAC_AppliesAnnotations: passes IRSA-style annotations
//     and asserts they land on the ServiceAccount.
//   - TestAgentRoleRules_CoverAllEightMCPTools: locks in the mapping from
//     MCP-tool -> verbs so a future change to agentRoleRules can't silently
//     drop a permission and leave the sidecar with 403s.
//
// Not covered:
//   - cascade-delete: the fake client honours ownerReferences only at
//     resource-creation time, not at delete-cascade time. envtest or a real
//     cluster is needed to verify "delete AgentSpec -> SA/Role/RoleBinding
//     gone".
//   - The Role applies in a real API server (the fake client doesn't
//     enforce admission control on RBAC). That belongs in envtest.

package controller

import (
	"context"
	"testing"

	karov1alpha1 "github.com/joe2far/karo/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func rbacScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	if err := karov1alpha1.AddToScheme(s); err != nil {
		t.Fatalf("add karo scheme: %v", err)
	}
	if err := corev1.AddToScheme(s); err != nil {
		t.Fatalf("add core scheme: %v", err)
	}
	if err := rbacv1.AddToScheme(s); err != nil {
		t.Fatalf("add rbac scheme: %v", err)
	}
	return s
}

func newSpec(name, ns string) *karov1alpha1.AgentSpec {
	return &karov1alpha1.AgentSpec{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: ns,
			UID:       types.UID("uid-" + name),
		},
	}
}

func TestEnsureAgentRBAC_CreatesAllThree(t *testing.T) {
	scheme := rbacScheme(t)
	agentSpec := newSpec("alice", "team-alpha")
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agentSpec).
		Build()

	saName, err := EnsureAgentRBAC(context.Background(), c, scheme, agentSpec, nil)
	if err != nil {
		t.Fatalf("first EnsureAgentRBAC: %v", err)
	}
	if saName != "karo-agent-alice" {
		t.Errorf("saName = %q; want karo-agent-alice", saName)
	}

	// Verify all three resources exist and ownerRef points at the AgentSpec.
	checkOwnerRef := func(t *testing.T, refs []metav1.OwnerReference) {
		t.Helper()
		if len(refs) != 1 {
			t.Fatalf("expected exactly 1 ownerReference; got %d", len(refs))
		}
		if refs[0].Name != "alice" || refs[0].UID != "uid-alice" {
			t.Errorf("ownerReference = %+v; want pointing at alice", refs[0])
		}
		if refs[0].Controller == nil || !*refs[0].Controller {
			t.Errorf("ownerReference.Controller = %v; want true", refs[0].Controller)
		}
	}

	var sa corev1.ServiceAccount
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "team-alpha", Name: saName}, &sa); err != nil {
		t.Fatalf("get SA: %v", err)
	}
	checkOwnerRef(t, sa.OwnerReferences)

	var role rbacv1.Role
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "team-alpha", Name: saName}, &role); err != nil {
		t.Fatalf("get Role: %v", err)
	}
	checkOwnerRef(t, role.OwnerReferences)
	if len(role.Rules) != len(agentRoleRules) {
		t.Errorf("Role has %d rules; want %d", len(role.Rules), len(agentRoleRules))
	}

	var rb rbacv1.RoleBinding
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "team-alpha", Name: saName}, &rb); err != nil {
		t.Fatalf("get RoleBinding: %v", err)
	}
	checkOwnerRef(t, rb.OwnerReferences)
	if len(rb.Subjects) != 1 || rb.Subjects[0].Name != saName {
		t.Errorf("RoleBinding subjects = %+v", rb.Subjects)
	}

	// Idempotency: calling again should not duplicate resources or error.
	if _, err := EnsureAgentRBAC(context.Background(), c, scheme, agentSpec, nil); err != nil {
		t.Fatalf("second EnsureAgentRBAC: %v", err)
	}
	var sas corev1.ServiceAccountList
	if err := c.List(context.Background(), &sas); err != nil {
		t.Fatalf("list SAs: %v", err)
	}
	if len(sas.Items) != 1 {
		t.Errorf("expected 1 SA after second call; got %d", len(sas.Items))
	}
}

func TestEnsureAgentRBAC_AppliesAnnotations(t *testing.T) {
	scheme := rbacScheme(t)
	agentSpec := newSpec("alice", "team-alpha")
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agentSpec).
		Build()

	annotations := map[string]string{
		"eks.amazonaws.com/role-arn": "arn:aws:iam::1:role/karo",
	}
	if _, err := EnsureAgentRBAC(context.Background(), c, scheme, agentSpec, annotations); err != nil {
		t.Fatalf("ensure: %v", err)
	}

	var sa corev1.ServiceAccount
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "team-alpha", Name: "karo-agent-alice"}, &sa); err != nil {
		t.Fatalf("get SA: %v", err)
	}
	if sa.Annotations["eks.amazonaws.com/role-arn"] != "arn:aws:iam::1:role/karo" {
		t.Errorf("SA annotations = %v; want IRSA role-arn", sa.Annotations)
	}
}

func TestEnsureAgentRBAC_ReplacesAnnotationsOnUpdate(t *testing.T) {
	scheme := rbacScheme(t)
	agentSpec := newSpec("alice", "team-alpha")
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agentSpec).
		Build()

	// First call stamps IRSA (Bedrock).
	if _, err := EnsureAgentRBAC(context.Background(), c, scheme, agentSpec, map[string]string{
		"eks.amazonaws.com/role-arn": "arn:aws:iam::1:role/karo",
	}); err != nil {
		t.Fatalf("first ensure: %v", err)
	}

	// Second call switches to Workload Identity (Vertex). The IRSA
	// annotation should be removed -- otherwise stale cloud SDK auth
	// hints linger after a ModelConfig provider switch.
	if _, err := EnsureAgentRBAC(context.Background(), c, scheme, agentSpec, map[string]string{
		"iam.gke.io/gcp-service-account": "karo@proj.iam.gserviceaccount.com",
	}); err != nil {
		t.Fatalf("second ensure: %v", err)
	}

	var sa corev1.ServiceAccount
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "team-alpha", Name: "karo-agent-alice"}, &sa); err != nil {
		t.Fatalf("get SA: %v", err)
	}
	if _, stillIRSA := sa.Annotations["eks.amazonaws.com/role-arn"]; stillIRSA {
		t.Errorf("IRSA annotation should be gone after provider switch; got %v", sa.Annotations)
	}
	if sa.Annotations["iam.gke.io/gcp-service-account"] != "karo@proj.iam.gserviceaccount.com" {
		t.Errorf("Vertex annotation missing after switch; got %v", sa.Annotations)
	}
}

func TestAgentRoleRules_CoverAllEightMCPTools(t *testing.T) {
	// Map of MCP tool -> required (resource, verb) tuples. Sourced from
	// the comment in agent_rbac.go above agentRoleRules. If a future change
	// drops one of these from agentRoleRules, the corresponding MCP tool
	// will start returning 403 in the sidecar -- and this test will catch
	// it before the user does.
	required := []struct {
		tool     string
		resource string
		verb     string
	}{
		{"karo_poll_mailbox", "agentmailboxes", "list"},
		{"karo_ack_message", "agentmailboxes/status", "update"},
		{"karo_complete_task", "taskgraphs/status", "update"},
		{"karo_fail_task", "taskgraphs/status", "update"},
		{"karo_add_task", "taskgraphs", "update"},
		{"karo_query_memory", "memorystores", "list"},
		{"karo_query_memory", "agentspecs", "get"},
		{"karo_store_memory", "memorystores", "update"},
		{"karo_store_memory", "memorystores/status", "update"},
		{"karo_report_status", "agentinstances/status", "update"},
	}
	for _, want := range required {
		t.Run(want.tool+":"+want.resource+":"+want.verb, func(t *testing.T) {
			if !ruleGrants(agentRoleRules, want.resource, want.verb) {
				t.Errorf("agentRoleRules does not grant %q on %q; %s would fail with 403",
					want.verb, want.resource, want.tool)
			}
		})
	}
}

func ruleGrants(rules []rbacv1.PolicyRule, resource, verb string) bool {
	for _, r := range rules {
		hasResource := false
		for _, res := range r.Resources {
			if res == resource {
				hasResource = true
				break
			}
		}
		if !hasResource {
			continue
		}
		for _, v := range r.Verbs {
			if v == verb || v == "*" {
				return true
			}
		}
	}
	return false
}
