package ledger

import "testing"

func TestDeriveTicket(t *testing.T) {
	for branch, want := range map[string]string{
		"main":                "",
		"fix/LWLP-7108-retry": "LWLP-7108",
		"fix/lwlp-7108":       "LWLP-7108",
		"LWLP-1_and_LTWL-2":   "LWLP-1",
		"feat/abc/PROJ-42/x":  "PROJ-42",
		"feat/x2-3":           "X2-3",
		"feat/plans-phase1":   "",
		"utf-8-fix":           "UTF-8", // case-insensitive by spec; echoed, so --ticket none fixes it
		"release-2":           "RELEASE-2",
	} {
		if got := DeriveTicket(branch); got != want {
			t.Errorf("DeriveTicket(%q) = %q, want %q", branch, got, want)
		}
	}
}

func TestResolveTicket(t *testing.T) {
	cases := []struct{ explicit, branch, ticket, src string }{
		{"", "fix/LWLP-1-a", "LWLP-1", "branch"},
		{"OPS-9", "fix/LWLP-1-a", "OPS-9", "request"},
		{"none", "fix/LWLP-1-a", "", ""},
		{"", "main", "", ""},
	}
	for _, c := range cases {
		if tk, src := ResolveTicket(c.explicit, c.branch); tk != c.ticket || src != c.src {
			t.Errorf("ResolveTicket(%q,%q) = %q,%q", c.explicit, c.branch, tk, src)
		}
	}
}
