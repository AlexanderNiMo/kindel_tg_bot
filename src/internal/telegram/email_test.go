package telegram

import "testing"

func TestParseKindleEmail(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"Reader+books@KiNdLe.CoM", "Reader+books@kindle.com"},
		{`"my reader"@KINDLE.COM`, `"my reader"@kindle.com`},
		{"", ""}, {"@kindle.com", ""}, {"a..b@kindle.com", ""},
		{"a@sub.kindle.com", ""}, {"a@kindle.com.example", ""}, {"a@Kindle.com", ""},
		{"Reader <a@kindle.com>", ""}, {"<a@kindle.com>", ""}, {"a@kindle.com, b@kindle.com", ""},
		{"a@kindle.com b@kindle.com", ""}, {"a@kindle.com\nBcc: b@kindle.com", ""},
	} {
		t.Run(tc.input, func(t *testing.T) {
			got, hint := parseKindleEmail(tc.input)
			if got != tc.want || (hint == "") != (tc.want != "") {
				t.Errorf("got %q, hint=%q, want %q", got, hint, tc.want)
			}
		})
	}
}
