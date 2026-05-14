package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	karov1alpha1 "github.com/joe2far/karo/api/v1alpha1"
	"github.com/joe2far/karo/internal/dag"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ToolHandler implements the 8 MCP tools for agent-runtime-mcp.
type ToolHandler struct {
	client    client.Client
	namespace string
	agentInst string
	agentSpec string
	mailbox   string
}

// NewToolHandler creates a new tool handler.
func NewToolHandler(c client.Client, namespace, agentInst, agentSpec, mailbox string) *ToolHandler {
	return &ToolHandler{
		client:    c,
		namespace: namespace,
		agentInst: agentInst,
		agentSpec: agentSpec,
		mailbox:   mailbox,
	}
}

// ToolDefinition represents an MCP tool definition.
type ToolDefinition struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	InputSchema interface{} `json:"inputSchema"`
}

// ListTools returns all available MCP tool definitions.
func (h *ToolHandler) ListTools() []ToolDefinition {
	return []ToolDefinition{
		{
			Name:        "karo_poll_mailbox",
			Description: "Get pending messages from your mailbox.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"messageTypes": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
					"limit":        map[string]interface{}{"type": "integer"},
				},
			},
		},
		{
			Name:        "karo_ack_message",
			Description: "Acknowledge a message as processed.",
			InputSchema: map[string]interface{}{
				"type":       "object",
				"properties": map[string]interface{}{"messageId": map[string]interface{}{"type": "string"}},
				"required":   []string{"messageId"},
			},
		},
		{
			Name:        "karo_complete_task",
			Description: "Mark a task as complete and submit the result.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"taskGraphName":     map[string]interface{}{"type": "string"},
					"taskId":            map[string]interface{}{"type": "string"},
					"resultArtifactRef": map[string]interface{}{"type": "string"},
					"notes":             map[string]interface{}{"type": "string"},
				},
				"required": []string{"taskGraphName", "taskId", "resultArtifactRef"},
			},
		},
		{
			Name:        "karo_fail_task",
			Description: "Report that you cannot complete a task.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"taskGraphName": map[string]interface{}{"type": "string"},
					"taskId":        map[string]interface{}{"type": "string"},
					"reason":        map[string]interface{}{"type": "string"},
				},
				"required": []string{"taskGraphName", "taskId", "reason"},
			},
		},
		{
			Name:        "karo_add_task",
			Description: "Add a new task to a TaskGraph.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"taskGraphName": map[string]interface{}{"type": "string"},
					"task":          map[string]interface{}{"type": "object"},
				},
				"required": []string{"taskGraphName", "task"},
			},
		},
		{
			Name:        "karo_query_memory",
			Description: "Search your memory store for relevant memories.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"query":      map[string]interface{}{"type": "string"},
					"categories": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
					"limit":      map[string]interface{}{"type": "integer"},
				},
				"required": []string{"query"},
			},
		},
		{
			Name:        "karo_store_memory",
			Description: "Store a memory in your memory store.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"content":  map[string]interface{}{"type": "string"},
					"category": map[string]interface{}{"type": "string"},
					"metadata": map[string]interface{}{"type": "object"},
				},
				"required": []string{"content", "category"},
			},
		},
		{
			Name:        "karo_report_status",
			Description: "Report your runtime status to the operator.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"contextTokensUsed": map[string]interface{}{"type": "integer"},
					"status":            map[string]interface{}{"type": "string", "enum": []string{"active", "idle", "checkpoint-requested"}},
					"notes":             map[string]interface{}{"type": "string"},
				},
				"required": []string{"contextTokensUsed", "status"},
			},
		},
	}
}

// CallTool dispatches a tool call to the appropriate handler.
func (h *ToolHandler) CallTool(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
	switch name {
	case "karo_poll_mailbox":
		return h.pollMailbox(ctx, args)
	case "karo_ack_message":
		return h.ackMessage(ctx, args)
	case "karo_complete_task":
		return h.completeTask(ctx, args)
	case "karo_fail_task":
		return h.failTask(ctx, args)
	case "karo_add_task":
		return h.addTask(ctx, args)
	case "karo_query_memory":
		return h.queryMemory(ctx, args)
	case "karo_store_memory":
		return h.storeMemory(ctx, args)
	case "karo_report_status":
		return h.reportStatus(ctx, args)
	default:
		return nil, fmt.Errorf("unknown tool: %s", name)
	}
}

func (h *ToolHandler) pollMailbox(ctx context.Context, args json.RawMessage) (json.RawMessage, error) {
	var params struct {
		MessageTypes []string `json:"messageTypes"`
		Limit        int      `json:"limit"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	if params.Limit == 0 {
		params.Limit = 10
	}

	var mailbox karov1alpha1.AgentMailbox
	if err := h.client.Get(ctx, types.NamespacedName{
		Namespace: h.namespace,
		Name:      h.mailbox,
	}, &mailbox); err != nil {
		return nil, err
	}

	messages := make([]karov1alpha1.MailboxMessage, 0, len(mailbox.Status.PendingMessages))
	for _, msg := range mailbox.Status.PendingMessages {
		if len(params.MessageTypes) > 0 {
			found := false
			for _, mt := range params.MessageTypes {
				if string(msg.MessageType) == mt {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}
		messages = append(messages, msg)
		if len(messages) >= params.Limit {
			break
		}
	}

	return json.Marshal(map[string]interface{}{
		"messages":     messages,
		"pendingCount": mailbox.Status.PendingCount,
	})
}

func (h *ToolHandler) ackMessage(ctx context.Context, args json.RawMessage) (json.RawMessage, error) {
	var params struct {
		MessageID string `json:"messageId"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}

	// Re-fetch the mailbox inside the retry loop so a 409 Conflict from
	// the operator's concurrent status write (e.g. Dispatcher appending a
	// fresh message) replays cleanly instead of silently losing the ACK.
	// Pattern mirrors dispatcher_controller.go:persistDispatchedTransitions.
	notFound := false
	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		notFound = false
		var mailbox karov1alpha1.AgentMailbox
		if err := h.client.Get(ctx, types.NamespacedName{
			Namespace: h.namespace,
			Name:      h.mailbox,
		}, &mailbox); err != nil {
			return err
		}

		filtered := make([]karov1alpha1.MailboxMessage, 0, len(mailbox.Status.PendingMessages))
		found := false
		for _, msg := range mailbox.Status.PendingMessages {
			if msg.MessageID == params.MessageID {
				found = true
				continue
			}
			filtered = append(filtered, msg)
		}
		if !found {
			notFound = true
			return nil
		}

		mailbox.Status.PendingMessages = filtered
		mailbox.Status.PendingCount = int32(len(filtered))
		mailbox.Status.TotalProcessed++
		return h.client.Status().Update(ctx, &mailbox)
	}); err != nil {
		return nil, err
	}
	if notFound {
		return nil, fmt.Errorf("message %s not found", params.MessageID)
	}

	return json.Marshal(map[string]interface{}{"acknowledged": true})
}

func (h *ToolHandler) completeTask(ctx context.Context, args json.RawMessage) (json.RawMessage, error) {
	var params struct {
		TaskGraphName     string `json:"taskGraphName"`
		TaskID            string `json:"taskId"`
		ResultArtifactRef string `json:"resultArtifactRef"`
		Notes             string `json:"notes"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}

	// Surface state-machine errors immediately (so the agent gets a clear
	// "task not found" vs "wrong phase" message instead of those being
	// hidden inside the RetryOnConflict closure).
	var stateErr error
	var newPhase karov1alpha1.TaskPhase
	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		stateErr = nil
		var tg karov1alpha1.TaskGraph
		if err := h.client.Get(ctx, types.NamespacedName{
			Namespace: h.namespace,
			Name:      params.TaskGraphName,
		}, &tg); err != nil {
			return err
		}

		ts, exists := tg.Status.TaskStatuses[params.TaskID]
		if !exists {
			stateErr = fmt.Errorf("task %s not found in TaskGraph %s", params.TaskID, params.TaskGraphName)
			return nil
		}
		switch ts.Phase {
		case karov1alpha1.TaskPhaseInProgress, karov1alpha1.TaskPhaseDispatched, karov1alpha1.TaskPhaseOpen:
			// Valid phases for completion.
		default:
			stateErr = fmt.Errorf("task %s is in phase %s, cannot complete", params.TaskID, ts.Phase)
			return nil
		}

		ts.ResultArtifactRef = params.ResultArtifactRef

		var hasEvalGate bool
		for _, task := range tg.Spec.Tasks {
			if task.ID == params.TaskID && task.EvalGate != nil {
				hasEvalGate = true
				break
			}
		}
		if hasEvalGate {
			ts.Phase = karov1alpha1.TaskPhaseEvalPending
		} else {
			ts.Phase = karov1alpha1.TaskPhaseClosed
			now := metav1.Now()
			ts.CompletedAt = &now
		}
		tg.Status.TaskStatuses[params.TaskID] = ts
		newPhase = ts.Phase
		return h.client.Status().Update(ctx, &tg)
	}); err != nil {
		return nil, err
	}
	if stateErr != nil {
		return nil, stateErr
	}

	return json.Marshal(map[string]interface{}{
		"accepted": true,
		"newPhase": string(newPhase),
		"message":  "Task completion submitted",
	})
}

func (h *ToolHandler) failTask(ctx context.Context, args json.RawMessage) (json.RawMessage, error) {
	var params struct {
		TaskGraphName string `json:"taskGraphName"`
		TaskID        string `json:"taskId"`
		Reason        string `json:"reason"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}

	var stateErr error
	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		stateErr = nil
		var tg karov1alpha1.TaskGraph
		if err := h.client.Get(ctx, types.NamespacedName{
			Namespace: h.namespace,
			Name:      params.TaskGraphName,
		}, &tg); err != nil {
			return err
		}

		ts, exists := tg.Status.TaskStatuses[params.TaskID]
		if !exists {
			stateErr = fmt.Errorf("task %s not found", params.TaskID)
			return nil
		}

		ts.Phase = karov1alpha1.TaskPhaseFailed
		ts.FailureNotes = params.Reason
		now := metav1.Now()
		ts.CompletedAt = &now
		tg.Status.TaskStatuses[params.TaskID] = ts
		return h.client.Status().Update(ctx, &tg)
	}); err != nil {
		return nil, err
	}
	if stateErr != nil {
		return nil, stateErr
	}

	return json.Marshal(map[string]interface{}{"accepted": true})
}

func (h *ToolHandler) addTask(ctx context.Context, args json.RawMessage) (json.RawMessage, error) {
	var params struct {
		TaskGraphName string `json:"taskGraphName"`
		Task          struct {
			ID                 string   `json:"id"`
			Title              string   `json:"title"`
			Type               string   `json:"type"`
			Description        string   `json:"description"`
			Deps               []string `json:"deps"`
			Priority           string   `json:"priority"`
			TimeoutMinutes     *int32   `json:"timeoutMinutes"`
			AcceptanceCriteria []string `json:"acceptanceCriteria"`
		} `json:"task"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}

	var stateErr error
	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		stateErr = nil
		var tg karov1alpha1.TaskGraph
		if err := h.client.Get(ctx, types.NamespacedName{
			Namespace: h.namespace,
			Name:      params.TaskGraphName,
		}, &tg); err != nil {
			return err
		}

		if !tg.Spec.DispatchPolicy.AllowAgentMutation {
			stateErr = fmt.Errorf("TaskGraph %s does not allow agent mutation", params.TaskGraphName)
			return nil
		}

		// Validate task ID uniqueness against the latest spec, not the
		// snapshot we read at the top of the call -- a concurrent
		// karo_add_task from a sibling agent may have just added the same
		// ID since we last looked.
		for _, existing := range tg.Spec.Tasks {
			if existing.ID == params.Task.ID {
				stateErr = fmt.Errorf("task ID %q already exists in TaskGraph %s", params.Task.ID, params.TaskGraphName)
				return nil
			}
		}

		newTask := karov1alpha1.Task{
			ID:                 params.Task.ID,
			Title:              params.Task.Title,
			Type:               karov1alpha1.TaskType(params.Task.Type),
			Description:        params.Task.Description,
			Deps:               params.Task.Deps,
			Priority:           karov1alpha1.TaskPriority(params.Task.Priority),
			AddedBy:            h.agentSpec,
			AddedAt:            metav1.Now(),
			TimeoutMinutes:     params.Task.TimeoutMinutes,
			AcceptanceCriteria: params.Task.AcceptanceCriteria,
		}

		tg.Spec.Tasks = append(tg.Spec.Tasks, newTask)
		// Cycle validation runs against the *post-append* slice so an
		// inter-agent race that closes a cycle is caught here, not in
		// production. (See dag.ValidateNoCycles tests.)
		if err := dag.ValidateNoCycles(tg.Spec.Tasks); err != nil {
			stateErr = fmt.Errorf("rejected: adding task %q would create a cycle: %w", params.Task.ID, err)
			return nil
		}
		return h.client.Update(ctx, &tg)
	}); err != nil {
		return nil, err
	}
	if stateErr != nil {
		return nil, stateErr
	}

	return json.Marshal(map[string]interface{}{
		"accepted": true,
		"taskId":   params.Task.ID,
		"message":  "Task added successfully",
	})
}

func (h *ToolHandler) queryMemory(ctx context.Context, args json.RawMessage) (json.RawMessage, error) {
	var params struct {
		Query      string   `json:"query"`
		Categories []string `json:"categories"`
		Limit      int      `json:"limit"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}
	if params.Limit == 0 {
		params.Limit = 10
	}

	// Find the MemoryStore bound to this agent's AgentSpec.
	memoryStore, err := h.findMemoryStore(ctx)
	if err != nil {
		return nil, fmt.Errorf("no MemoryStore found: %w", err)
	}

	// Real-backend path: mem0. The call returns (nil, nil) when the
	// backend isn't mem0 so we transparently fall back to the
	// annotation-store path below for inmemory / redis / pgvector
	// (the redis + pgvector adapters are tracked as v1beta1 work).
	if mems, err := callMem0Query(ctx, h.client, h.namespace, memoryStore, h.agentSpec, params.Query, params.Limit); err != nil {
		return nil, fmt.Errorf("mem0 query: %w", err)
	} else if mems != nil {
		return json.Marshal(map[string]interface{}{
			"memories":    mems,
			"memoryStore": memoryStore.Name,
			"backend":     "mem0",
		})
	}

	// Annotation-store fallback (inmemory backend, or any backend whose
	// adapter is not yet implemented).
	memories := h.readMemoriesFromStore(memoryStore, params.Categories, params.Query, params.Limit)

	return json.Marshal(map[string]interface{}{
		"memories":    memories,
		"memoryStore": memoryStore.Name,
		"backend":     memoryStore.Spec.Backend.Type,
	})
}

func (h *ToolHandler) storeMemory(ctx context.Context, args json.RawMessage) (json.RawMessage, error) {
	var params struct {
		Content  string                 `json:"content"`
		Category string                 `json:"category"`
		Metadata map[string]interface{} `json:"metadata"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}

	// Find the MemoryStore bound to this agent.
	memoryStore, err := h.findMemoryStore(ctx)
	if err != nil {
		return nil, fmt.Errorf("no MemoryStore found: %w", err)
	}

	// Check max memories limit.
	if memoryStore.Spec.MaxMemories > 0 && memoryStore.Status.MemoryCount >= memoryStore.Spec.MaxMemories {
		return nil, fmt.Errorf("memory store %s has reached max capacity (%d)", memoryStore.Name, memoryStore.Spec.MaxMemories)
	}

	// Real-backend path: mem0. Returns ("", nil) for non-mem0 backends so
	// the annotation-store fallback below runs.
	if mem0ID, err := callMem0Store(ctx, h.client, h.namespace, memoryStore, h.agentSpec, params.Content, params.Category, params.Metadata); err != nil {
		return nil, fmt.Errorf("mem0 store: %w", err)
	} else if mem0ID != "" {
		return json.Marshal(map[string]interface{}{
			"memoryId":    mem0ID,
			"stored":      true,
			"memoryStore": memoryStore.Name,
			"backend":     "mem0",
		})
	}

	// Store memory entry as an annotation on the MemoryStore CRD. The
	// spec-level write is retried on conflict so a concurrent
	// MemoryStore controller pass (e.g. setting Phase=Ready) doesn't
	// race with the annotation insertion.
	memoryID := fmt.Sprintf("mem-%d", time.Now().UnixNano())
	entry := map[string]interface{}{
		"id":        memoryID,
		"content":   params.Content,
		"category":  params.Category,
		"metadata":  params.Metadata,
		"agent":     h.agentSpec,
		"timestamp": time.Now().UTC().Format(time.RFC3339),
	}
	entryBytes, err := json.Marshal(entry)
	if err != nil {
		return nil, err
	}
	annotationKey := fmt.Sprintf("karo.dev/memory-%s", memoryID)

	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var fresh karov1alpha1.MemoryStore
		if err := h.client.Get(ctx, types.NamespacedName{Namespace: memoryStore.Namespace, Name: memoryStore.Name}, &fresh); err != nil {
			return err
		}
		if fresh.Annotations == nil {
			fresh.Annotations = make(map[string]string)
		}
		fresh.Annotations[annotationKey] = string(entryBytes)
		return h.client.Update(ctx, &fresh)
	}); err != nil {
		return nil, fmt.Errorf("failed to store memory: %w", err)
	}

	// Update the memory count in status. Refetch + retry on conflict so
	// the count stays consistent under concurrent stores from sibling
	// agents. The status update is best-effort -- if it fails after all
	// retries, the memory is still stored.
	_ = retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var fresh karov1alpha1.MemoryStore
		if err := h.client.Get(ctx, types.NamespacedName{Namespace: memoryStore.Namespace, Name: memoryStore.Name}, &fresh); err != nil {
			return err
		}
		fresh.Status.MemoryCount++
		now := metav1.Now()
		fresh.Status.LastSyncedAt = &now
		return h.client.Status().Update(ctx, &fresh)
	})

	return json.Marshal(map[string]interface{}{
		"memoryId":    memoryID,
		"stored":      true,
		"memoryStore": memoryStore.Name,
	})
}

// findMemoryStore locates the MemoryStore bound to this agent's AgentSpec.
func (h *ToolHandler) findMemoryStore(ctx context.Context) (*karov1alpha1.MemoryStore, error) {
	var stores karov1alpha1.MemoryStoreList
	if err := h.client.List(ctx, &stores, client.InNamespace(h.namespace)); err != nil {
		return nil, err
	}

	// First check for stores that explicitly bind this agent.
	for i := range stores.Items {
		store := &stores.Items[i]
		for _, ref := range store.Spec.BoundAgents {
			if ref.Name == h.agentSpec {
				return store, nil
			}
		}
	}

	// Fallback: return the first ready store in the namespace.
	for i := range stores.Items {
		if stores.Items[i].Status.Phase == "Ready" {
			return &stores.Items[i], nil
		}
	}

	return nil, fmt.Errorf("no MemoryStore bound to agent %s in namespace %s", h.agentSpec, h.namespace)
}

// readMemoriesFromStore reads memories from a MemoryStore's annotations.
func (h *ToolHandler) readMemoriesFromStore(store *karov1alpha1.MemoryStore, categories []string, query string, limit int) []map[string]interface{} {
	memories := make([]map[string]interface{}, 0, len(store.Annotations))

	categorySet := make(map[string]bool)
	for _, c := range categories {
		categorySet[c] = true
	}

	for key, val := range store.Annotations {
		if len(key) < 16 || key[:16] != "karo.dev/memory-" {
			continue
		}
		var entry map[string]interface{}
		if err := json.Unmarshal([]byte(val), &entry); err != nil {
			continue
		}

		// Filter by category if specified.
		if len(categorySet) > 0 {
			cat, _ := entry["category"].(string)
			if !categorySet[cat] {
				continue
			}
		}

		// Basic keyword search in content.
		if query != "" {
			content, _ := entry["content"].(string)
			if content == "" || !containsIgnoreCase(content, query) {
				continue
			}
		}

		memories = append(memories, entry)
		if len(memories) >= limit {
			break
		}
	}

	return memories
}

// containsIgnoreCase checks if s contains substr (case-insensitive).
func containsIgnoreCase(s, substr string) bool {
	sLower := strings.ToLower(s)
	subLower := strings.ToLower(substr)
	return strings.Contains(sLower, subLower)
}

func (h *ToolHandler) reportStatus(ctx context.Context, args json.RawMessage) (json.RawMessage, error) {
	var params struct {
		ContextTokensUsed int64  `json:"contextTokensUsed"`
		Status            string `json:"status"`
		Notes             string `json:"notes"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, err
	}

	var phase karov1alpha1.AgentInstancePhase
	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var instance karov1alpha1.AgentInstance
		if err := h.client.Get(ctx, types.NamespacedName{
			Namespace: h.namespace,
			Name:      h.agentInst,
		}, &instance); err != nil {
			return err
		}

		instance.Status.ContextTokensUsed = params.ContextTokensUsed
		now := metav1.Now()
		instance.Status.LastActiveAt = &now

		// Map reported status to AgentInstance phase.
		switch params.Status {
		case "active":
			instance.Status.Phase = karov1alpha1.AgentInstancePhaseRunning
		case "idle":
			instance.Status.Phase = karov1alpha1.AgentInstancePhaseIdle
		case "checkpoint-requested":
			instance.Status.Phase = karov1alpha1.AgentInstancePhaseHibernated
		}
		phase = instance.Status.Phase
		return h.client.Status().Update(ctx, &instance)
	}); err != nil {
		return nil, err
	}
	instance := karov1alpha1.AgentInstance{}
	instance.Status.Phase = phase

	return json.Marshal(map[string]interface{}{
		"accepted": true,
		"phase":    string(instance.Status.Phase),
	})
}
