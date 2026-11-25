package db

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// 手动备份与每日自动备份用不同前缀：自动备份按保留期清理，手动的不动。
	BackupPrefixManual = "app-"
	BackupPrefixAuto   = "auto-"
	// 自动备份保留 7 天（FR-14）。
	AutoBackupKeep     = 7 * 24 * time.Hour
	AutoBackupInterval = 24 * time.Hour
)

// Backup 用 VACUUM INTO 生成一致性快照，返回相对于数据目录的文件名与大小。
// 快照权限固定 0600：里面有密码哈希和全部学习数据（FR-14 验收 3）。
func (s *Store) Backup(ctx context.Context, dataDir string) (rel string, size int64, err error) {
	return s.BackupNamed(ctx, dataDir, BackupPrefixManual, time.Now())
}

// BackupNamed 允许指定文件名前缀与时间戳，每日任务与测试都走这里。
func (s *Store) BackupNamed(ctx context.Context, dataDir, prefix string, now time.Time) (rel string, size int64, err error) {
	dir := filepath.Join(dataDir, "backups")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", 0, err
	}

	stamp := now.Format("2006-01-02-150405")
	path := filepath.Join(dir, prefix+stamp+".db")
	for i := 1; ; i++ {
		if _, statErr := os.Stat(path); os.IsNotExist(statErr) {
			break
		}
		path = filepath.Join(dir, fmt.Sprintf("%s%s-%d.db", prefix, stamp, i))
	}

	// VACUUM INTO 的目标是服务端拼出的路径，不来自用户输入。
	quoted := strings.ReplaceAll(path, "'", "''")
	if _, err := s.DB.ExecContext(ctx, "VACUUM INTO '"+quoted+"'"); err != nil {
		return "", 0, err
	}
	// VACUUM INTO 建出来的文件按 umask 走（常见 0644），这里显式收紧。
	if err := os.Chmod(path, 0o600); err != nil {
		return "", 0, err
	}

	info, err := os.Stat(path)
	if err != nil {
		return "", 0, err
	}
	return filepath.Join("backups", filepath.Base(path)), info.Size(), nil
}

// EnsureDailyBackup 保证「今天已经有一份自动备份」，返回是否新建。
// 每次启动和每小时调用一次；没有常驻定时器也算得清。
func (s *Store) EnsureDailyBackup(ctx context.Context, dataDir string, now time.Time) (created bool, rel string, err error) {
	dir := filepath.Join(dataDir, "backups")
	newest, ok := newestBackup(dir, BackupPrefixAuto)
	if ok && now.Sub(newest) < AutoBackupInterval {
		// 已经有一份当天的：只做清理，不重复备份。
		_, _ = PruneBackups(dir, BackupPrefixAuto, AutoBackupKeep, now)
		return false, "", nil
	}

	rel, _, err = s.BackupNamed(ctx, dataDir, BackupPrefixAuto, now)
	if err != nil {
		return false, "", err
	}
	if _, err := PruneBackups(dir, BackupPrefixAuto, AutoBackupKeep, now); err != nil {
		// 清理失败不该让这次备份算失败：日志里能看到。
		return true, rel, err
	}
	return true, rel, nil
}

// newestBackup 返回指定前缀里最新一份的时间（按文件修改时间）。
func newestBackup(dir, prefix string) (time.Time, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return time.Time{}, false
	}
	var newest time.Time
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), prefix) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.ModTime().After(newest) {
			newest = info.ModTime()
		}
	}
	return newest, !newest.IsZero()
}

// PruneBackups 删除超过 keep 的指定前缀备份，返回删除数量。
// 只删 prefix 开头的文件：手动备份和别人的文件都不碰。
func PruneBackups(dir, prefix string, keep time.Duration, now time.Time) (int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	removed := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), prefix) || !strings.HasSuffix(e.Name(), ".db") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if now.Sub(info.ModTime()) <= keep {
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
			return removed, err
		}
		removed++
	}
	return removed, nil
}
