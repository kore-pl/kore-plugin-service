package main

// 本文件集中声明对外**结果形状**（G-24：显式字段，禁止 object / any / map[string]any）。

// listParams 是 service.list 的参数。
type listParams struct {
	// Filter 是过滤条件：all（缺省）/ running / stopped / failed。
	Filter string `json:"filter"`
}

// listResult 是 service.list 的结果。
type listResult struct {
	// Items 是服务行。
	Items []itemView `json:"items"`
	// Total 是入选行数。
	Total int `json:"total"`
	// Filter 是生效的过滤条件（回显）。
	Filter string `json:"filter"`
	// Available 表示宿主 systemd 可用；false 时 error/hint 必有值。
	Available bool `json:"available"`
	// Error 是机器可读的不可用原因（available=true 时为空）。
	Error string `json:"error"`
	// Hint 是可操作的下一步提示。
	Hint string `json:"hint"`
}

// itemView 是服务列表的一行（与 svcop.Item 同形，单独声明以便前端契约稳定）。
type itemView struct {
	// Name 是单元名。
	Name string `json:"name"`
	// Description 是单元描述。
	Description string `json:"description"`
	// LoadState 是加载状态。
	LoadState string `json:"load_state"`
	// ActiveState 是活跃状态。
	ActiveState string `json:"active_state"`
	// SubState 是子状态。
	SubState string `json:"sub_state"`
	// Enabled 是自启状态。
	Enabled string `json:"enabled"`
	// MainPID 是主进程 PID。
	MainPID int `json:"main_pid"`
	// MemoryBytes 是内存占用（-1 表示无数据）。
	MemoryBytes int64 `json:"memory_bytes"`
}

// unitParams 是只传一个单元名的方法参数（status / config.get）。
type unitParams struct {
	// Unit 是单元名（必须匹配白名单形状）。
	Unit string `json:"unit"`
}

// logsParams 是 service.logs 的参数。
type logsParams struct {
	// Unit 是单元名。
	Unit string `json:"unit"`
	// Limit 是尾部行数（1..2000，缺省 200）。
	Limit int `json:"limit"`
	// Since 是时间窗（-1h / -6h / -24h / -7d / -30d，缺省 -24h）。
	Since string `json:"since"`
}

// logsResult 是 service.logs 的结果。
type logsResult struct {
	// Unit 是单元名。
	Unit string `json:"unit"`
	// Lines 是日志行（已截断到 limit）。
	Lines []string `json:"lines"`
	// Total 是实际返回行数。
	Total int `json:"total"`
	// Limit 是生效的行数上限。
	Limit int `json:"limit"`
	// Since 是生效的时间窗。
	Since string `json:"since"`
	// Available 表示 systemd 可用。
	Available bool `json:"available"`
	// Error 是不可用原因。
	Error string `json:"error"`
	// Hint 是可操作提示。
	Hint string `json:"hint"`
}

// startupResult 是 service.startup.list 的结果。
type startupResult struct {
	// Items 是开机启动项。
	Items []startupView `json:"items"`
	// Total 是启用自启的单元数。
	Total int `json:"total"`
	// Failed 是其中当前失败的数量。
	Failed int `json:"failed"`
	// Available 表示 systemd 可用。
	Available bool `json:"available"`
	// Error 是不可用原因。
	Error string `json:"error"`
	// Hint 是可操作提示。
	Hint string `json:"hint"`
}

// startupView 是开机启动项的一行。
type startupView struct {
	// Name 是单元名。
	Name string `json:"name"`
	// Enabled 是自启状态。
	Enabled string `json:"enabled"`
	// ActiveState 是活跃状态。
	ActiveState string `json:"active_state"`
	// Failed 表示自启启用但当前失败。
	Failed bool `json:"failed"`
	// Description 是单元描述。
	Description string `json:"description"`
}

// protectedResult 是 service.protected 的结果（危险单元保护名单）。
type protectedResult struct {
	// Units 是受保护单元清单。
	Units []protectedView `json:"units"`
}

// protectedView 是保护名单的一行。
type protectedView struct {
	// Unit 是受保护单元名。
	Unit string `json:"unit"`
	// Reason 是保护原因。
	Reason string `json:"reason"`
}

// controlParams 是 6 个 systemctl 写动词的统一参数。
type controlParams struct {
	// Unit 是单元名（必须匹配白名单形状）。
	Unit string `json:"unit"`
	// DangerAck 是受保护单元的二次确认；未提供时对保护名单内的单元拒绝执行。
	DangerAck bool `json:"danger_ack"`
}

// writeUnavailable 是写动作不可用的结构化详情（放进 Error.Detail）。
type writeUnavailable struct {
	// Available 恒为 false：写动作确实没执行。
	Available bool `json:"available"`
	// Action 是被拒绝的动词。
	Action string `json:"action"`
	// Label 是动作的中文名。
	Label string `json:"label"`
	// Reason 是结构性原因。
	Reason string `json:"reason"`
	// Hint 是替代路径。
	Hint string `json:"hint"`
}
