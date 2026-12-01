//go:build linux

package boundary

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/pengtang1024/kore-plugin-service/internal/svcop"
)

// TestUnitNameInjectionMatrix 是异常输入类：单元名是唯一的用户输入面，
// 所有注入形态都必须在**进入 systemctl 之前**被拒（命令参数不拼接用户输入）。
func TestUnitNameInjectionMatrix(t *testing.T) {
	attacks := []string{
		"*.service",              // glob 批量
		"nginx.service; reboot",  // 命令拼接
		"nginx.service&&id",      // shell
		"$(reboot).service",      // 命令替换
		"`reboot`.service",       // 反引号
		"../../etc/passwd",       // 路径穿越
		"/usr/bin/reboot",        // 绝对路径
		"nginx.service\n reboot", // 换行注入
		"nginx.service | tee",    // 管道
		"",                       // 空
		"--all",                  // 选项注入
		"-H",                     // 短选项注入
	}
	for _, attack := range attacks {
		if _, msg := svcop.ValidateUnitName(attack); msg == "" {
			t.Fatalf("注入形态 %q 必须被拒绝", attack)
		}
	}
}

// TestFilterInjection 异常输入类：过滤条件不接受任意值。
func TestFilterInjection(t *testing.T) {
	for _, attack := range []string{"all; reboot", "$(id)", "active", "--all", "*"} {
		if _, msg := svcop.NormalizeFilter(attack); msg == "" {
			t.Fatalf("过滤注入 %q 必须被拒绝", attack)
		}
	}
}

// TestConcurrentValidation 并发类：多 goroutine 同时做校验与探测，
// -race 下必须零数据竞争（Service 的探测结果缓存是唯一共享状态）。
func TestConcurrentValidation(t *testing.T) {
	if !realSystemd() {
		t.Skip("本机无 systemd，跳过并发探测")
	}
	ops := newOps()
	shared := ctx(t)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// 并发读同一份环境探测（缓存必须并发安全）。
			_ = ops.Environment(shared)
			_, _ = svcop.ValidateUnitName("nginx.service")
			_ = svcop.CheckProtection("kore.service")
			_ = svcop.ProtectedUnits()
		}()
	}
	wg.Wait()
}

// TestPermissionUnavailableIsStructured 权限不足类：无 systemd / 无 systemctl 时
// 必须返回结构化不可用，绝不返回空列表冒充成功。
func TestPermissionUnavailableIsStructured(t *testing.T) {
	ops := svcop.NewService(svcop.Options{
		Executor:   &failingExecutor{},
		HasSystemd: func() bool { return true },
	})
	items, env, err := ops.List(ctx(t), "all")
	if err == nil {
		t.Fatal("systemctl 不可用时必须返回错误")
	}
	if items != nil {
		t.Fatal("不可用时不得返回条目")
	}
	if env.Available || env.Reason == "" || env.Hint == "" {
		t.Fatalf("必须是结构化不可用: %+v", env)
	}
	if !strings.Contains(env.Reason, "systemctl") {
		t.Fatalf("原因应点名 systemctl: %q", env.Reason)
	}
}

// TestResourceExhaustionLogLimit 资源耗尽类：日志行数上限与配置正文上限必须挡住，
// 避免一次调用把 16 MiB 主壳内存打爆。
func TestResourceExhaustionLogLimit(t *testing.T) {
	if !realSystemd() {
		t.Skip("本机无 systemd，跳过日志上限")
	}
	ops := newOps()
	// 上限之上必须报错（不是静默截断）。
	if _, _, _, err := ops.Logs(ctx(t), "ssh.service", svcop.LogOptions{Limit: 999999}); err == nil {
		t.Fatal("超过日志行数上限必须报错")
	}
}

// failingExecutor 让所有命令都失败（模拟权限不足 / 命令缺失）。
type failingExecutor struct{}

func (failingExecutor) Run(_ context.Context, name string, _ ...string) ([]byte, error) {
	return nil, &execError{name: name}
}

func (failingExecutor) LookPath(name string) (string, error) {
	return "/usr/bin/" + name, nil
}

// execError 是可读的执行失败错误。
type execError struct{ name string }

func (e *execError) Error() string { return e.name + " 执行失败: permission denied" }
