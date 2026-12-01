// Package main 是 kore 的 service（服务管理）插件：列出宿主 systemd 单元、
// 查看单个服务详情 / 日志 / 配置，并展示开机启动项与危险单元保护名单。
//
// 权限口径（ADR-0018，**必须在实现里兑现，不得伪成功**）：插件以低权用户运行，
// 启停 / 自启开关 / drop-in 写入都需要宿主 root，而内核受控命令形状表只开放
// systemctl 的只读子命令——插件无法声明这些受控动作，也不得自行提权。因此写方法
// 一律返回 E_UNSUPPORTED + available=false + 可操作提示，绝不返回空成功。
//
// 协议面（kore.plugin.v1）：连接内核注入的 UDS → kore.hello 握手 → 会话循环读 request、
// 按 method 分发并回 response；stdout 留给协议，日志一律写 stderr。
package main

import (
	"fmt"
	"log/slog"
	"net"
	"os"

	"github.com/pengtang1024/kore-plugin-service/internal/svcop"
)

// main 按退出码区分失败：0 优雅退出、1 启动或协议失败。
func main() {
	logger := newLogger(os.Getenv("KORE_LOG_LEVEL"))
	if err := run(logger); err != nil {
		logger.Error("插件退出", "err", err)
		os.Exit(1)
	}
}

// run 依次完成配置、建连、握手与会话循环；收到 kore.shutdown 后返回 nil。
func run(logger *slog.Logger) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	ops := svcop.NewService(svcop.Options{})
	conn, err := net.Dial("unix", cfg.socket)
	if err != nil {
		return fmt.Errorf("连接主壳 socket %s: %w", cfg.socket, err)
	}
	defer func() { _ = conn.Close() }()
	if err := handshake(conn, cfg); err != nil {
		return err
	}
	logger.Info("hello 完成", "plugin_id", cfg.id, "version", cfg.version)
	return serve(conn, cfg, ops, logger)
}
