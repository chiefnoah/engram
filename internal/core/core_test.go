package core

import (
	"strings"
	"testing"

	"engram/internal/protocol"
)

func completeBlocks(total int) []Block {
	var out []Block
	for size := 2; size <= total; size *= 2 {
		for k := 0; k < total/size; k++ {
			out = append(out, Block{Lo: k * size, Hi: (k + 1) * size})
		}
	}
	return out
}

func TestCoverInvariants(t *testing.T) {
	sizes := make([]int, 0, 410)
	for i := 1; i <= 400; i++ {
		sizes = append(sizes, i)
	}
	sizes = append(sizes, 1000, 4096, 10000, 65536, 100003)

	for _, total := range sizes {
		c := Cover(total, DefaultWakeLines)
		if len(c) > DefaultWakeLines {
			t.Fatalf("T=%d: got %d lines, budget %d", total, len(c), DefaultWakeLines)
		}

		if c[0].Lo != 0 || c[len(c)-1].Hi != total {
			t.Fatalf("T=%d: cover does not span [0,%d): %v", total, total, c)
		}

		for i := 0; i < len(c); i++ {
			sz := c[i].Size()
			if sz < 1 || sz&(sz-1) != 0 || c[i].Lo%sz != 0 {
				t.Fatalf("T=%d: block %v is not an aligned power of two", total, c[i])
			}
		}

		for i := 0; i+1 < len(c); i++ {
			if c[i].Hi != c[i+1].Lo {
				t.Fatalf("T=%d: gap or overlap between %v and %v", total, c[i], c[i+1])
			}
			if c[i+1].Size() > c[i].Size() {
				t.Fatalf("T=%d: detail does not increase toward present: %v then %v", total, c[i], c[i+1])
			}
		}
	}

	verbatim := Cover(300, 320)
	if len(verbatim) != 300 {
		t.Fatalf("expected 300 verbatim blocks, got %d", len(verbatim))
	}
	for i, b := range verbatim {
		if b.Lo != i || b.Hi != i+1 {
			t.Fatalf("block %d = %v, want [%d,%d)", i, b, i, i+1)
		}
	}
}

func TestCoverNeedsOnlyBuildableBlocks(t *testing.T) {
	buildable := make(map[Block]bool)
	for _, b := range completeBlocks(3000) {
		buildable[b] = true
	}

	samples := make([]int, 0, 310)
	for i := 1; i < 300; i++ {
		samples = append(samples, i)
	}
	samples = append(samples, 512, 700, 1000, 1023, 1024, 2000, 2999)

	for _, total := range samples {
		for _, b := range Cover(total, DefaultWakeLines) {
			if b.Size() > 1 && !buildable[b] {
				t.Fatalf("T=%d: cover wants unbuildable block %v", total, b)
			}
		}
	}

	worst, prev := 0, 0
	for total := 1; total < 2000; total++ {
		cur := len(completeBlocks(total))
		if cur-prev > worst {
			worst = cur - prev
		}
		prev = cur
	}
	if worst > 16 {
		t.Fatalf("single memory created %d naps, expected <= 16", worst)
	}
}

func TestPendingMatchesOracle(t *testing.T) {
	for total := 0; total <= 64; total++ {
		want := completeBlocks(total)
		got := Pending(map[int]int{}, total, 0)
		if len(got) != len(want) {
			t.Fatalf("T=%d: len(Pending)=%d, want %d", total, len(got), len(want))
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("T=%d: Pending[%d]=%v, want %v", total, i, got[i], want[i])
			}
		}

		if PendingCount(map[int]int{}, total) != len(want) {
			t.Fatalf("T=%d: PendingCount mismatch", total)
		}
	}

	// Level holding more blocks than snapshot T must clamp at zero.
	counts := map[int]int{2: 10, 4: 5}
	if got := PendingCount(counts, 8); got != 1 {
		t.Fatalf("expected 1 pending block (0-7), got %d", got)
	}
}

func TestParseBlock(t *testing.T) {
	valid := map[string]Block{
		"0-1":    {Lo: 0, Hi: 2},
		"16-31":  {Lo: 16, Hi: 32},
		"0-1023": {Lo: 0, Hi: 1024},
	}
	for raw, want := range valid {
		got, err := ParseBlock(raw)
		if err != nil {
			t.Fatalf("ParseBlock(%q) unexpected err: %v", raw, err)
		}
		if got != want {
			t.Fatalf("ParseBlock(%q) = %v, want %v", raw, got, want)
		}
	}

	invalid := []string{"", "0", "0-0", "3-9", "9-3", "4-6", "1-2", "-1-0", "a-b", "0-1-2"}
	for _, raw := range invalid {
		if _, err := ParseBlock(raw); err == nil {
			t.Fatalf("ParseBlock(%q) succeeded, expected error", raw)
		}
	}
}

func TestNamespaceValidationAndPrefixMatch(t *testing.T) {
	valid := []string{"/default", "/personal/main", "/org/team_1/bot-2.prod"}
	for _, ns := range valid {
		got, err := ValidateNamespace(ns)
		if err != nil || got != ns {
			t.Fatalf("ValidateNamespace(%q) = (%q, %v)", ns, got, err)
		}
	}

	invalid := []string{
		"",
		"/",
		"default",
		"/default/",
		"//default",
		"/a//b",
		"/a/../b",
		"/a/./b",
		"/bad space",
		"/bad\nline",
		"/" + strings.Repeat("a", MaxNamespaceLen),
	}
	for _, ns := range invalid {
		if _, err := ValidateNamespace(ns); err == nil {
			t.Fatalf("ValidateNamespace(%q) succeeded, expected error", ns)
		}
	}

	if !MatchPrefix("/work", "/work") {
		t.Fatal("exact prefix match failed")
	}
	if !MatchPrefix("/work/agent1", "/work") {
		t.Fatal("child prefix match failed")
	}
	if MatchPrefix("/worker", "/work") {
		t.Fatal("prefix matched across segment boundary")
	}
	if !MatchPrefix("/anything/at/all", "/") {
		t.Fatal("root prefix must match every namespace")
	}
}

func TestAuthorizer(t *testing.T) {
	spec := `
# comment line
admin_tok==
work_tok:/work,/shared/docs/;
work_tok:/extra
`
	rules, err := ParseTokenSpec(spec)
	if err != nil {
		t.Fatalf("ParseTokenSpec failed: %v", err)
	}

	auth, err := NewAuthorizer(rules)
	if err != nil {
		t.Fatalf("NewAuthorizer failed: %v", err)
	}

	cases := []struct {
		token string
		ns    string
		want  AuthStatus
	}{
		{"", "/work", AuthUnauthorized},
		{"wrong", "/work", AuthUnauthorized},
		{"admin_tok==", "/personal/main", AuthAllowed},
		{"work_tok", "/work", AuthAllowed},
		{"work_tok", "/work/bot1", AuthAllowed},
		{"work_tok", "/shared/docs/a", AuthAllowed},
		{"work_tok", "/extra/sub", AuthAllowed},
		{"work_tok", "/worker", AuthForbidden},
		{"work_tok", "/personal", AuthForbidden},
	}

	for _, tc := range cases {
		if got := auth.Authorize(tc.token, tc.ns); got != tc.want {
			t.Fatalf("Authorize(%q, %q) = %v, want %v", tc.token, tc.ns, got, tc.want)
		}
	}

	if _, err := NewAuthorizer(nil); err == nil {
		t.Fatal("NewAuthorizer(nil) must fail closed")
	}

	prefixes, ok := auth.PrefixesFor("work_tok")
	if !ok || len(prefixes) != 3 {
		t.Fatalf("PrefixesFor(work_tok) = (%v, %v)", prefixes, ok)
	}
	prefixes[0] = "/"
	if auth.Authorize("work_tok", "/personal") != AuthForbidden {
		t.Fatal("mutating PrefixesFor result modified Authorizer state")
	}
	prefixes, _ = auth.PrefixesFor("work_tok")
	if !CanListPrefix(prefixes, "/") || !CanListPrefix(prefixes, "/work/bot1") || !CanListPrefix([]string{"/work/bot1"}, "/work") {
		t.Fatal("expected overlapping prefix allowed")
	}
	if CanListPrefix(prefixes, "/worker") || CanListPrefix(prefixes, "/personal") {
		t.Fatal("non-overlapping prefix allowed")
	}
}

func TestEntryAndDateValidation(t *testing.T) {
	if _, err := CheckEntry("   ", DefaultEntryChars); err == nil {
		t.Fatal("empty entry accepted")
	}
	if _, err := CheckEntry("line1\nline2", DefaultEntryChars); err == nil {
		t.Fatal("multi-line entry accepted")
	}
	if _, err := CheckEntry(strings.Repeat("x", 281), DefaultEntryChars); err == nil {
		t.Fatal("over-long ascii entry accepted")
	}
	if _, err := CheckEntry(strings.Repeat("ã", 150), DefaultEntryChars); err == nil {
		t.Fatal("over-long UTF-8 entry accepted")
	}
	if got, err := CheckEntry("  reunião com João  ", DefaultEntryChars); err != nil || got != "reunião com João" {
		t.Fatalf("valid UTF-8 entry failed: %q, %v", got, err)
	}

	if err := protocol.ValidateDate("2026-02-28"); err != nil {
		t.Fatalf("valid date rejected: %v", err)
	}
	for _, bad := range []string{"2026-02-30", "2027-99-99", "2026-1-1", "not-a-date"} {
		if err := protocol.ValidateDate(bad); err == nil {
			t.Fatalf("invalid date %q accepted", bad)
		}
	}
}
