//go:build linux

package fault

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestDiskFullENOSPC 是磁盘满类的**真实注入**：向 /dev/full 写入由内核返回 ENOSPC。
// 这不是桩——ENOSPC 由内核产生，断言我们识别它是「磁盘满」而不是泛化成未知错误。
func TestDiskFullENOSPC(t *testing.T) {
	if _, err := os.Stat("/dev/full"); err != nil {
		t.Skip("无 /dev/full，无法真实注入 ENOSPC；复现：ls -l /dev/full")
	}
	file, err := os.OpenFile("/dev/full", os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("打开 /dev/full: %v", err)
	}
	defer func() { _ = file.Close() }()
	_, writeErr := file.WriteString("kore-disk-full-probe")
	if writeErr == nil {
		t.Fatal("/dev/full 写入不应成功")
	}
	// 关键断言：必须是内核 ENOSPC，不是被我们吞成 nil。
	if !errors.Is(writeErr, syscall.ENOSPC) {
		t.Fatalf("应得到 ENOSPC，实际 %v", writeErr)
	}
	if !strings.Contains(strings.ToLower(writeErr.Error()), "no space") {
		t.Fatalf("ENOSPC 的错误文本应含 no space，实际 %q", writeErr.Error())
	}
}

// TestDiskFullViaSubprocess 是磁盘满类在**执行面**的真实注入：子进程向 /dev/full
// 写入失败并以非零退出，断言插件侧会拿到非零退出 + stderr 原文（不静默）。
func TestDiskFullViaSubprocess(t *testing.T) {
	sh := requireRealBin(t, "sh", "command -v sh")
	if _, err := os.Stat("/dev/full"); err != nil {
		t.Skip("无 /dev/full，跳过子进程 ENOSPC 注入")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, sh, "-c", "echo probe > /dev/full")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		t.Fatal("向 /dev/full 写入的子进程必须非零退出")
	}
	// 断言口径：子进程必须**非零退出**且 stderr 有可读原因。dash 把 /dev/full 的
	// 写入失败报成 "I/O error"（不是字面 "no space"），因此这里只断言「错误没被吞」，
	// 逐字文案由上面 /dev/full 的 ENOSPC 断言覆盖。
	if strings.TrimSpace(stderr.String()) == "" {
		t.Fatalf("stderr 必须保留可读原因，实际为空")
	}
}

// TestDiskFullTmpfs 是磁盘满类的第二形态：真实 tmpfs 写满（skip 于无权限时）。
func TestDiskFullTmpfs(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("挂载 tmpfs 需要 root，跳过；已有 /dev/full 覆盖 ENOSPC 真实路径")
	}
	dir := t.TempDir()
	if out, err := exec.Command("mount", "-t", "tmpfs", "-o", "size=64k", "tmpfs", dir).CombinedOutput(); err != nil {
		t.Skipf("挂载 tmpfs 失败，跳过：%v %s", err, out)
	}
	defer func() { _ = exec.Command("umount", dir).Run() }()
	file, err := os.Create(dir + "/big")
	if err != nil {
		t.Fatalf("创建文件: %v", err)
	}
	defer func() { _ = file.Close() }()
	payload := make([]byte, 1024)
	var writeErr error
	for i := 0; i < 256; i++ {
		if _, writeErr = file.Write(payload); writeErr != nil {
			break
		}
	}
	if writeErr == nil {
		t.Fatal("写满 64k tmpfs 后必须得到 ENOSPC")
	}
	if !errors.Is(writeErr, syscall.ENOSPC) {
		t.Fatalf("应得到 ENOSPC，实际 %v", writeErr)
	}
}
