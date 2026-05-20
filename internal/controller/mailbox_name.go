package controller

import (
	"context"
	"strings"

	karov1alpha1 "github.com/joe2far/karo/api/v1alpha1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// DefaultMailboxPattern is used by the Dispatcher and AgentInstance reconcilers
// when no team or dispatcher overrides it. Matches the legacy
// "%s-mailbox" naming. The AgentTeam reconciler used to create mailboxes as
// "<team>-<agentSpec>-mailbox" which the Dispatcher then couldn't find;
// honouring an explicit pattern resolves that disagreement and lets a team
// either share the default name (one mailbox per AgentSpec) or scope it to
// the team (one mailbox per AgentSpec-in-Team).
const DefaultMailboxPattern = "{agentSpec}-mailbox"

// MailboxName resolves a mailbox pattern against the given agentSpec name and
// optional teamName. Supported tokens:
//
//	{agentSpec} -> the AgentSpec.Name
//	{team}      -> the AgentTeam.Name (empty string if unknown)
//	{agent}     -> alias for {agentSpec}
//
// Empty pattern falls back to DefaultMailboxPattern so callers can pass
// dispatcher.Spec.Messaging.MailboxPattern directly.
func MailboxName(pattern, teamName, agentSpec string) string {
	p := pattern
	if p == "" {
		p = DefaultMailboxPattern
	}
	p = strings.ReplaceAll(p, "{agentSpec}", agentSpec)
	p = strings.ReplaceAll(p, "{agent}", agentSpec)
	p = strings.ReplaceAll(p, "{team}", teamName)
	// Collapse double dashes that arise when {team} resolves to empty (e.g.
	// pattern "{team}-{agentSpec}-mailbox" with no team -> "-greeter-mailbox").
	for strings.Contains(p, "--") {
		p = strings.ReplaceAll(p, "--", "-")
	}
	return strings.TrimPrefix(p, "-")
}

// MailboxNameForDispatcher resolves the mailbox name a Dispatcher should
// use for a given agentSpec. Teams referenced via the dispatcher's
// messaging config can use {team} in the pattern; team lookup is the
// caller's responsibility (Dispatcher doesn't know the team membership
// graph).
func MailboxNameForDispatcher(d *karov1alpha1.Dispatcher, teamName, agentSpec string) string {
	return MailboxName(d.Spec.Messaging.MailboxPattern, teamName, agentSpec)
}

// findTeamForAgent returns the first AgentTeam in `ns` whose `spec.agents`
// references `agentSpec`, or nil if none. Used by the Dispatcher and
// AgentInstance reconcilers to resolve {team} in the mailbox pattern
// and to read team-level skills when the agent is a team member.
func findTeamForAgent(ctx context.Context, c client.Client, ns, agentSpec string) *karov1alpha1.AgentTeam {
	var teams karov1alpha1.AgentTeamList
	if err := c.List(ctx, &teams, client.InNamespace(ns)); err != nil {
		return nil
	}
	for i := range teams.Items {
		t := &teams.Items[i]
		for _, m := range t.Spec.Agents {
			if m.AgentSpecRef.Name == agentSpec {
				return t
			}
		}
	}
	return nil
}

// FindMailboxForAgent returns the AgentMailbox bound to the given agentSpec
// in `ns`, preferring whichever already exists -- the AgentTeam reconciler
// may have created it under one name and the dispatcher may be looking
// under another. Returns "" if none found.
//
// Resolving by spec.agentSpecRef instead of by name keeps the Dispatcher
// and AgentInstance reconcilers agnostic to whether the mailbox is named
// "{agentSpec}-mailbox" (legacy) or "{team}-{agentSpec}-mailbox" (what
// AgentTeam creates today). One mailbox per AgentSpec per namespace is
// the invariant the rest of the system already assumes.
func FindMailboxForAgent(ctx context.Context, c client.Client, ns, agentSpec string) *karov1alpha1.AgentMailbox {
	var list karov1alpha1.AgentMailboxList
	if err := c.List(ctx, &list, client.InNamespace(ns)); err != nil {
		return nil
	}
	for i := range list.Items {
		if list.Items[i].Spec.AgentSpecRef.Name == agentSpec {
			return &list.Items[i]
		}
	}
	return nil
}
