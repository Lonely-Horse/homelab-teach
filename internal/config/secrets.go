package config

// 管理员凭证。
//
// 真值不写在这里，也不进版本库：`go run . -hash` 会在仓库根目录生成
// internal/config/secrets.local.go（权限 0600，已被 .gitignore 忽略），
// 由它的 init() 覆盖下面四个变量。
//
// 没有 secrets.local.go 时程序仍能编译，但 config.Load 会直接报
// “管理员凭证未配置”并拒绝启动，不会带空凭证上线。
//
// adminIters 是迭代次数的唯一来源：-hash 生成时用它，登录校验时也用它，
// 两处不可能写成不同的数字。
var (
	adminSalt  = ""
	adminHash  = ""
	adminIters = 600000
	pwdSecret  = ""
)
