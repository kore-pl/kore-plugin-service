package main

import "github.com/pengtang1024/kore-plugin-service/internal/svcop"

// 本文件是「内部采集结构 → 对外结果形状」的唯一转换点（G-24）：
// 内部结构可以随 systemd 输出演进，对外字段必须显式且稳定。

// toItemViews 把服务行转成对外形状。
func toItemViews(items []svcop.Item) []itemView {
	out := make([]itemView, 0, len(items))
	for _, item := range items {
		out = append(out, itemView{
			Name:        item.Name,
			Description: item.Description,
			LoadState:   item.LoadState,
			ActiveState: item.ActiveState,
			SubState:    item.SubState,
			Enabled:     item.Enabled,
			MainPID:     item.MainPID,
			MemoryBytes: item.MemoryBytes,
		})
	}
	return out
}

// toStartupViews 把开机启动项转成对外形状。
func toStartupViews(entries []svcop.StartupEntry) []startupView {
	out := make([]startupView, 0, len(entries))
	for _, entry := range entries {
		out = append(out, startupView{
			Name:        entry.Name,
			Enabled:     entry.Enabled,
			ActiveState: entry.ActiveState,
			Failed:      entry.Failed,
			Description: entry.Description,
		})
	}
	return out
}

// toProtectedViews 把保护名单转成对外形状。
func toProtectedViews(entries []svcop.ProtectedEntry) []protectedView {
	out := make([]protectedView, 0, len(entries))
	for _, entry := range entries {
		out = append(out, protectedView{Unit: entry.Unit, Reason: entry.Reason})
	}
	return out
}
