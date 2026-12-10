package main

import "testing"

// The claude.ai address is the form Claude Code 2.1.337 printed on stdout for
// `claude auth login --claudeai`; the claude.com address is the form older
// releases printed. The address is found wherever it sits in a line, and no
// other host, path or scheme counts as one.
func TestClaudeAuthorizationURLFindsBothSignInAddresses(t *testing.T) {
	cases := []struct {
		line string
		want string
	}{
		{
			line: "https://claude.ai/oauth/authorize?code=true&client_id=made-up&state=xyz",
			want: "https://claude.ai/oauth/authorize?code=true&client_id=made-up&state=xyz",
		},
		{
			line: "https://claude.com/cai/oauth/authorize?code=true&state=xyz",
			want: "https://claude.com/cai/oauth/authorize?code=true&state=xyz",
		},
		{
			line: "visit: https://claude.ai/oauth/authorize?code=true&state=xyz then paste the code",
			want: "https://claude.ai/oauth/authorize?code=true&state=xyz",
		},
		{line: "Opening browser to sign in…", want: ""},
		{line: "If the browser didn't open, visit:", want: ""},
		{line: "Paste code here if prompted >", want: ""},
		{line: "https://example.com/oauth/authorize?code=true", want: ""},
		{line: "https://claude.ai.example.com/oauth/authorize?code=true", want: ""},
		{line: "https://claude.com/oauth/authorize?code=true", want: ""},
		{line: "https://claude.ai/cai/oauth/authorize?code=true", want: ""},
		{line: "http://claude.ai/oauth/authorize?code=true", want: ""},
		{line: "https://claude.ai/oauth/authorize", want: ""},
	}
	for _, c := range cases {
		if got := claudeAuthorizationURL.FindString(c.line); got != c.want {
			t.Errorf("claudeAuthorizationURL.FindString(%q) = %q, want %q", c.line, got, c.want)
		}
	}
}
