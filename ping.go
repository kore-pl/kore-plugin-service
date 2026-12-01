package main

import (
	"encoding/json"
	"runtime"
	"time"
)

// statusResult 是 kore.ping 的结果（PLUGIN-PROTOCOL §7.1）。
type statusResult struct {
	// Status 恒为 ready：只有能响应 ping 的进程才会走到这里。
	Status string `json:"status"`
	// UptimeS 是进程已运行秒数。
	UptimeS int64 `json:"uptime_s"`
	// Goroutines 是当前 goroutine 数（内核据此判断泄漏）。
	Goroutines int `json:"goroutines"`
	// RSSKB 是常驻内存 KiB（非 Linux 返回 0，不伪造）。
	RSSKB int64 `json:"rss_kb"`
}

// pingResult 组装 kore.ping 结果；序列化失败只可能来自结构体定义错误。
func pingResult(cfg config) json.RawMessage {
	result, err := json.Marshal(statusResult{
		Status:     "ready",
		UptimeS:    int64(time.Since(cfg.startedAt).Seconds()),
		Goroutines: runtime.NumGoroutine(),
		RSSKB:      rssKB(),
	})
	if err != nil {
		return json.RawMessage(`{"status":"ready"}`)
	}
	return result
}
