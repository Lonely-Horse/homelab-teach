package config

import (
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

// withIters 临时改全局迭代次数，测试结束后恢复。
// 这些测试不能并行：它们改的是包级变量。
func withIters(t *testing.T, iters int) {
	t.Helper()
	old := adminIters
	adminIters = iters
	t.Cleanup(func() { adminIters = old })
}

// 生成的 secrets.local.go 必须能直接编译：它是 package config 的一个文件。
func TestSecretsLocalFileIsValidGo(t *testing.T) {
	content := SecretsLocalFile("SALT", "HASH", "SECRET")

	if _, err := parser.ParseFile(token.NewFileSet(), "secrets.local.go", content, parser.AllErrors); err != nil {
		t.Fatalf("generated file is not valid Go: %v\n%s", err, content)
	}
	for _, want := range []string{
		"package config",
		"func init()",
		`adminSalt = "SALT"`,
		`adminHash = "HASH"`,
		`pwdSecret = "SECRET"`,
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("generated file missing %q:\n%s", want, content)
		}
	}
	// 迭代次数只允许有一个定义处（secrets.go），生成文件里不允许再写一遍。
	if strings.Contains(content, "adminIters") {
		t.Fatalf("generated file must not redefine adminIters:\n%s", content)
	}
	if strings.Contains(content, "const") {
		t.Fatalf("generated file must use init(), not const:\n%s", content)
	}
}

// 生成时用的迭代次数必须等于校验时用的迭代次数。
// 这条守的就是“生成 60 万、校验 100 万”导致登录永远失败的事故。
func TestGenerateCredentialsRoundTrip(t *testing.T) {
	withIters(t, 1000)
	const password = "correct horse battery staple"

	saltB64, hashB64, secretB64, err := GenerateCredentials(password)
	if err != nil {
		t.Fatal(err)
	}

	salt, err := base64.StdEncoding.DecodeString(saltB64)
	if err != nil {
		t.Fatalf("salt is not base64: %v", err)
	}
	if len(salt) != 32 {
		t.Fatalf("salt = %d bytes, want 32", len(salt))
	}
	want, err := base64.StdEncoding.DecodeString(hashB64)
	if err != nil {
		t.Fatalf("hash is not base64: %v", err)
	}
	got, err := pbkdf2.Key(sha256.New, password, salt, adminIters, 32)
	if err != nil {
		t.Fatal(err)
	}
	if subtle.ConstantTimeCompare(got, want) != 1 {
		t.Fatal("PBKDF2 复算结果与生成的 hash 不一致：生成和校验用了不同的盐或迭代次数")
	}

	secret, err := base64.StdEncoding.DecodeString(secretB64)
	if err != nil {
		t.Fatalf("pwdSecret is not base64: %v", err)
	}
	if len(secret) != 32 {
		t.Fatalf("pwdSecret = %d bytes, want 32", len(secret))
	}
}

func TestGenerateCredentialsRejectsBadInput(t *testing.T) {
	withIters(t, 1000)
	if _, _, _, err := GenerateCredentials(""); err == nil {
		t.Fatal("empty password should fail")
	}

	withIters(t, 0)
	if _, _, _, err := GenerateCredentials("whatever"); err == nil {
		t.Fatal("adminIters = 0 should fail loudly, not silently default")
	}
}

// 没有 secrets.local.go 时必须拒绝启动，而不是带着空凭证跑。
func TestLoadRequiresCredentials(t *testing.T) {
	withIters(t, 1000)

	oldSalt, oldHash, oldSecret := adminSalt, adminHash, pwdSecret
	t.Cleanup(func() {
		adminSalt, adminHash, pwdSecret = oldSalt, oldHash, oldSecret
	})

	adminSalt, adminHash, pwdSecret = "", "", ""
	if _, err := Load("127.0.0.1:4399", "test.db", "", true); err == nil {
		t.Fatal("Load should fail when credentials are empty")
	} else if !strings.Contains(err.Error(), "-hash") {
		t.Fatalf("error should tell the user to run -hash, got: %v", err)
	}

	saltB64, hashB64, secretB64, err := GenerateCredentials("0123456789012345678901234567890123")
	if err != nil {
		t.Fatal(err)
	}
	adminSalt, adminHash, pwdSecret = saltB64, hashB64, secretB64

	cfg, err := Load("127.0.0.1:4399", "test.db", "", true)
	if err != nil {
		t.Fatalf("Load with generated credentials: %v", err)
	}
	if cfg.AdminIters != 1000 {
		t.Fatalf("AdminIters = %d, want 1000", cfg.AdminIters)
	}
	if len(cfg.PwdSecret) != 32 {
		t.Fatalf("PwdSecret = %d bytes, want 32", len(cfg.PwdSecret))
	}
}

// 模式只有两种：本地（local）关掉 cookie 的 Secure，其他什么都不写死。
func TestLoadModes(t *testing.T) {
	withIters(t, 1000)
	oldSalt, oldHash, oldSecret := adminSalt, adminHash, pwdSecret
	t.Cleanup(func() {
		adminSalt, adminHash, pwdSecret = oldSalt, oldHash, oldSecret
	})
	saltB64, hashB64, secretB64, err := GenerateCredentials("0123456789012345678901234567890123")
	if err != nil {
		t.Fatal(err)
	}
	adminSalt, adminHash, pwdSecret = saltB64, hashB64, secretB64

	prod, err := Load("127.0.0.1:4399", "test.db", "", false)
	if err != nil {
		t.Fatalf("production mode: %v", err)
	}
	if prod.DevMode {
		t.Fatal("生产模式不应是 DevMode")
	}
	local, err := Load("127.0.0.1:4399", "test.db", "", true)
	if err != nil {
		t.Fatalf("local mode: %v", err)
	}
	if !local.DevMode {
		t.Fatal("本地模式应该是 DevMode")
	}
	if _, err := Load("127.0.0.1:4399", "", "", false); err == nil {
		t.Fatal("空 db 路径应该被拒绝")
	}

	// 可选 origin：留空=按请求推导；生产必须 https；本地允许 http。
	for _, c := range []struct {
		name   string
		origin string
		local  bool
		want   string
	}{
		{"留空不写死", "", false, ""},
		{"生产 https", "https://teach.example.com/", false, "https://teach.example.com"},
		{"本地 http", "http://192.168.1.20:4399", true, "http://192.168.1.20:4399"},
	} {
		cfg, err := Load("127.0.0.1:4399", "t.db", c.origin, c.local)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if cfg.Origin != c.want {
			t.Fatalf("%s: origin = %q, want %q", c.name, cfg.Origin, c.want)
		}
	}

	if _, err := Load("127.0.0.1:4399", "t.db", "http://teach.example.com", false); err == nil {
		t.Fatal("生产模式给 http 的 origin 应该被拒绝")
	}
	if _, err := Load("127.0.0.1:4399", "t.db", "teach.example.com", false); err == nil {
		t.Fatal("缺 scheme 的 origin 应该被拒绝")
	}
	if _, err := Load("127.0.0.1:4399", "t.db", "https://x.example.com/app", false); err == nil {
		t.Fatal("带路径的 origin 应该被拒绝")
	}
}
