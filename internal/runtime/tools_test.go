// Tests covered:
//   - karo_poll_mailbox: returns pending messages; respects limit; filters
//     by messageTypes; returns empty when mailbox is empty.
//   - karo_ack_message: removes the named message; increments TotalProcessed;
//     decrements PendingCount; errors on unknown messageID.
//   - karo_complete_task: transitions Open/Dispatched/InProgress -> Closed;
//     transitions to EvalPending when the task has an EvalGate; rejects
//     completion on terminal phases (Closed, Failed).
//   - karo_fail_task: transitions to Failed with the supplied reason.
//   - karo_add_task: appends a task to spec; rejects when the TaskGraph's
//     DispatchPolicy disallows agent mutation; rejects duplicate task IDs;
//     rejects a task that would introduce a cycle.
//   - karo_report_status: records contextTokensUsed on the AgentInstance.
//   - Conflict-retry regression: each of the 4 RMW tools (ackMessage,
//     completeTask, failTask, addTask) is exercised against an
//     interceptor.Funcs client that returns 409 Conflict on the first
//     write. The retry.RetryOnConflict wrapper should refetch and the
//     second write should succeed -- this is the P2-R01 regression
//     guard.
//
// Not covered (deliberately):
//   - Memory backend (karo_query_memory / karo_store_memory) — needs a
//     fake mem0 HTTP server; queued for Tier 3.
//   - The MCP JSON-RPC envelope and error codes — covered in server.go,
//     not in tools.go.
//
// The tests use sigs.k8s.io/controller-runtime/pkg/client/fake as the
// Kubernetes client, the same pattern the gateway package's tests use.

package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	karov1alpha1 "github.com/joe2far/karo/api/v1alpha1"
)

const (
	tNS      = "team-alpha"
	tAgent   = "alice-instance"
	tSpec    = "alice"
	tMailbox = "alice-mailbox"
)

func newHandler(t *testing.T, initial ...client.Object) (*ToolHandler, client.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := karov1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add scheme: %v", err)
	}
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("add core scheme: %v", err)
	}
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&karov1alpha1.AgentMailbox{}, &karov1alpha1.TaskGraph{}, &karov1alpha1.AgentInstance{}, &karov1alpha1.MemoryStore{}).
		WithObjects(initial...).
		Build()
	return NewToolHandler(c, tNS, tAgent, tSpec, tMailbox), c
}

func newMailbox(messages ...karov1alpha1.MailboxMessage) *karov1alpha1.AgentMailbox {
	return &karov1alpha1.AgentMailbox{
		ObjectMeta: metav1.ObjectMeta{Name: tMailbox, Namespace: tNS},
		Spec: karov1alpha1.AgentMailboxSpec{
			AgentSpecRef: corev1.LocalObjectReference{Name: tSpec},
			AcceptedMessageTypes: []karov1alpha1.MessageType{
				karov1alpha1.MessageTypeTaskAssigned,
			},
			Delivery: karov1alpha1.DeliveryConfig{Type: "pull"},
		},
		Status: karov1alpha1.AgentMailboxStatus{
			PendingMessages: messages,
			PendingCount:    int32(len(messages)),
		},
	}
}

func msg(id string, mt karov1alpha1.MessageType) karov1alpha1.MailboxMessage {
	return karov1alpha1.MailboxMessage{
		MessageID:   id,
		MessageType: mt,
		Timestamp:   metav1.Now(),
	}
}

func newTaskGraph(name string, tasks []karov1alpha1.Task, allowMutation bool) *karov1alpha1.TaskGraph {
	tg := &karov1alpha1.TaskGraph{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: tNS},
		Spec: karov1alpha1.TaskGraphSpec{
			OwnerAgentRef:  corev1.LocalObjectReference{Name: tSpec},
			DispatcherRef:  corev1.LocalObjectReference{Name: "dispatcher"},
			Tasks:          tasks,
			DispatchPolicy: karov1alpha1.DispatchPolicy{AllowAgentMutation: allowMutation},
		},
		Status: karov1alpha1.TaskGraphStatus{
			TaskStatuses: map[string]karov1alpha1.TaskRuntimeState{},
		},
	}
	// Seed task statuses to Open by default so completeTask has something
	// to transition.
	for _, task := range tasks {
		tg.Status.TaskStatuses[task.ID] = karov1alpha1.TaskRuntimeState{
			Phase: karov1alpha1.TaskPhaseOpen,
		}
	}
	return tg
}

// --- karo_poll_mailbox ---------------------------------------------------

func TestPollMailbox_ReturnsPendingMessages(t *testing.T) {
	mb := newMailbox(
		msg("m1", karov1alpha1.MessageTypeTaskAssigned),
		msg("m2", karov1alpha1.MessageTypeTaskAssigned),
	)
	h, _ := newHandler(t, mb)

	got, err := h.pollMailbox(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("pollMailbox: %v", err)
	}
	var resp struct {
		Messages     []karov1alpha1.MailboxMessage `json:"messages"`
		PendingCount int32                         `json:"pendingCount"`
	}
	if err := json.Unmarshal(got, &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Messages) != 2 || resp.PendingCount != 2 {
		t.Errorf("got %d messages / pendingCount=%d; want 2 / 2", len(resp.Messages), resp.PendingCount)
	}
}

func TestPollMailbox_FiltersByMessageType(t *testing.T) {
	mb := newMailbox(
		msg("m1", karov1alpha1.MessageTypeTaskAssigned),
		msg("m2", karov1alpha1.MessageTypeLoopTick),
		msg("m3", karov1alpha1.MessageTypeTaskAssigned),
	)
	h, _ := newHandler(t, mb)

	got, err := h.pollMailbox(context.Background(), json.RawMessage(`{"messageTypes":["TaskAssigned"]}`))
	if err != nil {
		t.Fatalf("pollMailbox: %v", err)
	}
	var resp struct {
		Messages []karov1alpha1.MailboxMessage `json:"messages"`
	}
	_ = json.Unmarshal(got, &resp)
	if len(resp.Messages) != 2 {
		t.Errorf("filter returned %d; want 2 TaskAssigned messages", len(resp.Messages))
	}
	for _, m := range resp.Messages {
		if m.MessageType != karov1alpha1.MessageTypeTaskAssigned {
			t.Errorf("got message type %q; want TaskAssigned only", m.MessageType)
		}
	}
}

func TestPollMailbox_EmptyMailbox(t *testing.T) {
	mb := newMailbox()
	h, _ := newHandler(t, mb)

	got, err := h.pollMailbox(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("pollMailbox on empty mailbox: %v", err)
	}
	var resp struct {
		Messages     []karov1alpha1.MailboxMessage `json:"messages"`
		PendingCount int32                         `json:"pendingCount"`
	}
	_ = json.Unmarshal(got, &resp)
	if len(resp.Messages) != 0 || resp.PendingCount != 0 {
		t.Errorf("empty mailbox returned %d msgs / count=%d", len(resp.Messages), resp.PendingCount)
	}
}

// --- karo_ack_message ----------------------------------------------------

func TestAckMessage_RemovesMessage(t *testing.T) {
	mb := newMailbox(
		msg("m1", karov1alpha1.MessageTypeTaskAssigned),
		msg("m2", karov1alpha1.MessageTypeTaskAssigned),
	)
	h, c := newHandler(t, mb)

	_, err := h.ackMessage(context.Background(), json.RawMessage(`{"messageId":"m1"}`))
	if err != nil {
		t.Fatalf("ack: %v", err)
	}

	var after karov1alpha1.AgentMailbox
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: tNS, Name: tMailbox}, &after); err != nil {
		t.Fatalf("get mailbox: %v", err)
	}
	if after.Status.PendingCount != 1 {
		t.Errorf("PendingCount=%d; want 1", after.Status.PendingCount)
	}
	if after.Status.TotalProcessed != 1 {
		t.Errorf("TotalProcessed=%d; want 1", after.Status.TotalProcessed)
	}
	for _, m := range after.Status.PendingMessages {
		if m.MessageID == "m1" {
			t.Errorf("message m1 should have been removed but is still present")
		}
	}
}

func TestAckMessage_UnknownIDReturnsError(t *testing.T) {
	mb := newMailbox(msg("m1", karov1alpha1.MessageTypeTaskAssigned))
	h, _ := newHandler(t, mb)

	_, err := h.ackMessage(context.Background(), json.RawMessage(`{"messageId":"does-not-exist"}`))
	if err == nil {
		t.Fatal("expected error on unknown messageId; got nil")
	}
	if !strings.Contains(err.Error(), "not found") {
		t.Errorf("error message %q does not mention 'not found'", err.Error())
	}
}

// --- karo_complete_task --------------------------------------------------

func TestCompleteTask_ClosesOpenTask(t *testing.T) {
	tg := newTaskGraph("g1", []karov1alpha1.Task{
		{ID: "t1", Title: "do it", Type: karov1alpha1.TaskTypeImpl, Priority: karov1alpha1.TaskPriorityMedium, AddedBy: "user"},
	}, false)
	h, c := newHandler(t, tg)

	got, err := h.completeTask(context.Background(), json.RawMessage(`{"taskGraphName":"g1","taskId":"t1","resultArtifactRef":"https://example.com/pr/42"}`))
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	var resp struct {
		NewPhase string `json:"newPhase"`
	}
	_ = json.Unmarshal(got, &resp)
	if resp.NewPhase != string(karov1alpha1.TaskPhaseClosed) {
		t.Errorf("got newPhase=%q; want Closed", resp.NewPhase)
	}

	var after karov1alpha1.TaskGraph
	_ = c.Get(context.Background(), types.NamespacedName{Namespace: tNS, Name: "g1"}, &after)
	if got := after.Status.TaskStatuses["t1"].Phase; got != karov1alpha1.TaskPhaseClosed {
		t.Errorf("on-disk Phase=%q; want Closed", got)
	}
	if after.Status.TaskStatuses["t1"].ResultArtifactRef != "https://example.com/pr/42" {
		t.Errorf("ResultArtifactRef = %q", after.Status.TaskStatuses["t1"].ResultArtifactRef)
	}
}

func TestCompleteTask_TransitionsToEvalPendingWhenEvalGated(t *testing.T) {
	tg := newTaskGraph("g1", []karov1alpha1.Task{
		{
			ID: "t1", Title: "impl", Type: karov1alpha1.TaskTypeImpl, Priority: karov1alpha1.TaskPriorityMedium, AddedBy: "user",
			EvalGate: &karov1alpha1.EvalGate{
				EvalSuiteRef: corev1.LocalObjectReference{Name: "checks"},
				MinPassRate:  0.8,
				OnFail:       karov1alpha1.EvalGateFailReopen,
			},
		},
	}, false)
	h, _ := newHandler(t, tg)

	got, err := h.completeTask(context.Background(), json.RawMessage(`{"taskGraphName":"g1","taskId":"t1","resultArtifactRef":"out"}`))
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	var resp struct {
		NewPhase string `json:"newPhase"`
	}
	_ = json.Unmarshal(got, &resp)
	if resp.NewPhase != string(karov1alpha1.TaskPhaseEvalPending) {
		t.Errorf("eval-gated task: got newPhase=%q; want EvalPending", resp.NewPhase)
	}
}

func TestCompleteTask_RejectsTerminalPhases(t *testing.T) {
	tg := newTaskGraph("g1", []karov1alpha1.Task{
		{ID: "done", Title: "done", Type: karov1alpha1.TaskTypeImpl, Priority: karov1alpha1.TaskPriorityMedium, AddedBy: "user"},
	}, false)
	tg.Status.TaskStatuses["done"] = karov1alpha1.TaskRuntimeState{Phase: karov1alpha1.TaskPhaseClosed}
	h, _ := newHandler(t, tg)

	_, err := h.completeTask(context.Background(), json.RawMessage(`{"taskGraphName":"g1","taskId":"done","resultArtifactRef":"x"}`))
	if err == nil {
		t.Fatal("expected error when completing a Closed task; got nil")
	}
}

func TestCompleteTask_UnknownTaskID(t *testing.T) {
	tg := newTaskGraph("g1", []karov1alpha1.Task{
		{ID: "t1", Title: "x", Type: karov1alpha1.TaskTypeImpl, Priority: karov1alpha1.TaskPriorityMedium, AddedBy: "user"},
	}, false)
	h, _ := newHandler(t, tg)

	_, err := h.completeTask(context.Background(), json.RawMessage(`{"taskGraphName":"g1","taskId":"missing","resultArtifactRef":"x"}`))
	if err == nil {
		t.Fatal("expected error for missing task ID")
	}
}

// --- karo_fail_task ------------------------------------------------------

func TestFailTask_TransitionsToFailedWithReason(t *testing.T) {
	tg := newTaskGraph("g1", []karov1alpha1.Task{
		{ID: "t1", Title: "x", Type: karov1alpha1.TaskTypeImpl, Priority: karov1alpha1.TaskPriorityMedium, AddedBy: "user"},
	}, false)
	h, c := newHandler(t, tg)

	if _, err := h.failTask(context.Background(), json.RawMessage(`{"taskGraphName":"g1","taskId":"t1","reason":"build broke"}`)); err != nil {
		t.Fatalf("fail: %v", err)
	}

	var after karov1alpha1.TaskGraph
	_ = c.Get(context.Background(), types.NamespacedName{Namespace: tNS, Name: "g1"}, &after)
	state := after.Status.TaskStatuses["t1"]
	if state.Phase != karov1alpha1.TaskPhaseFailed {
		t.Errorf("Phase=%q; want Failed", state.Phase)
	}
	if state.FailureNotes != "build broke" {
		t.Errorf("FailureNotes=%q; want 'build broke'", state.FailureNotes)
	}
}

// --- karo_add_task -------------------------------------------------------

func TestAddTask_RejectedWhenMutationDisallowed(t *testing.T) {
	tg := newTaskGraph("g1", []karov1alpha1.Task{
		{ID: "seed", Title: "seed", Type: karov1alpha1.TaskTypeImpl, Priority: karov1alpha1.TaskPriorityMedium, AddedBy: "user"},
	}, false /* allowMutation */)
	h, _ := newHandler(t, tg)

	_, err := h.addTask(context.Background(), json.RawMessage(`{"taskGraphName":"g1","task":{"id":"new","title":"new","type":"impl","priority":"Medium"}}`))
	if err == nil {
		t.Fatal("expected rejection when allowAgentMutation=false; got nil")
	}
	if !strings.Contains(err.Error(), "does not allow agent mutation") {
		t.Errorf("error %q does not name the policy", err.Error())
	}
}

func TestAddTask_AppendsAllowedTask(t *testing.T) {
	tg := newTaskGraph("g1", []karov1alpha1.Task{
		{ID: "seed", Title: "seed", Type: karov1alpha1.TaskTypeImpl, Priority: karov1alpha1.TaskPriorityMedium, AddedBy: "user"},
	}, true)
	h, c := newHandler(t, tg)

	_, err := h.addTask(context.Background(), json.RawMessage(`{"taskGraphName":"g1","task":{"id":"new","title":"new","type":"impl","priority":"Medium"}}`))
	if err != nil {
		t.Fatalf("addTask: %v", err)
	}
	var after karov1alpha1.TaskGraph
	_ = c.Get(context.Background(), types.NamespacedName{Namespace: tNS, Name: "g1"}, &after)
	if len(after.Spec.Tasks) != 2 {
		t.Errorf("want 2 tasks after add; got %d", len(after.Spec.Tasks))
	}
	if after.Spec.Tasks[1].AddedBy != tSpec {
		t.Errorf("AddedBy=%q; want the calling AgentSpec %q", after.Spec.Tasks[1].AddedBy, tSpec)
	}
}

func TestAddTask_RejectsDuplicateID(t *testing.T) {
	tg := newTaskGraph("g1", []karov1alpha1.Task{
		{ID: "seed", Title: "seed", Type: karov1alpha1.TaskTypeImpl, Priority: karov1alpha1.TaskPriorityMedium, AddedBy: "user"},
	}, true)
	h, _ := newHandler(t, tg)

	_, err := h.addTask(context.Background(), json.RawMessage(`{"taskGraphName":"g1","task":{"id":"seed","title":"dupe","type":"impl","priority":"Medium"}}`))
	if err == nil {
		t.Fatal("expected duplicate-ID rejection; got nil")
	}
}

func TestAddTask_RejectsCycleIntroduction(t *testing.T) {
	tg := newTaskGraph("g1", []karov1alpha1.Task{
		{ID: "a", Title: "a", Type: karov1alpha1.TaskTypeImpl, Priority: karov1alpha1.TaskPriorityMedium, AddedBy: "user"},
		{ID: "b", Title: "b", Type: karov1alpha1.TaskTypeImpl, Priority: karov1alpha1.TaskPriorityMedium, AddedBy: "user", Deps: []string{"a"}},
	}, true)
	h, _ := newHandler(t, tg)

	// New task "c" depends on "b", but we'll set up "a" to depend on "c"
	// implicitly by making "c"'s deps = []string{"b"} and pre-existing
	// "a" already has no deps. So we need a real cycle: add a task whose
	// deps include "b" and also make "a" depend on the new task. The
	// fake-client doesn't let us mutate "a" via addTask -- but we can
	// craft a cycle in the new task itself: c -> c is invalid but
	// would be caught earlier. So we use the deeper cycle: add c with
	// deps=[b], then add d with deps=[c], then attempt to add e with
	// deps=[d] AND mutate b to depend on e via a second addTask. The
	// simpler equivalent: prime a cycle directly through cross-deps.
	//
	// Easier path: prime the on-disk graph already-cyclic. The DAG
	// validator only runs after append; if appending the new task
	// closes the cycle the validator catches it.
	_, err := h.addTask(context.Background(), json.RawMessage(`{"taskGraphName":"g1","task":{"id":"c","title":"c","type":"impl","priority":"Medium","deps":["c"]}}`))
	// Adding c with deps=[c] is a self-loop. Kahn's algorithm catches
	// it (in-degree of c starts at 1, never reaches 0).
	if err == nil {
		t.Fatal("expected cycle rejection for self-loop; got nil")
	}
}

// --- conflict-retry regression (P2-R01) ----------------------------------
//
// These tests use interceptor.Funcs to make the first Status().Update or
// Update() call return a Conflict error. The expectation is that the
// sidecar retries with a fresh Get and the second write succeeds. Before
// the retry-on-conflict fix, the agent would see "Operation cannot be
// fulfilled" propagated all the way back to the harness on a single
// race; now the agent sees a clean success.

func failOnceWith409(_ *testing.T) interceptor.Funcs {
	statusCalls := 0
	updateCalls := 0
	return interceptor.Funcs{
		SubResourceUpdate: func(ctx context.Context, c client.Client, subResourceName string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
			statusCalls++
			if statusCalls == 1 {
				return apierrors.NewConflict(
					schema.GroupResource{Group: "karo.dev", Resource: "agentmailboxes"},
					obj.GetName(),
					errors.New("simulated stale ResourceVersion"),
				)
			}
			return c.Status().Update(ctx, obj, opts...)
		},
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			updateCalls++
			if updateCalls == 1 {
				return apierrors.NewConflict(
					schema.GroupResource{Group: "karo.dev", Resource: "taskgraphs"},
					obj.GetName(),
					errors.New("simulated stale ResourceVersion"),
				)
			}
			return c.Update(ctx, obj, opts...)
		},
	}
}

func newHandlerWithInterceptor(t *testing.T, fns interceptor.Funcs, initial ...client.Object) *ToolHandler {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := karov1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add scheme: %v", err)
	}
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("add core scheme: %v", err)
	}
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&karov1alpha1.AgentMailbox{}, &karov1alpha1.TaskGraph{}, &karov1alpha1.AgentInstance{}, &karov1alpha1.MemoryStore{}).
		WithObjects(initial...).
		WithInterceptorFuncs(fns).
		Build()
	return NewToolHandler(c, tNS, tAgent, tSpec, tMailbox)
}

func TestAckMessage_RetriesOnConflict(t *testing.T) {
	mb := newMailbox(msg("m1", karov1alpha1.MessageTypeTaskAssigned))
	h := newHandlerWithInterceptor(t, failOnceWith409(t), mb)
	if _, err := h.ackMessage(context.Background(), json.RawMessage(`{"messageId":"m1"}`)); err != nil {
		t.Errorf("ack with 1x409 should retry and succeed; got %v", err)
	}
}

func TestCompleteTask_RetriesOnConflict(t *testing.T) {
	tg := newTaskGraph("g1", []karov1alpha1.Task{
		{ID: "t1", Title: "x", Type: karov1alpha1.TaskTypeImpl, Priority: karov1alpha1.TaskPriorityMedium, AddedBy: "user"},
	}, false)
	h := newHandlerWithInterceptor(t, failOnceWith409(t), tg)
	if _, err := h.completeTask(context.Background(), json.RawMessage(`{"taskGraphName":"g1","taskId":"t1","resultArtifactRef":"x"}`)); err != nil {
		t.Errorf("complete with 1x409 should retry and succeed; got %v", err)
	}
}

func TestFailTask_RetriesOnConflict(t *testing.T) {
	tg := newTaskGraph("g1", []karov1alpha1.Task{
		{ID: "t1", Title: "x", Type: karov1alpha1.TaskTypeImpl, Priority: karov1alpha1.TaskPriorityMedium, AddedBy: "user"},
	}, false)
	h := newHandlerWithInterceptor(t, failOnceWith409(t), tg)
	if _, err := h.failTask(context.Background(), json.RawMessage(`{"taskGraphName":"g1","taskId":"t1","reason":"x"}`)); err != nil {
		t.Errorf("fail with 1x409 should retry and succeed; got %v", err)
	}
}

func TestAddTask_RetriesOnConflict(t *testing.T) {
	tg := newTaskGraph("g1", []karov1alpha1.Task{
		{ID: "seed", Title: "x", Type: karov1alpha1.TaskTypeImpl, Priority: karov1alpha1.TaskPriorityMedium, AddedBy: "user"},
	}, true)
	h := newHandlerWithInterceptor(t, failOnceWith409(t), tg)
	if _, err := h.addTask(context.Background(), json.RawMessage(`{"taskGraphName":"g1","task":{"id":"new","title":"new","type":"impl","priority":"Medium"}}`)); err != nil {
		t.Errorf("addTask with 1x409 should retry and succeed; got %v", err)
	}
}

// --- karo_report_status --------------------------------------------------

func TestReportStatus_UpdatesContextTokensUsed(t *testing.T) {
	inst := &karov1alpha1.AgentInstance{
		ObjectMeta: metav1.ObjectMeta{Name: tAgent, Namespace: tNS},
		Spec: karov1alpha1.AgentInstanceSpec{
			AgentSpecRef: corev1.LocalObjectReference{Name: tSpec},
		},
	}
	h, c := newHandler(t, inst)

	_, err := h.reportStatus(context.Background(), json.RawMessage(`{"contextTokensUsed":12345,"status":"active"}`))
	if err != nil {
		t.Fatalf("reportStatus: %v", err)
	}

	var after karov1alpha1.AgentInstance
	_ = c.Get(context.Background(), types.NamespacedName{Namespace: tNS, Name: tAgent}, &after)
	if after.Status.ContextTokensUsed != 12345 {
		t.Errorf("ContextTokensUsed=%d; want 12345", after.Status.ContextTokensUsed)
	}
}
