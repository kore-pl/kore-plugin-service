//go:build linux

// Package boundary 承载 service 插件 production 判据① 的边界用例：
// 异常输入 / 并发 / 权限不足 / 资源耗尽 四类各至少一例，全部随 make check 执行。
//
// 本包刻意**不 import 插件 main 包**（main 包不可导入），因此通过真实进程 + 协议帧
// 或直接复用 internal/svcop 的公开入口来断言；并发用例在 -race 下必须零竞争。
package boundary

import (
	"context"
	"os"
	"testing"

	"github.com/pengtang1024/kore-plugin-service/internal/svcop"
)

// realSystemd 报告本测试机是否真在跑 systemd（无则相关用例跳过而非硬失败）。
func realSystemd() bool {
	info, err := os.Stat("/run/systemd/system")
	return err == nil && info.IsDir()
}

// newOps 构造指向真实宿主的执行面（边界用例读真 systemctl，不只用假夹具）。
func newOps() *svcop.Service {
	return svcop.NewService(svcop.Options{})
}

// ctx 返回带取消的测试上下文。
func ctx(t *testing.T) context.Context {
	t.Helper()
	c, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return c
}
