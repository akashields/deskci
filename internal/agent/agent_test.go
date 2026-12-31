package agent

import "testing"

func TestToHTTPURLAndWSURL(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"http://10.0.0.15:5050", "http://10.0.0.15:5050"},
		{"http://10.0.0.15:5050/", "http://10.0.0.15:5050"},
		{"https://build.internal:5050/", "https://build.internal:5050"},
		{"ws://10.0.0.15:5050/", "http://10.0.0.15:5050"},
		{"wss://build.internal:5050", "https://build.internal:5050"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := toHTTPURL(tc.in); got != tc.want {
			t.Errorf("toHTTPURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
