package controller

import "testing"

func TestMailboxName(t *testing.T) {
	tests := []struct {
		name    string
		pattern string
		team    string
		agent   string
		want    string
	}{
		{"empty pattern uses default", "", "", "greeter", "greeter-mailbox"},
		{"explicit default works", "{agentSpec}-mailbox", "", "greeter", "greeter-mailbox"},
		{"agent alias works", "{agent}-inbox", "", "greeter", "greeter-inbox"},
		{
			"team-scoped pattern",
			"{team}-{agentSpec}-mailbox",
			"tutorial",
			"greeter",
			"tutorial-greeter-mailbox",
		},
		{
			"team-scoped pattern collapses missing team segment",
			"{team}-{agentSpec}-mailbox",
			"",
			"greeter",
			"greeter-mailbox",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := MailboxName(tt.pattern, tt.team, tt.agent)
			if got != tt.want {
				t.Errorf("MailboxName(%q, %q, %q) = %q want %q",
					tt.pattern, tt.team, tt.agent, got, tt.want)
			}
		})
	}
}
