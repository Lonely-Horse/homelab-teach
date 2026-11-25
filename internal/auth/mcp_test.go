package auth

import (
	"strings"
	"testing"
)

func TestParseScopesAcceptsLessonsContent(t *testing.T) {
	got := ParseScopes("lessons:read, lessons:content lessons:read")
	seen := make(map[string]int, len(got))
	for _, s := range got {
		seen[s]++
	}
	if seen["lessons:content"] != 1 {
		t.Fatalf("lessons:content not parsed once: %v", got)
	}
	if seen["lessons:read"] != 1 {
		t.Fatalf("lessons:read should be deduped: %v", got)
	}
	if !ValidMCPScopes["lessons:content"] {
		t.Fatal("lessons:content must be a valid scope")
	}
}

func TestValidateContentScopeDays(t *testing.T) {
	cases := []struct {
		name   string
		scopes []string
		days   int
		wantOK bool
	}{
		{"无读正文 90 天", []string{"lessons:read"}, 90, true},
		{"无读正文 365 天", []string{"folders:read", "lessons:write"}, 365, true},
		{"读正文 30 天", []string{"lessons:content"}, 30, true},
		{"读正文 1 天", []string{"lessons:read", "lessons:content"}, 1, true},
		{"读正文 31 天", []string{"lessons:content"}, 31, false},
		{"读正文 90 天", []string{"lessons:read", "lessons:content"}, 90, false},
		{"读正文 不得永不过期", []string{"lessons:content"}, 0, false},
		{"读正文 不得为负", []string{"lessons:content"}, -1, false},
		{"普通 token 永不过期", []string{"lessons:read", "lessons:write"}, 0, true},
	}
	for _, c := range cases {
		err := ValidateContentScopeDays(c.scopes, c.days)
		if c.wantOK && err != nil {
			t.Fatalf("%s: unexpected error: %v", c.name, err)
		}
		if !c.wantOK {
			if err == nil {
				t.Fatalf("%s: want error, got nil", c.name)
			}
			if !strings.Contains(err.Error(), "lessons:content") {
				t.Fatalf("%s: error should name the scope: %v", c.name, err)
			}
		}
	}
}

func TestHashMCPTokenIsSHA256Hex(t *testing.T) {
	tok, err := NewMCPToken()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(tok.Plain, MCPTokenPrefix) {
		t.Fatalf("plain token prefix = %q", tok.Plain)
	}
	if len(tok.Hash) != 64 {
		t.Fatalf("hash length = %d, want 64 hex chars", len(tok.Hash))
	}
	if HashMCPToken(tok.Plain) != tok.Hash {
		t.Fatal("hash must be a deterministic sha256 of the plain token")
	}
	if strings.Contains(tok.Hash, tok.Plain) {
		t.Fatal("hash must not contain the plain token")
	}
}
