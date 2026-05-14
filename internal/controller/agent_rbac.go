package controller

import (
	"context"
	"fmt"

	karov1alpha1 "github.com/joe2far/karo/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

// AgentSAName is the ServiceAccount the operator creates per AgentSpec for
// its agent pods. The agent pod uses this SA's token (mounted by Kubernetes
// at /var/run/secrets/kubernetes.io/serviceaccount/) to authenticate the
// agent-runtime-mcp sidecar to the API server. The verbs granted to this
// SA are exactly what the 8 MCP tools need to perform their CRD operations.
//
// Naming is deterministic so we can update in place and so the owner-ref
// cascade cleans up correctly when the AgentSpec is deleted.
func AgentSAName(agentSpec string) string {
	return "karo-agent-" + agentSpec
}

// agentRoleRules are the verbs the agent-runtime-mcp sidecar needs to perform
// the 8 MCP tools against KARO CRDs in its own namespace. The set is the
// minimal sum of:
//
//	karo_poll_mailbox    -> agentmailboxes (read)
//	karo_ack_message     -> agentmailboxes/status (write)
//	karo_complete_task   -> taskgraphs/status (write)
//	karo_fail_task       -> taskgraphs/status (write)
//	karo_add_task        -> taskgraphs (read+write spec)
//	karo_query_memory    -> memorystores (read), agentspecs (read for binding)
//	karo_store_memory    -> memorystores (write annotations + status)
//	karo_report_status   -> agentinstances/status (write)
//
// Nothing here is cluster-scoped; everything stays inside the agent's
// namespace.
var agentRoleRules = []rbacv1.PolicyRule{
	{
		APIGroups: []string{"karo.dev"},
		Resources: []string{"agentmailboxes"},
		Verbs:     []string{"get", "list", "watch"},
	},
	{
		APIGroups: []string{"karo.dev"},
		Resources: []string{"agentmailboxes/status"},
		Verbs:     []string{"get", "update", "patch"},
	},
	{
		APIGroups: []string{"karo.dev"},
		Resources: []string{"taskgraphs"},
		Verbs:     []string{"get", "list", "watch", "update", "patch"},
	},
	{
		APIGroups: []string{"karo.dev"},
		Resources: []string{"taskgraphs/status"},
		Verbs:     []string{"get", "update", "patch"},
	},
	{
		APIGroups: []string{"karo.dev"},
		Resources: []string{"agentinstances"},
		Verbs:     []string{"get", "list", "watch"},
	},
	{
		APIGroups: []string{"karo.dev"},
		Resources: []string{"agentinstances/status"},
		Verbs:     []string{"get", "update", "patch"},
	},
	{
		APIGroups: []string{"karo.dev"},
		Resources: []string{"memorystores"},
		// query_memory + store_memory both need read+write access; memories
		// are stored as annotations on the MemoryStore CR by the current
		// implementation (annotation-based, not vector-backed).
		Verbs: []string{"get", "list", "watch", "update", "patch"},
	},
	{
		APIGroups: []string{"karo.dev"},
		Resources: []string{"memorystores/status"},
		Verbs:     []string{"get", "update", "patch"},
	},
	{
		APIGroups: []string{"karo.dev"},
		Resources: []string{"agentspecs"},
		// Needed when query_memory looks up the bound MemoryStore via the
		// agent's AgentSpec.
		Verbs: []string{"get", "list", "watch"},
	},
}

// EnsureAgentRBAC creates or updates the ServiceAccount, Role, and RoleBinding
// the agent-runtime-mcp sidecar needs to call the MCP tools against KARO CRDs.
// Resources are owned by the AgentSpec so they cascade-delete when the
// AgentSpec is deleted.
//
// saAnnotations is the per-provider annotation set (IRSA for Bedrock,
// Workload Identity for Vertex) that the AgentInstance reconciler computes
// from the resolved ModelConfig. We apply them to the SA so cloud SDKs in
// the agent container can exchange the projected token for cloud credentials.
//
// Returns the SA name so callers can stamp it onto pod specs.
func EnsureAgentRBAC(ctx context.Context, c client.Client, scheme *runtime.Scheme, agentSpec *karov1alpha1.AgentSpec, saAnnotations map[string]string) (string, error) {
	saName := AgentSAName(agentSpec.Name)
	labels := map[string]string{
		"app.kubernetes.io/managed-by": "karo-operator",
		"karo.dev/agent-spec":          agentSpec.Name,
	}

	sa := &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{
			Name:        saName,
			Namespace:   agentSpec.Namespace,
			Labels:      labels,
			Annotations: saAnnotations,
		},
	}
	if err := upsert(ctx, c, scheme, agentSpec, sa, func() {
		sa.Labels = labels
		// Replace annotations on every reconcile so a ModelConfig switch
		// (e.g. Bedrock -> Vertex) cleanly removes the stale annotation.
		sa.Annotations = saAnnotations
	}); err != nil {
		return "", fmt.Errorf("ensure ServiceAccount %s/%s: %w", agentSpec.Namespace, saName, err)
	}

	role := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{
			Name:      saName,
			Namespace: agentSpec.Namespace,
			Labels:    labels,
		},
		Rules: agentRoleRules,
	}
	if err := upsert(ctx, c, scheme, agentSpec, role, func() {
		role.Labels = labels
		role.Rules = agentRoleRules
	}); err != nil {
		return "", fmt.Errorf("ensure Role %s/%s: %w", agentSpec.Namespace, saName, err)
	}

	rb := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:      saName,
			Namespace: agentSpec.Namespace,
			Labels:    labels,
		},
		RoleRef: rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "Role",
			Name:     saName,
		},
		Subjects: []rbacv1.Subject{{
			Kind:      rbacv1.ServiceAccountKind,
			Name:      saName,
			Namespace: agentSpec.Namespace,
		}},
	}
	if err := upsert(ctx, c, scheme, agentSpec, rb, func() {
		rb.Labels = labels
		rb.RoleRef = rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "Role",
			Name:     saName,
		}
		rb.Subjects = []rbacv1.Subject{{
			Kind:      rbacv1.ServiceAccountKind,
			Name:      saName,
			Namespace: agentSpec.Namespace,
		}}
	}); err != nil {
		return "", fmt.Errorf("ensure RoleBinding %s/%s: %w", agentSpec.Namespace, saName, err)
	}

	return saName, nil
}

// upsert is a small Get-or-Create helper that sets the AgentSpec as the
// controller-owner of the resource. On update it re-applies the mutate fn so
// caller-controlled fields (labels, rules, subjects) stay in sync with the
// desired state without clobbering server-managed fields.
func upsert(ctx context.Context, c client.Client, scheme *runtime.Scheme, owner *karov1alpha1.AgentSpec, obj client.Object, mutate func()) error {
	key := types.NamespacedName{Namespace: obj.GetNamespace(), Name: obj.GetName()}
	existing := obj.DeepCopyObject().(client.Object)
	if err := c.Get(ctx, key, existing); err != nil {
		if !errors.IsNotFound(err) {
			return err
		}
		if err := controllerutil.SetControllerReference(owner, obj, scheme); err != nil {
			return fmt.Errorf("set owner ref: %w", err)
		}
		return c.Create(ctx, obj)
	}

	// Object exists: copy ResourceVersion + apply caller's desired-state mutate
	// to the existing object and write it back.
	obj.SetResourceVersion(existing.GetResourceVersion())
	obj.SetUID(existing.GetUID())
	// Preserve owner refs that may already exist (e.g. previous controller-set).
	if refs := existing.GetOwnerReferences(); len(refs) > 0 {
		obj.SetOwnerReferences(refs)
	}
	if err := controllerutil.SetControllerReference(owner, obj, scheme); err != nil {
		return fmt.Errorf("set owner ref: %w", err)
	}
	mutate()
	return c.Update(ctx, obj)
}
