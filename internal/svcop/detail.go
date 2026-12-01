package svcop

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Detail 是单个服务的详情（字段显式，G-24）。
type Detail struct {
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
	// Enabled 是自启状态（归一后）。
	Enabled string `json:"enabled"`
	// MainPID 是主进程 PID。
	MainPID int `json:"main_pid"`
	// MemoryBytes 是当前内存占用（-1 表示无数据）。
	MemoryBytes int64 `json:"memory_bytes"`
	// StartedAt 是最近一次进入 active 的时间（RFC3339；不可得为空）。
	StartedAt string `json:"started_at"`
	// UptimeS 是已运行秒数（不可得为 -1）。
	UptimeS int64 `json:"uptime_s"`
	// NRestarts 是 systemd 记录的重启次数。
	NRestarts int `json:"n_restarts"`
	// UnitFile 是单元文件路径（FragmentPath；不可得为空）。
	UnitFile string `json:"unit_file"`
	// LogLines 是最近可读取的日志行数（-1 表示未取）。
	LogLines int `json:"log_lines"`
	// Requires 是硬依赖单元列表。
	Requires []string `json:"requires"`
	// Wants 是弱依赖单元列表。
	Wants []string `json:"wants"`
	// Protection 是该单元的危险等级。
	Protection Protection `json:"protection"`
	// CanControl 表示该单元能否经本插件启停（当前恒 false，见 Environment）。
	CanControl bool `json:"can_control"`
	// ControlReason 是写动作不可用的原因。
	ControlReason string `json:"control_reason"`
}

// showProps 是详情需要的一次性属性集合（一次 exec 取全，避免 N 次调用）。
var showProps = []string{
	"Id", "Description", "LoadState", "ActiveState", "SubState", "UnitFileState",
	"MainPID", "MemoryCurrent", "ActiveEnterTimestamp", "NRestarts",
	"FragmentPath", "Requires", "Wants",
}

// Status 读取单个服务的详情。
func (s *Service) Status(ctx context.Context, rawName string) (Detail, Environment, error) {
	env := s.Probe(ctx)
	if !env.Available {
		return Detail{}, env, ErrUnsupported
	}
	name, msg := ValidateUnitName(rawName)
	if msg != "" {
		return Detail{}, env, fmt.Errorf("%s", msg)
	}
	detailCtx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	args := append([]string{"show", name, "--no-pager"}, propArgs()...)
	raw, err := s.exec.Run(detailCtx, "systemctl", args...)
	if err != nil {
		return Detail{}, env, err
	}
	props := parseShow(string(raw))
	detail := Detail{
		Name:          name,
		Description:   props.String("Description"),
		LoadState:     props.String("LoadState"),
		ActiveState:   props.String("ActiveState"),
		SubState:      props.String("SubState"),
		Enabled:       normalizeEnabled(props.String("UnitFileState")),
		MainPID:       props.Int("MainPID"),
		MemoryBytes:   props.Memory("MemoryCurrent"),
		NRestarts:     props.Int("NRestarts"),
		UnitFile:      props.String("FragmentPath"),
		LogLines:      -1,
		Requires:      props.List("Requires"),
		Wants:         props.List("Wants"),
		Protection:    CheckProtection(name),
		CanControl:    env.CanControl,
		ControlReason: env.ControlReason,
	}
	detail.StartedAt, detail.UptimeS = parseActiveEnter(props.String("ActiveEnterTimestamp"))
	if detail.LoadState == "" {
		detail.LoadState = "not-found"
	}
	// 日志行数只统计，不传输正文（详情抽屉另有 logs 方法按需拉取）。
	if env.HasJournal && detail.ActiveState != "" {
		detail.LogLines = s.countLogs(ctx, name)
	}
	return detail, env, nil
}

// propArgs 把属性名摊平成 systemctl show 的 -p 参数序列。
func propArgs() []string {
	args := make([]string, 0, len(showProps)*2)
	for _, prop := range showProps {
		args = append(args, "-p", prop)
	}
	return args
}

// props 是 `systemctl show` 的 k=v 集合。
type props map[string]string

// parseShow 解析 systemctl show 的 k=v 输出（同一 key 出现多次时以首次为准）。
func parseShow(raw string) props {
	out := make(props, len(showProps))
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		if _, exists := out[key]; !exists {
			out[key] = value
		}
	}
	return out
}

// String 取字符串属性。
func (p props) String(key string) string { return p[key] }

// Int 取整数属性（解析失败为 0）。
func (p props) Int(key string) int {
	if parsed, err := strconv.Atoi(p[key]); err == nil {
		return parsed
	}
	return 0
}

// Memory 取内存属性；不可得（[not set] / 超界）返回 -1。
func (p props) Memory(key string) int64 {
	parsed, err := strconv.ParseInt(p[key], 10, 64)
	if err != nil || parsed < 0 || parsed >= 1<<50 {
		return -1
	}
	return parsed
}

// List 取空格分隔的单元列表属性。
func (p props) List(key string) []string {
	value := strings.TrimSpace(p[key])
	if value == "" || value == "[not set]" {
		return []string{}
	}
	return strings.Fields(value)
}

// parseActiveEnter 把 systemd 的时间戳转成 RFC3339 与已运行秒数。
//
// systemd 输出形如 `Mon 2026-12-01 21:55:03 CST`；解析失败一律 (空, -1)，
// 不猜时间、不用当前时间冒充。
func parseActiveEnter(raw string) (string, int64) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "n/a" {
		return "", -1
	}
	// 形如 "Mon 2026-12-01 21:55:03 CST"：取中间 19 个字符（去掉星期与星期后的空格）。
	fields := strings.Fields(raw)
	if len(fields) < 3 {
		return "", -1
	}
	layout := "2006-01-02 15:04:05"
	for i := 0; i+1 < len(fields); i++ {
		candidate := fields[i] + " " + fields[i+1]
		if parsed, err := time.ParseInLocation(layout, candidate, time.Local); err == nil {
			return parsed.Format(time.RFC3339), int64(time.Since(parsed).Seconds())
		}
	}
	return "", -1
}

// countLogs 统计最近 24h 的日志行数（上限 1 万，避免大日志拖慢详情）。
func (s *Service) countLogs(ctx context.Context, name string) int {
	logCtx, cancel := context.WithTimeout(ctx, journalTimeout)
	defer cancel()
	raw, err := s.exec.Run(logCtx, "journalctl", "-u", name, "-n", "10000",
		"--since", "-24h", "--no-pager", "-o", "cat", "--quiet")
	if err != nil {
		return -1
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return 0
	}
	return len(strings.Split(trimmed, "\n"))
}

// LogOptions 是 logs 方法的参数。
type LogOptions struct {
	// Limit 是尾部行数（1..maxLogLines）。
	Limit int
	// Since 是时间窗（如 -1h / -24h / 2026-12-01）；空串表示默认 24h。
	Since string
}

// maxLogLines 是单次日志返回行数硬上限。
const maxLogLines = 2000

// defaultLogLines 是未指定 limit 时的默认行数。
const defaultLogLines = 200

// allowedSince 是允许的时间窗（白名单，禁止把任意字符串拼进 journalctl 参数）。
var allowedSince = map[string]string{
	"":     "-24h",
	"-1h":  "-1h",
	"-6h":  "-6h",
	"-24h": "-24h",
	"-7d":  "-7d",
	"-30d": "-30d",
}

// Logs 读取单元日志尾部；只读、限额、时间窗白名单。
func (s *Service) Logs(ctx context.Context, rawName string, opts LogOptions) ([]string, LogOptions, Environment, error) {
	env := s.Probe(ctx)
	if !env.Available {
		return nil, LogOptions{}, env, ErrUnsupported
	}
	if !env.HasJournal {
		return nil, LogOptions{}, env, fmt.Errorf("journalctl 不可用：无法读取服务日志。请确认宿主已安装 systemd-journald")
	}
	name, msg := ValidateUnitName(rawName)
	if msg != "" {
		return nil, LogOptions{}, env, fmt.Errorf("%s", msg)
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = defaultLogLines
	}
	if limit > maxLogLines {
		return nil, LogOptions{}, env, fmt.Errorf("日志行数上限为 %d，请调小后重试", maxLogLines)
	}
	since, ok := allowedSince[strings.TrimSpace(opts.Since)]
	if !ok {
		return nil, LogOptions{}, env, fmt.Errorf("时间窗只支持 -1h / -6h / -24h / -7d / -30d，请重新选择")
	}
	logCtx, cancel := context.WithTimeout(ctx, journalTimeout)
	defer cancel()
	raw, err := s.exec.Run(logCtx, "journalctl", "-u", name,
		"-n", strconv.Itoa(limit), "--since", since, "--no-pager", "-o", "short-iso", "--quiet")
	if err != nil {
		return nil, LogOptions{}, env, err
	}
	lines := splitLines(string(raw))
	return lines, LogOptions{Limit: limit, Since: since}, env, nil
}

// splitLines 按行切分并丢掉尾部空行。
func splitLines(raw string) []string {
	trimmed := strings.TrimRight(raw, "\n")
	if strings.TrimSpace(trimmed) == "" {
		return []string{}
	}
	return strings.Split(trimmed, "\n")
}

// Config 是服务配置（unit 文件 + drop-in）的只读视图。
type Config struct {
	// Name 是单元名。
	Name string `json:"name"`
	// UnitFile 是主单元文件路径。
	UnitFile string `json:"unit_file"`
	// Content 是 `systemctl cat` 的完整输出（含 # 注释标注的 drop-in 来源）。
	Content string `json:"content"`
	// DropInDir 是本插件受控写入的 drop-in 目录（不写时为空）。
	DropInDir string `json:"drop_in_dir"`
	// DropIn 是当前 drop-in 文件的只读内容（无则为空）。
	DropIn string `json:"drop_in"`
	// CanWrite 表示能否受控写入 drop-in（当前恒 false，见 Environment）。
	CanWrite bool `json:"can_write"`
	// WriteReason 是写入不可用的原因。
	WriteReason string `json:"write_reason"`
}

// maxConfigBytes 是配置展示的正文上限（防止超大 unit 文件撑爆前端）。
const maxConfigBytes = 64 * 1024

// Config 读取单元配置（`systemctl cat`，含全部 drop-in）。
func (s *Service) Config(ctx context.Context, rawName string) (Config, Environment, error) {
	env := s.Probe(ctx)
	if !env.Available {
		return Config{}, env, ErrUnsupported
	}
	name, msg := ValidateUnitName(rawName)
	if msg != "" {
		return Config{}, env, fmt.Errorf("%s", msg)
	}
	cfgCtx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	raw, err := s.exec.Run(cfgCtx, "systemctl", "cat", name, "--no-pager")
	if err != nil {
		return Config{}, env, err
	}
	content := string(raw)
	if len(content) > maxConfigBytes {
		content = content[:maxConfigBytes] + "\n…（已截断，超过 64 KiB）"
	}
	// 单元文件路径单独取一次，供 UI 显示「这个配置来自哪个文件」。
	fragCtx, fragCancel := context.WithTimeout(ctx, defaultTimeout)
	defer fragCancel()
	fragment := ""
	if out, err := s.exec.Run(fragCtx, "systemctl", "show", name,
		"-p", "FragmentPath", "--no-pager"); err == nil {
		fragment = parseShow(string(out)).String("FragmentPath")
	}
	return Config{
		Name:        name,
		UnitFile:    fragment,
		Content:     content,
		DropInDir:   "",
		DropIn:      "",
		CanWrite:    false,
		WriteReason: "写入 drop-in 需要 root 权限改 /etc/systemd/system/<unit>.d/ 并执行 daemon-reload，内核受控命令形状表未开放该写面；插件按 ADR-0018 不自行提权，因此只提供只读查看。",
	}, env, nil
}

// StartupEntry 是开机启动项的一行。
type StartupEntry struct {
	// Name 是单元名。
	Name string `json:"name"`
	// Enabled 是自启状态（归一后）。
	Enabled string `json:"enabled"`
	// ActiveState 是当前活跃状态。
	ActiveState string `json:"active_state"`
	// Failed 表示当前处于 failed 状态（自启启用但起不来）。
	Failed bool `json:"failed"`
	// Description 是单元描述。
	Description string `json:"description"`
}

// StartupList 汇总开机启动项：enabled 的单元 + 是否失败。
func (s *Service) StartupList(ctx context.Context) ([]StartupEntry, Environment, error) {
	env := s.Probe(ctx)
	if !env.Available {
		return nil, env, ErrUnsupported
	}
	listCtx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	rawFiles, err := s.exec.Run(listCtx, "systemctl", "list-unit-files", "--type=service",
		"--no-pager", "--no-legend", "--output=json")
	if err != nil {
		return nil, env, err
	}
	var files []unitFileRecord
	if err := json.Unmarshal(rawFiles, &files); err != nil {
		return nil, env, fmt.Errorf("解析 unit 文件列表失败: %w", err)
	}
	states := make(map[string]unitRecord, len(files))
	rawUnits, err := s.exec.Run(listCtx, "systemctl", "list-units", "--type=service", "--all",
		"--no-pager", "--no-legend", "--output=json")
	if err == nil {
		var units []unitRecord
		if json.Unmarshal(rawUnits, &units) == nil {
			for _, unit := range units {
				states[unit.Unit] = unit
			}
		}
	}
	entries := make([]StartupEntry, 0, len(files))
	for _, file := range files {
		enabled := normalizeEnabled(file.State)
		if enabled != "enabled" {
			continue
		}
		record := states[file.UnitFile]
		entries = append(entries, StartupEntry{
			Name:        file.UnitFile,
			Enabled:     enabled,
			ActiveState: record.Active,
			Failed:      record.Active == "failed",
			Description: record.Description,
		})
	}
	return entries, env, nil
}
