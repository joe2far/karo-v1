# CLAUDE.md-style skills for KARO teams

These five `Skill` CRs translate the categories from the viral
[CLAUDE.md guide](https://x.com/i/status/2055999112470839383) into a
shareable, namespace-scoped bundle that an `AgentTeam` applies to every
member of the team via `spec.skills[]`.

The composition order is fixed by `Skill.spec.kind` regardless of the
order they appear in `AgentTeam.spec.skills`:

```
defaults -> stack -> behavior -> memory -> karpathy -> custom
```

The composed bundle is prepended to whatever per-capability skill the
Dispatcher selects for the routed task, joined by `\n\n---\n\n`. The
mailbox `skillPrompt` field shape is unchanged, so no harness change is
required.

## Files

| File                          | Skill                  | Kind     | What it pins                                                                                |
| ----------------------------- | ---------------------- | -------- | ------------------------------------------------------------------------------------------- |
| `00-karpathy-4.yaml`          | `karpathy-4`           | karpathy | The four viral rules: ask-don't-assume, simplest-first, don't-touch-unrelated, flag-uncertainty. |
| `01-defaults.yaml`            | `claude-md-defaults`   | defaults | Voice, length, options-before-action, uncertainty, audience, voice-lock.                    |
| `02-behavior.yaml`            | `claude-md-behavior`   | behavior | Scope discipline, confirmation gates, destructive-action guards, change reporting.          |
| `03-memory.yaml`              | `claude-md-memory`     | memory   | MEMORY.md / ERRORS.md / session-end discipline via `karo_store_memory`.                     |
| `04-stack.yaml`               | `claude-md-stack`      | stack    | Project tech-stack lock + permanent facts template.                                         |
| `05-team-with-skills.yaml`    | `AgentTeam` + `MemoryStore` | n/a | Wires the five skills onto a team and provisions a `MemoryStore` with the `decisions` and `errors` categories the memory skill writes to. |

## MEMORY.md and ERRORS.md without files on disk

The CLAUDE.md guide tells the agent to maintain two text files in the
project root: `MEMORY.md` (decision log) and `ERRORS.md` (failure log).
On Kubernetes a file on disk is the wrong place for that -- pods are
ephemeral and shared across replicas. KARO's `MemoryStore` is the right
place.

The memory skill prompt (`03-memory.yaml`) instructs the agent to use
the agent-runtime sidecar's `karo_store_memory` and `karo_query_memory`
MCP tools with two well-known category names:

- `category="decisions"` -- the `MEMORY.md` analogue.
- `category="errors"` -- the `ERRORS.md` analogue.

`05-team-with-skills.yaml` provisions a `MemoryStore` with both
categories present. The session-end summary is implemented as the
agent's final `karo_store_memory` call when the current task has no
downstream dependents, not as a controller hook -- the agent's
runtime sidecar already has the credentials, and the controller has no
way to summarise the work after the agent has returned.

## Apply

```sh
kubectl apply -f examples/skills/
```

The Dispatcher's `resolveTeamSkillBundle` resolves the team's
`spec.skills[]` at dispatch time and writes the composed prompt into
the next mailbox message. Validation of each Skill (kind enum, prompt
presence) runs in the Skill controller and surfaces as a
`status.phase=Degraded` with a Warning event when a Skill is malformed.
