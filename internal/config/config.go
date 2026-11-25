package config

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// 管理员凭证（adminSalt / adminHash / adminIters / pwdSecret）声明在
// secrets.go，真值由 secrets.local.go 提供；见那两个文件的注释。

// Config 是进程启动所需的全部配置。
type Config struct {
	Addr   string // 监听地址，默认 127.0.0.1:4399
	DBPath string // SQLite 文件路径
	// Origin 是可选的站点地址（如 https://teach.example.com）。
	// 留空时按请求的 Host / X-Forwarded-Host 推导，适合反代/端口映射；
	// 填了就用它，生产模式要求必须是 https。
	Origin string
	// Local 是本地模式：允许 http、cookie 不设 Secure。
	// 生产模式（默认）假设前面有 TLS 反代，cookie 一律带 Secure。
	DevMode bool

	AdminSaltB64 string
	AdminHashB64 string
	AdminSalt    []byte
	AdminHash    []byte
	AdminIters   int
	PwdSecret    []byte
}

// Load 校验 flag 参数并解码凭证常量。
//
// origin 可选：留空 = 不写死域名（绝对地址由请求头推导）；
// 填了 = 钉死站点地址，生产模式必须是 https。
//
// 模式只有两种：生产（默认，cookie 带 Secure）和本地（local=true，允许 http）。
func Load(addr, dbPath, origin string, local bool) (*Config, error) {
	if dbPath == "" {
		return nil, errors.New("-db 不能为空")
	}
	cfg := &Config{
		Addr:    addr,
		DBPath:  dbPath,
		DevMode: local,

		AdminSaltB64: adminSalt,
		AdminHashB64: adminHash,
		AdminIters:   adminIters,
	}

	if origin != "" {
		cfg.Origin = strings.TrimRight(strings.TrimSpace(origin), "/")
		if err := validateOrigin(cfg.Origin); err != nil {
			return nil, err
		}
		if !local && !strings.HasPrefix(cfg.Origin, "https://") {
			return nil, fmt.Errorf("站点地址在非本地模式下必须是 https（当前 %q）；本地 http 调试请加 -local", cfg.Origin)
		}
	}

	if cfg.AdminIters <= 0 {
		return nil, errors.New("adminIters 必须大于 0")
	}

	if adminSalt == "" || adminHash == "" || pwdSecret == "" {
		return nil, errors.New("管理员凭证未配置：先在仓库根目录运行 `go run . -hash` 生成 internal/config/secrets.local.go")
	}

	salt, err := base64.StdEncoding.DecodeString(adminSalt)
	if err != nil {
		return nil, fmt.Errorf("adminSalt 不是合法 base64: %w", err)
	}
	hash, err := base64.StdEncoding.DecodeString(adminHash)
	if err != nil {
		return nil, fmt.Errorf("adminHash 不是合法 base64: %w", err)
	}
	secret, err := base64.StdEncoding.DecodeString(pwdSecret)
	if err != nil {
		return nil, fmt.Errorf("pwdSecret 不是合法 base64: %w", err)
	}
	if len(secret) != 32 {
		return nil, fmt.Errorf("pwdSecret 必须解码为 32 字节，实际 %d 字节", len(secret))
	}

	cfg.AdminSalt = salt
	cfg.AdminHash = hash
	cfg.PwdSecret = secret
	return cfg, nil
}

// PasswordFingerprint 按文档公式计算密码指纹：
// hex(sha256(adminSalt || adminHash))[:16]，其中两个操作数是源码里的 base64 字符串。
func (c *Config) PasswordFingerprint() string {
	sum := sha256.Sum256([]byte(c.AdminSaltB64 + c.AdminHashB64))
	return hex.EncodeToString(sum[:])[:16]
}

// GenerateCredentials 用 adminIters 生成一组凭证。
// 迭代次数只在 secrets.go 定义一次：写进 hash 的和登录校验用的是同一个值。
func GenerateCredentials(password string) (saltB64, hashB64, secretB64 string, err error) {
	if password == "" {
		return "", "", "", errors.New("密码不能为空")
	}
	if adminIters <= 0 {
		return "", "", "", errors.New("adminIters 必须大于 0")
	}
	salt := make([]byte, 32)
	if _, err = rand.Read(salt); err != nil {
		return "", "", "", err
	}
	hash, err := pbkdf2.Key(sha256.New, password, salt, adminIters, 32)
	if err != nil {
		return "", "", "", err
	}
	secret := make([]byte, 32)
	if _, err = rand.Read(secret); err != nil {
		return "", "", "", err
	}
	return base64.StdEncoding.EncodeToString(salt),
		base64.StdEncoding.EncodeToString(hash),
		base64.StdEncoding.EncodeToString(secret),
		nil
}

// SecretsLocalFile 返回 internal/config/secrets.local.go 的完整内容。
// 不写 adminIters：迭代次数以 secrets.go 里的变量为唯一定义，
// 避免“生成用 60 万、校验用 100 万”这类对不上的事故。
func SecretsLocalFile(saltB64, hashB64, secretB64 string) string {
	var b strings.Builder
	b.WriteString("// 由 `go run . -hash` 生成，勿提交（已被 .gitignore 忽略）。\n")
	b.WriteString("package config\n\n")
	b.WriteString("func init() {\n")
	b.WriteString("\tadminSalt = " + strconv.Quote(saltB64) + "\n")
	b.WriteString("\tadminHash = " + strconv.Quote(hashB64) + "\n")
	b.WriteString("\tpwdSecret = " + strconv.Quote(secretB64) + "\n")
	b.WriteString("}\n")
	return b.String()
}

// validateOrigin 只接受 scheme://host（可带端口），不接受路径。
func validateOrigin(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("站点地址不是合法 URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("站点地址必须是 http/https，当前 %q", raw)
	}
	if u.Host == "" {
		return fmt.Errorf("站点地址缺少主机名")
	}
	if u.Path != "" && u.Path != "/" {
		return fmt.Errorf("站点地址只能包含 scheme://host，不能带路径")
	}
	return nil
}
