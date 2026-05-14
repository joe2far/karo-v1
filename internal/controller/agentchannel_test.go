package controller

import "testing"

func TestParseApprovalAnnotation(t *testing.T) {
	tests := []struct {
		in            string
		wantVerdict   string
		wantNotes     string
	}{
		{"approve", "approve", ""},
		{"approve: LGTM", "approve", "LGTM"},
		{"  approve :   LGTM   ", "approve", "LGTM"},
		{"reject: needs a test", "reject", "needs a test"},
		{"Rejected", "reject", ""},
		{"Deny: security issue", "reject", "security issue"},
		{"maybe", "", ""},
		{"", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			v, n := parseApprovalAnnotation(tt.in)
			if v != tt.wantVerdict {
				t.Errorf("verdict = %q want %q", v, tt.wantVerdict)
			}
			if n != tt.wantNotes {
				t.Errorf("notes = %q want %q", n, tt.wantNotes)
			}
		})
	}
}
