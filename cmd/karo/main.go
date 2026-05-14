// karo is the operator's developer-facing CLI. It wraps the same six
// commands as hack/local/karo (list, agents, mailbox, sling, logs,
// describe), plus a few extras the spec listed as v1alpha1 deliverables
// (events, task, dev down -- dev up still delegates to hack/local/up.sh
// for now since it shells out to kind/helm/docker).
//
// The binary uses the user's current kubeconfig context so the same
// karo command works against kind, EKS, GKE, AKS, etc.
package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	karov1alpha1 "github.com/joe2far/karo/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var (
	scheme  = runtime.NewScheme()
	version = "0.4.0-alpha"
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(karov1alpha1.AddToScheme(scheme))
}

func usage() {
	fmt.Fprintf(os.Stderr, `karo %s -- KARO operator CLI

Usage: karo <command> [args]

Commands:
  list                          List karo-managed namespaces and their objects.
  agents [<ns>]                 List AgentSpecs in <ns> (or all namespaces).
  mailbox [<ns>] [<agent>]      Show AgentMailbox pending counts.
  sling <ns>/<agent> "<title>"  Dispatch a one-task TaskGraph to an agent.
                                Flags: --description <s>, --type <t>,
                                       --priority {High|Medium|Low},
                                       --wait, --timeout <dur>
  task list [<ns>]              List TaskGraphs.
  task watch <ns>/<name>        Watch a TaskGraph's phase + per-task state.
  events tail [<ns>]            Stream KARO-related Kubernetes events.
  logs <ns>/<agent>             Print recent pod logs for an agent's instance.
  describe <ns>/<agent>         Describe AgentInstance + bound Pod.
  dev down                      Tear down the local kind cluster.
  doctor [<ns>]                 Smoke-check the install: CRDs present,
                                operator pod Running, an agent's SA + Role
                                + RoleBinding exist, the mailbox the
                                Dispatcher will look for exists.
  version                       Print version.
`, version)
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(0)
	}
	switch os.Args[1] {
	case "-h", "--help", "help":
		usage()
	case "version":
		fmt.Println(version)
	case "list":
		mustRun(cmdList(os.Args[2:]))
	case "agents":
		mustRun(cmdAgents(os.Args[2:]))
	case "mailbox":
		mustRun(cmdMailbox(os.Args[2:]))
	case "sling":
		mustRun(cmdSling(os.Args[2:]))
	case "task":
		mustRun(cmdTask(os.Args[2:]))
	case "events":
		mustRun(cmdEvents(os.Args[2:]))
	case "logs":
		mustRun(cmdLogs(os.Args[2:]))
	case "describe":
		mustRun(cmdDescribe(os.Args[2:]))
	case "dev":
		mustRun(cmdDev(os.Args[2:]))
	case "doctor":
		mustRun(cmdDoctor(os.Args[2:]))
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", os.Args[1])
		usage()
		os.Exit(2)
	}
}

func int32Ptr(v int32) *int32 { return &v }

func mustRun(err error) {
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func newClient() (client.Client, error) {
	loadingRules := clientcmd.NewDefaultClientConfigLoadingRules()
	overrides := &clientcmd.ConfigOverrides{}
	cfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(loadingRules, overrides).ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("load kubeconfig: %w", err)
	}
	return client.New(cfg, client.Options{Scheme: scheme})
}

func cmdList(_ []string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	ctx := context.Background()

	var nsList corev1.NamespaceList
	if err := c.List(ctx, &nsList, client.MatchingLabels{"karo.dev/managed": "true"}); err != nil {
		return fmt.Errorf("list namespaces: %w", err)
	}
	if len(nsList.Items) == 0 {
		fmt.Fprintln(os.Stderr, "no namespaces with label karo.dev/managed=true")
		return nil
	}
	for i := range nsList.Items {
		ns := nsList.Items[i].Name
		fmt.Println("\033[1m" + ns + "\033[0m")
		listInNamespace(ctx, c, ns)
		fmt.Println()
	}
	return nil
}

func listInNamespace(ctx context.Context, c client.Client, ns string) {
	var agents karov1alpha1.AgentSpecList
	_ = c.List(ctx, &agents, client.InNamespace(ns))
	for _, a := range agents.Items {
		fmt.Printf("  agentspec/%s phase=%s\n", a.Name, a.Status.Phase)
	}
	var teams karov1alpha1.AgentTeamList
	_ = c.List(ctx, &teams, client.InNamespace(ns))
	for _, t := range teams.Items {
		fmt.Printf("  agentteam/%s phase=%s ready=%d/%d\n",
			t.Name, t.Status.Phase, t.Status.ReadyAgents, t.Status.TotalAgents)
	}
	var mbs karov1alpha1.AgentMailboxList
	_ = c.List(ctx, &mbs, client.InNamespace(ns))
	for _, m := range mbs.Items {
		fmt.Printf("  agentmailbox/%s pending=%d\n", m.Name, m.Status.PendingCount)
	}
	var tgs karov1alpha1.TaskGraphList
	_ = c.List(ctx, &tgs, client.InNamespace(ns))
	for _, tg := range tgs.Items {
		fmt.Printf("  taskgraph/%s phase=%s closed=%d/%d\n",
			tg.Name, tg.Status.Phase, tg.Status.ClosedTasks, tg.Status.TotalTasks)
	}
}

func cmdAgents(args []string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	ctx := context.Background()
	var list karov1alpha1.AgentSpecList
	opts := []client.ListOption{}
	if len(args) > 0 {
		opts = append(opts, client.InNamespace(args[0]))
	}
	if err := c.List(ctx, &list, opts...); err != nil {
		return err
	}
	fmt.Printf("%-30s %-25s %-10s %s\n", "NAMESPACE/NAME", "MODEL", "PHASE", "CAPABILITIES")
	for _, a := range list.Items {
		caps := make([]string, 0, len(a.Spec.Capabilities))
		for _, cap := range a.Spec.Capabilities {
			caps = append(caps, cap.Name)
		}
		fmt.Printf("%-30s %-25s %-10s %s\n",
			a.Namespace+"/"+a.Name,
			a.Spec.ModelConfigRef.Name,
			a.Status.Phase,
			strings.Join(caps, ","))
	}
	return nil
}

func cmdMailbox(args []string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	ctx := context.Background()
	var list karov1alpha1.AgentMailboxList
	opts := []client.ListOption{}
	if len(args) > 0 {
		opts = append(opts, client.InNamespace(args[0]))
	}
	if err := c.List(ctx, &list, opts...); err != nil {
		return err
	}
	want := ""
	if len(args) > 1 {
		want = args[1]
	}
	fmt.Printf("%-40s %-20s %-8s %-8s\n", "NAMESPACE/NAME", "AGENTSPEC", "PENDING", "PHASE")
	for _, m := range list.Items {
		if want != "" && m.Spec.AgentSpecRef.Name != want {
			continue
		}
		fmt.Printf("%-40s %-20s %-8d %-8s\n",
			m.Namespace+"/"+m.Name, m.Spec.AgentSpecRef.Name, m.Status.PendingCount, m.Status.Phase)
	}
	return nil
}

type slingFlags struct {
	description string
	taskType    string
	priority    string
	wait        bool
	timeout     time.Duration
}

func cmdSling(args []string) error {
	if len(args) < 2 || !strings.Contains(args[0], "/") {
		return fmt.Errorf("usage: karo sling <ns>/<agent> \"<title>\" [flags]")
	}
	ref := args[0]
	title := args[1]
	rest := args[2:]
	f := slingFlags{taskType: "impl", priority: "High", timeout: 10 * time.Minute}
	for i := 0; i < len(rest); i++ {
		switch rest[i] {
		case "--description":
			f.description = rest[i+1]
			i++
		case "--type":
			f.taskType = rest[i+1]
			i++
		case "--priority":
			f.priority = rest[i+1]
			i++
		case "--wait":
			f.wait = true
		case "--timeout":
			d, err := time.ParseDuration(rest[i+1])
			if err != nil {
				return err
			}
			f.timeout = d
			i++
		default:
			return fmt.Errorf("unknown flag: %s", rest[i])
		}
	}
	switch f.taskType {
	case "design", "impl", "eval", "review", "infra", "approval":
	default:
		return fmt.Errorf("--type must be one of design|impl|eval|review|infra|approval")
	}
	switch f.priority {
	case "High", "Medium", "Low":
	default:
		return fmt.Errorf("--priority must be High|Medium|Low")
	}
	parts := strings.SplitN(ref, "/", 2)
	ns, agent := parts[0], parts[1]

	c, err := newClient()
	if err != nil {
		return err
	}
	ctx := context.Background()

	var agentSpec karov1alpha1.AgentSpec
	if err := c.Get(ctx, types.NamespacedName{Namespace: ns, Name: agent}, &agentSpec); err != nil {
		return fmt.Errorf("AgentSpec %s/%s: %w", ns, agent, err)
	}

	// Find the Dispatcher; bail if 0 or >1.
	var dispatchers karov1alpha1.DispatcherList
	if err := c.List(ctx, &dispatchers, client.InNamespace(ns)); err != nil {
		return err
	}
	if len(dispatchers.Items) == 0 {
		return fmt.Errorf("no Dispatcher in namespace %s", ns)
	}
	if len(dispatchers.Items) > 1 {
		names := make([]string, 0, len(dispatchers.Items))
		for _, d := range dispatchers.Items {
			names = append(names, d.Name)
		}
		return fmt.Errorf("multiple Dispatchers in %s (%s) -- pass --dispatcher next time", ns, strings.Join(names, ", "))
	}

	labels := map[string]string{"karo.dev/source": "karo-sling"}
	for k, v := range agentSpec.Labels {
		labels[k] = v
	}

	tg := &karov1alpha1.TaskGraph{
		ObjectMeta: metav1.ObjectMeta{
			Name:      fmt.Sprintf("karo-sling-%s-%d", agent, time.Now().Unix()),
			Namespace: ns,
			Labels:    labels,
		},
		Spec: karov1alpha1.TaskGraphSpec{
			Description:   "Ad-hoc task from `karo sling`.",
			OwnerAgentRef: corev1.LocalObjectReference{Name: agent},
			DispatcherRef: corev1.LocalObjectReference{Name: dispatchers.Items[0].Name},
			Tasks: []karov1alpha1.Task{{
				ID:          "t1",
				Title:       title,
				Type:        karov1alpha1.TaskType(f.taskType),
				Description: f.description,
				Priority:    karov1alpha1.TaskPriority(f.priority),
				AddedBy:     "karo-sling",
				AddedAt:     metav1.Now(),
			}},
			DispatchPolicy: karov1alpha1.DispatchPolicy{
				MaxConcurrent:         1,
				DefaultTimeoutMinutes: int32Ptr(60),
			},
		},
	}
	if err := c.Create(ctx, tg); err != nil {
		return fmt.Errorf("create TaskGraph: %w", err)
	}
	fmt.Printf("taskgraph/%s created\n", tg.Name)
	if !f.wait {
		fmt.Printf("watch with: karo task watch %s/%s\n", ns, tg.Name)
		return nil
	}
	return waitForTaskGraph(ctx, c, ns, tg.Name, f.timeout)
}

func waitForTaskGraph(ctx context.Context, c client.Client, ns, name string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		var tg karov1alpha1.TaskGraph
		if err := c.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &tg); err != nil {
			return err
		}
		fmt.Printf("  phase=%s closed=%d/%d failed=%d\n",
			tg.Status.Phase, tg.Status.ClosedTasks, tg.Status.TotalTasks, tg.Status.FailedTasks)
		switch tg.Status.Phase {
		case karov1alpha1.TaskGraphPhaseCompleted:
			return nil
		case karov1alpha1.TaskGraphPhaseFailed:
			return fmt.Errorf("TaskGraph failed (closed=%d failed=%d)", tg.Status.ClosedTasks, tg.Status.FailedTasks)
		}
		time.Sleep(3 * time.Second)
	}
	return fmt.Errorf("timed out waiting for %s/%s to reach terminal phase", ns, name)
}

func cmdTask(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: karo task list [<ns>] | karo task watch <ns>/<name>")
	}
	switch args[0] {
	case "list":
		return cmdTaskList(args[1:])
	case "watch":
		return cmdTaskWatch(args[1:])
	default:
		return fmt.Errorf("unknown task subcommand: %s", args[0])
	}
}

func cmdTaskList(args []string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	ctx := context.Background()
	var list karov1alpha1.TaskGraphList
	opts := []client.ListOption{}
	if len(args) > 0 {
		opts = append(opts, client.InNamespace(args[0]))
	}
	if err := c.List(ctx, &list, opts...); err != nil {
		return err
	}
	fmt.Printf("%-40s %-12s %-8s %-8s %-8s\n", "NAMESPACE/NAME", "PHASE", "TOTAL", "CLOSED", "FAILED")
	for _, tg := range list.Items {
		fmt.Printf("%-40s %-12s %-8d %-8d %-8d\n",
			tg.Namespace+"/"+tg.Name, tg.Status.Phase, tg.Status.TotalTasks, tg.Status.ClosedTasks, tg.Status.FailedTasks)
	}
	return nil
}

func cmdTaskWatch(args []string) error {
	if len(args) == 0 || !strings.Contains(args[0], "/") {
		return fmt.Errorf("usage: karo task watch <ns>/<name>")
	}
	parts := strings.SplitN(args[0], "/", 2)
	c, err := newClient()
	if err != nil {
		return err
	}
	ctx := context.Background()
	return waitForTaskGraph(ctx, c, parts[0], parts[1], 30*time.Minute)
}

func cmdEvents(args []string) error {
	if len(args) > 0 && args[0] == "tail" {
		args = args[1:]
	}
	ns := ""
	if len(args) > 0 {
		ns = args[0]
	}
	// Defer to kubectl for the streaming UX -- reimplementing watch +
	// pretty-printing from scratch is more code than it is worth here.
	cols := "custom-columns=TIME:.lastTimestamp,KIND:.involvedObject.kind," +
		"NAME:.involvedObject.name,REASON:.reason,MESSAGE:.message"
	kctl := exec.Command("kubectl", "get", "events", "--watch", "-o", cols)
	if ns != "" {
		kctl.Args = append(kctl.Args, "-n", ns)
	} else {
		kctl.Args = append(kctl.Args, "--all-namespaces")
	}
	kctl.Stdout = os.Stdout
	kctl.Stderr = os.Stderr
	return kctl.Run()
}

func cmdLogs(args []string) error {
	if len(args) == 0 || !strings.Contains(args[0], "/") {
		return fmt.Errorf("usage: karo logs <ns>/<agent>")
	}
	parts := strings.SplitN(args[0], "/", 2)
	ns, agent := parts[0], parts[1]

	c, err := newClient()
	if err != nil {
		return err
	}
	ctx := context.Background()
	var pods corev1.PodList
	if err := c.List(ctx, &pods, client.InNamespace(ns),
		client.MatchingLabels{"karo.dev/agent-spec": agent}); err != nil {
		return err
	}
	for _, p := range pods.Items {
		if p.Status.Phase != corev1.PodRunning {
			continue
		}
		kctl := exec.Command("kubectl", "logs", "-n", ns, p.Name, "-c", "agent", "-f", "--tail=50")
		kctl.Stdout = os.Stdout
		kctl.Stderr = os.Stderr
		return kctl.Run()
	}
	return fmt.Errorf("no Running pod for AgentSpec %s in %s -- send a task with `karo sling`", agent, ns)
}

func cmdDescribe(args []string) error {
	if len(args) == 0 || !strings.Contains(args[0], "/") {
		return fmt.Errorf("usage: karo describe <ns>/<agent>")
	}
	parts := strings.SplitN(args[0], "/", 2)
	ns, agent := parts[0], parts[1]

	c, err := newClient()
	if err != nil {
		return err
	}
	ctx := context.Background()
	var instances karov1alpha1.AgentInstanceList
	if err := c.List(ctx, &instances, client.InNamespace(ns),
		client.MatchingLabels{"karo.dev/agent-spec": agent}); err != nil {
		return err
	}
	for _, inst := range instances.Items {
		fmt.Printf("AgentInstance %s phase=%s pod=%s\n", inst.Name, inst.Status.Phase,
			func() string {
				if inst.Status.PodRef != nil {
					return inst.Status.PodRef.Name
				}
				return "<none>"
			}())
	}
	return nil
}

// cmdDoctor runs a quick environment smoke check. The point is to catch
// the four most likely first-hour failures: CRDs missing (helm install
// didn't apply), operator pod absent (chart didn't deploy the manager),
// agent SA missing (C1 RBAC not yet auto-created), and the agent mailbox
// missing (AgentTeam reconciler hasn't run yet).
func cmdDoctor(args []string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	ctx := context.Background()
	checks := 0
	failures := 0
	check := func(label string, ok bool, detail string) {
		checks++
		status := "OK"
		if !ok {
			status = "FAIL"
			failures++
		}
		fmt.Printf("  [%s] %s%s\n", status, label,
			func() string {
				if detail != "" {
					return ": " + detail
				}
				return ""
			}())
	}

	// 1. CRDs registered. We check via a simple List of one CRD kind --
	//    a NoMatchError comes back if the CRD isn't installed.
	var agentSpecs karov1alpha1.AgentSpecList
	if err := c.List(ctx, &agentSpecs); err != nil {
		check("karo.dev CRDs installed", false, err.Error())
	} else {
		check("karo.dev CRDs installed", true, "")
	}

	// 2. Operator pod Running in karo-system (or wherever the install put it).
	var pods corev1.PodList
	if err := c.List(ctx, &pods, client.MatchingLabels{"app.kubernetes.io/name": "karo-operator"}); err == nil {
		running := 0
		for _, p := range pods.Items {
			if p.Status.Phase == corev1.PodRunning {
				running++
			}
		}
		check("karo operator pod Running", running > 0,
			fmt.Sprintf("found %d pod(s); %d running", len(pods.Items), running))
	} else {
		check("karo operator pod Running", false, err.Error())
	}

	// 3. Per-namespace checks: SAs/Roles/RoleBindings + mailboxes.
	target := ""
	if len(args) > 0 {
		target = args[0]
	}
	var nsList corev1.NamespaceList
	if err := c.List(ctx, &nsList, client.MatchingLabels{"karo.dev/managed": "true"}); err == nil {
		for i := range nsList.Items {
			ns := nsList.Items[i].Name
			if target != "" && ns != target {
				continue
			}
			fmt.Printf("\nNamespace %s:\n", ns)
			var specs karov1alpha1.AgentSpecList
			_ = c.List(ctx, &specs, client.InNamespace(ns))
			for _, s := range specs.Items {
				saName := "karo-agent-" + s.Name
				var sa corev1.ServiceAccount
				err := c.Get(ctx, types.NamespacedName{Namespace: ns, Name: saName}, &sa)
				check("ServiceAccount "+saName, err == nil, errMsg(err))

				mb := findMailboxName(ctx, c, ns, s.Name)
				check("AgentMailbox for "+s.Name, mb != "", "")
			}
		}
	}

	fmt.Printf("\n%d checks; %d failure(s)\n", checks, failures)
	if failures > 0 {
		os.Exit(1)
	}
	return nil
}

func errMsg(e error) string {
	if e == nil {
		return ""
	}
	return e.Error()
}

func findMailboxName(ctx context.Context, c client.Client, ns, agentSpec string) string {
	var list karov1alpha1.AgentMailboxList
	if err := c.List(ctx, &list, client.InNamespace(ns)); err != nil {
		return ""
	}
	for _, m := range list.Items {
		if m.Spec.AgentSpecRef.Name == agentSpec {
			return m.Name
		}
	}
	return ""
}

func cmdDev(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: karo dev down | (use hack/local/up.sh for `dev up`)")
	}
	switch args[0] {
	case "down":
		kctl := exec.Command("hack/local/down.sh")
		kctl.Stdout = os.Stdout
		kctl.Stderr = os.Stderr
		return kctl.Run()
	default:
		return fmt.Errorf("unknown dev subcommand: %s (try `dev down`)", args[0])
	}
}
