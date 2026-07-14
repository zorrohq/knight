package gitops

import "testing"

func TestScrubCredentials(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "https url with token",
			in:   "fatal: unable to access 'https://ghp_abc123token@github.com/o/r.git/': The requested URL returned error: 403",
			want: "fatal: unable to access 'https://<redacted>@github.com/o/r.git/': The requested URL returned error: 403",
		},
		{
			name: "http url with user:pass",
			in:   "remote: http://user:pass@example.com/repo.git",
			want: "remote: http://<redacted>@example.com/repo.git",
		},
		{
			name: "multiple urls in one line",
			in:   "https://tok1@a.test/x.git and https://tok2@b.test/y.git",
			want: "https://<redacted>@a.test/x.git and https://<redacted>@b.test/y.git",
		},
		{
			name: "no credentials present",
			in:   "fatal: repository 'https://github.com/o/r.git' not found",
			want: "fatal: repository 'https://github.com/o/r.git' not found",
		},
		{
			name: "no url at all",
			in:   "error: pathspec 'foo' did not match any file(s) known to git",
			want: "error: pathspec 'foo' did not match any file(s) known to git",
		},
		{
			name: "empty string",
			in:   "",
			want: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ScrubCredentials(tc.in); got != tc.want {
				t.Errorf("ScrubCredentials(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
