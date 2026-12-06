package repoconf

import (
	"strings"
	"testing"
)

func TestLandCheck(t *testing.T) {
	for _, c := range []struct {
		name, doc, want string
		bad             bool
	}{
		{"set", "land_check = \"tools/ci/prelanding.sh\"\n", "tools/ci/prelanding.sh", false},
		{"literal and comment", "# how we land\nland = 'push'\nland_check = 'make check' # the changed tier\n", "make check", false},
		{"quoted key, CRLF", "\"land_check\" = \"go test ./...\"\r\n", "go test ./...", false},
		{"escape", `land_check = "echo \"hi\""`, `echo "hi"`, false},
		{"unset", "land = \"push\"\n", "", false},
		{"empty file", "", "", false},
		{"blank value", `land_check = "  "`, "", false},
		{"under a table", "[deploy]\nland_check = \"x\"\n", "", false},
		{"not a string", "land_check = 3\n", "", true},
		{"bare", "land_check = make check\n", "", true},
		{"unterminated", "land_check = \"make\n", "", true},
		{"multi-line", "land_check = \"\"\"\nmake\n\"\"\"\n", "", true},
		{"trailing junk", `land_check = "make" check`, "", true},
		{"backtick", "land_check = \"make `x`\"", "", true},
		{"newline escape", `land_check = "make\nrm -rf"`, "", true},
		{"too long", `land_check = "` + strings.Repeat("a", MaxLandCheck+1) + `"`, "", true},
	} {
		got, err := LandCheck([]byte(c.doc))
		if (err != nil) != c.bad || got != c.want {
			t.Errorf("%s: LandCheck = %q, %v; want %q, error %v", c.name, got, err, c.want, c.bad)
		}
	}
}
