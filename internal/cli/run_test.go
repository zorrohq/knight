package cli

import "testing"

func TestParseRunArgs(t *testing.T) {
	tests := []struct {
		name             string
		args             []string
		wantIssue        int
		wantInstructions string
		wantErr          bool
	}{
		{name: "number only", args: []string{"42"}, wantIssue: 42, wantInstructions: ""},
		{name: "hash number only", args: []string{"#42"}, wantIssue: 42, wantInstructions: ""},
		{name: "number plus text", args: []string{"42", "fix", "the", "login", "bug"}, wantIssue: 42, wantInstructions: "fix the login bug"},
		{name: "hash number plus text", args: []string{"#7", "add", "tests"}, wantIssue: 7, wantInstructions: "add tests"},
		{name: "bare instructions", args: []string{"add a README badge"}, wantIssue: 0, wantInstructions: "add a README badge"},
		{name: "multi-word instructions", args: []string{"add", "a", "badge"}, wantIssue: 0, wantInstructions: "add a badge"},
		{name: "zero issue", args: []string{"0", "text"}, wantErr: true},
		{name: "negative issue", args: []string{"-3"}, wantErr: true},
		{name: "blank instructions", args: []string{"   "}, wantErr: true},
		{name: "no args", args: nil, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			issue, instructions, err := parseRunArgs(tt.args)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseRunArgs(%q) = (%d, %q), want error", tt.args, issue, instructions)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseRunArgs(%q): %v", tt.args, err)
			}
			if issue != tt.wantIssue || instructions != tt.wantInstructions {
				t.Errorf("parseRunArgs(%q) = (%d, %q), want (%d, %q)",
					tt.args, issue, instructions, tt.wantIssue, tt.wantInstructions)
			}
		})
	}
}
