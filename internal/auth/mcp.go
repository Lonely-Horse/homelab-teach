package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"strings"
)

const (
	MCPTokenPrefix = "hlteach_mcp_"
	MCPTokenBytes  = 32
)

// MCPToken 明文只返回一次；数据库只保存 sha256。
type MCPToken struct {
	Plain  string
	Hash   string
	Prefix string
	ID     string
}

func NewMCPToken() (*MCPToken, error) {
	raw := make([]byte, MCPTokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	plain := MCPTokenPrefix + base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw)

	idRaw := make([]byte, 16)
	if _, err := rand.Read(idRaw); err != nil {
		return nil, err
	}
	id := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(idRaw)

	return &MCPToken{
		Plain:  plain,
		Hash:   HashMCPToken(plain),
		Prefix: plain[:len(MCPTokenPrefix)+8],
		ID:     id,
	}, nil
}

func HashMCPToken(plain string) string {
	sum := sha256.Sum256([]byte(plain))
	return hex.EncodeToString(sum[:])
}

// ParseScopes 接受逗号或空格分隔，统一返回去重后的切片。
func ParseScopes(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n'
	})
	seen := make(map[string]bool, len(parts))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

var ValidMCPScopes = map[string]bool{
	"folders:read":   true,
	"folders:create": true,
	"folders:write":  true,
	"lessons:read":   true,
	"lessons:write":  true,
	"lessons:manage": true,
}
