package svcop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// detectTimeout 是环境探测（是否存在 systemd、是否有 systemctl）的预算。
const detectTimeout = 3 * time.Second

// defaultTimeout 是只读采集的默认预算；列表类操作在慢机器上也应在 10s 内完成。
const defaultTimeout = 10 * time.Second

// journalTimeout 是 journalctl 的预算（日志量大时比 status 慢）。
const journalTimeout = 15 * time.Second

// ErrUnsupported 表示当前宿主不具备该能力（无 systemd / 缺命令 / 权限不足）。
// 调用方必须把它翻成 available=false + E_UNSUPPORTED，**不得**返回空列表冒充成功。
var ErrUnsupported = errors.New("当前宿主不支持该能力")

// Executor 是 systemctl / journalctl 的执行面（测试可替换，生产用 os/exec）。
type Executor interface {
	// Run 执行一条命令并返回 stdout；非零退出返回 error（含 stderr 摘要）。
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
	// LookPath 报告命令是否可用。
	LookPath(name string) (string, error)
}

// osExecutor 是 Executor 的生产实现：固定绝对路径候选，不查 PATH 提权面。
type osExecutor struct{}

// Run 执行命令；argv 直传不经 shell（用户输入永不拼接进命令串）。
func (osExecutor) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	path, err := osExecutor{}.LookPath(name)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, path, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		if len(msg) > 512 {
			msg = msg[:512] + "…"
		}
		return out, fmt.Errorf("%s 执行失败: %s", name, msg)
	}
	return out, nil
}

// LookPath 在固定候选目录里找命令，不读 PATH（与内核 selfCtl 同口径）。
func (osExecutor) LookPath(name string) (string, error) {
	candidates := []string{
		"/usr/bin/" + name, "/bin/" + name,
		"/usr/sbin/" + name, "/sbin/" + name,
	}
	for _, path := range candidates {
		if info, err := os.Stat(path); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return path, nil
		}
	}
	return "", fmt.Errorf("找不到命令 %s（候选 %v）", name, candidates)
}

// Environment 描述宿主 systemd 的可用性（ADR-0018 降级判据）。
type Environment struct {
	// Available 表示 systemd 可用（能读到 unit 列表）。
	Available bool `json:"available"`
	// Reason 不可用原因（available=true 时为空）。
	Reason string `json:"reason"`
	// Hint 可操作的下一步提示（available=true 时为空）。
	Hint string `json:"hint"`
	// HasJournal 表示 journalctl 可用（读日志能力独立于单元控制）。
	HasJournal bool `json:"has_journal"`
	// CanControl 表示写动作（start/stop/restart/enable）是否可用。
	//
	// 恒为 false 的原因见 Report：内核 root-action 形状表对 systemctl 只开放只读
	// 子命令，pluginapi.ValidateRootAction 会在**安装期**拒绝 start/stop/restart/
	// enable/disable/daemon-reload，因此插件无法声明这些动作，也就不存在可用的
	// 提权通道。这是结构性边界，不是运行时探测结果——所以不伪装成 true。
	CanControl bool `json:"can_control"`
	// ControlReason 是写动作不可用的原因（人话）。
	ControlReason string `json:"control_reason"`
	// ControlHint 是写动作不可用的替代路径。
	ControlHint string `json:"control_hint"`
}

// Service 是 probe 的探测结果快照。
type Service struct {
	env      Environment
	exec     Executor
	systemd  bool
	journal  bool
	probedAt time.Time

	// once 保证环境探测只执行一次；探测结果（env / journal）只在该闭包内写入，
	// 其余 goroutine 经 Once 的 happens-before 边界读到一致的快照，避免并发探测
	// 时对 s.env / s.journal 的数据竞争（ADR-0018 的 Environment 是只读共享状态）。
	once sync.Once

	// rootAction 是内核提权通道；nil 表示不可用（非 root 时写动作 fail-closed）。
	rootAction RootActionFunc
	// root 报告当前是否 root；nil 时用 os.Geteuid()==0。
	root func() bool
}

// Options 是 NewService 的参数。
type Options struct {
	// Executor 可空，默认 osExecutor。
	Executor Executor
	// Root 报告当前是否 root；nil 用 os.Geteuid()==0。
	Root func() bool
	// HasSystemd 可空；nil 时按 /run/systemd/system 探测。
	HasSystemd func() bool
	// RootAction 是内核 root-action 通道（KORE_KERNEL_SOCK/TOKEN 齐备时注入）；
	// nil 表示通道不可用，非 root 写动作按 E_NEED_ROOT 拒绝。
	RootAction RootActionFunc
}

// NewService 构造执行面并探测环境（探测本身不产生副作用）。
func NewService(opts Options) *Service {
	exec := opts.Executor
	if exec == nil {
		exec = osExecutor{}
	}
	hasSystemd := opts.HasSystemd
	if hasSystemd == nil {
		hasSystemd = detectSystemd
	}
	return &Service{
		exec: exec, systemd: hasSystemd(), probedAt: time.Now(),
		rootAction: opts.RootAction, root: opts.Root,
	}
}

// detectSystemd 按 /run/systemd/system 判定宿主是否有 systemd 在跑
// （与内核 privileged.DetectSystemd 同口径：目录存在即 systemd 是 PID 1）。
func detectSystemd() bool {
	info, err := os.Stat("/run/systemd/system")
	return err == nil && info.IsDir()
}

// Probe 探测环境与命令可用性；结果缓存到 Service 上（一次进程生命周期内有效）。
//
// 并发安全：所有写入都发生在 once.Do 的闭包内，Once 的 happens-before 边界保证
// 任一调用者读到的 env / journal 都是完整快照（探测本身会 exec 子进程，重复执行既慢
// 又会在 -race 下暴露对共享字段的竞争）。
func (s *Service) Probe(ctx context.Context) Environment {
	s.once.Do(func() { s.env = s.probe(ctx) })
	return s.env
}

// probe 执行一次真实探测并返回快照；只允许由 once.Do 调用。
func (s *Service) probe(ctx context.Context) Environment {
	if !s.systemd {
		return Environment{
			Available: false,
			Reason:    "当前宿主没有运行 systemd（未检测到 /run/systemd/system）",
			Hint:      "本插件的服务管理依赖 systemd。容器或 Alpine 等无 systemd 环境无法使用；如需管理进程请改用「进程管理」插件。",
		}
	}
	probeCtx, cancel := context.WithTimeout(ctx, detectTimeout)
	defer cancel()
	if _, err := s.exec.Run(probeCtx, "systemctl", "--version"); err != nil {
		return Environment{
			Available: false,
			Reason:    "systemd 存在但 systemctl 命令不可用：" + err.Error(),
			Hint:      "请确认宿主已安装 systemd 并在 PATH 的标准目录内（/usr/bin、/bin）；修复后重新打开本页。",
		}
	}
	// journalctl 单独探测：日志能力缺失不应让整个服务页不可用。
	s.journal = true
	if _, err := s.exec.Run(probeCtx, "journalctl", "--version"); err != nil {
		s.journal = false
	}
	// 写动作可用性：root 直跑，或非 root 但内核已注入 root-action 通道。
	// 这是运行期真实判定，不再写死 false——旧口径（「形状表只开只读」）已被
	// ADR-0073 增补推翻：systemctl 写动词 + unit Tail 已在内核落地。
	canControl := s.isRoot() || s.rootAction != nil
	reason, hint := "", ""
	if !canControl {
		reason = "服务启停/自启开关需要宿主 root 权限；当前进程非 root 且内核未注入 root-action 通道，" +
			"插件按 ADR-0018 不能自行提权"
		hint = "请确认 kored 以 root 运行并升级到包含 ADR-0073 Tail 的内核版本；" +
			"在此之前可在宿主终端执行 systemctl start|stop|restart <服务名>，本页仍可查看状态、日志与配置"
	}
	return Environment{
		Available:     true,
		HasJournal:    s.journal,
		CanControl:    canControl,
		ControlReason: reason,
		ControlHint:   hint,
	}
}

// Environment 返回最近一次探测结果（未探测时先探测）。
func (s *Service) Environment(ctx context.Context) Environment {
	return s.Probe(ctx)
}

// unitRecord 是 `systemctl list-units --output=json` 的一行。
type unitRecord struct {
	Unit        string `json:"unit"`
	Load        string `json:"load"`
	Active      string `json:"active"`
	Sub         string `json:"sub"`
	Description string `json:"description"`
}

// unitFileRecord 是 `systemctl list-unit-files --output=json` 的一行。
type unitFileRecord struct {
	UnitFile string  `json:"unit_file"`
	State    string  `json:"state"`
	Preset   *string `json:"preset"`
}

// Item 是服务列表的一行（字段显式，G-24；不用 map / any）。
type Item struct {
	// Name 是单元名（如 nginx.service）。
	Name string `json:"name"`
	// Description 是单元描述（取自 unit 文件 Description=）。
	Description string `json:"description"`
	// LoadState 是 LoadState（loaded / not-found / masked / error）。
	LoadState string `json:"load_state"`
	// ActiveState 是 ActiveState（active / inactive / failed / activating）。
	ActiveState string `json:"active_state"`
	// SubState 是 SubState（running / dead / exited / failed）。
	SubState string `json:"sub_state"`
	// Enabled 是 UnitFileState 归一后的自启状态：enabled / disabled / static / masked / unknown。
	Enabled string `json:"enabled"`
	// MainPID 是主进程 PID（无主进程为 0）。
	MainPID int `json:"main_pid"`
	// MemoryBytes 是 MemoryCurrent（不可得时为 -1，调用方按「无数据」渲染，不显示 0）。
	MemoryBytes int64 `json:"memory_bytes"`
}

// List 列出宿主 .service 单元，支持 all / running / stopped / failed 过滤。
func (s *Service) List(ctx context.Context, filter string) ([]Item, Environment, error) {
	env := s.Probe(ctx)
	if !env.Available {
		return nil, env, ErrUnsupported
	}
	norm, msg := NormalizeFilter(filter)
	if msg != "" {
		return nil, env, fmt.Errorf("%s", msg)
	}
	listCtx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	raw, err := s.exec.Run(listCtx, "systemctl", "list-units", "--type=service", "--all",
		"--no-pager", "--no-legend", "--output=json")
	if err != nil {
		return nil, env, err
	}
	var records []unitRecord
	if err := json.Unmarshal(raw, &records); err != nil {
		return nil, env, fmt.Errorf("解析 systemctl 输出失败: %w", err)
	}
	states := s.unitFileStates(ctx)
	items := make([]Item, 0, len(records))
	for _, record := range records {
		if !strings.HasSuffix(record.Unit, ".service") {
			continue
		}
		if !matchFilter(norm, record.Active) {
			continue
		}
		items = append(items, Item{
			Name:        record.Unit,
			Description: record.Description,
			LoadState:   record.Load,
			ActiveState: record.Active,
			SubState:    record.Sub,
			Enabled:     normalizeEnabled(states[record.Unit]),
			MainPID:     0,
			MemoryBytes: -1,
		})
	}
	// PID / 内存按需批量补齐：只对 running 的单元取，避免 N 次 exec。
	s.enrichRuntime(ctx, items)
	return items, env, nil
}

// matchFilter 按过滤条件判定一行是否入选。
func matchFilter(filter, active string) bool {
	switch filter {
	case "running":
		return active == "active"
	case "stopped":
		return active == "inactive"
	case "failed":
		return active == "failed"
	default:
		return true
	}
}

// normalizeEnabled 把 UnitFileState 归一到 UI 的四个取值。
func normalizeEnabled(state string) string {
	switch state {
	case "enabled", "enabled-runtime":
		return "enabled"
	case "disabled":
		return "disabled"
	case "static", "indirect", "generated", "alias":
		return "static"
	case "masked", "masked-runtime":
		return "masked"
	case "":
		return "unknown"
	default:
		return state
	}
}

// unitFileStates 取 unit → UnitFileState 映射；失败只降级为「未知」，不阻断列表。
func (s *Service) unitFileStates(ctx context.Context) map[string]string {
	states := make(map[string]string, 256)
	listCtx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	raw, err := s.exec.Run(listCtx, "systemctl", "list-unit-files", "--type=service",
		"--no-pager", "--no-legend", "--output=json")
	if err != nil {
		return states
	}
	var records []unitFileRecord
	if err := json.Unmarshal(raw, &records); err != nil {
		return states
	}
	for _, record := range records {
		states[record.UnitFile] = record.State
	}
	return states
}

// enrichRuntime 批量补齐 MainPID / MemoryCurrent。
//
// `systemctl show '*.service'` 一次输出全部单元的多组属性（空行分隔），比逐单元
// exec 少 N-1 次进程创建；失败时保持 0 / -1（= 无数据），不阻断列表。
func (s *Service) enrichRuntime(ctx context.Context, items []Item) {
	if len(items) == 0 {
		return
	}
	showCtx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	raw, err := s.exec.Run(showCtx, "systemctl", "show", "*.service",
		"-p", "Id", "-p", "MainPID", "-p", "MemoryCurrent", "--no-pager")
	if err != nil {
		return
	}
	index := make(map[string]int, len(items))
	for i := range items {
		index[items[i].Name] = i
	}
	var id string
	var pid int
	var mem int64 = -1
	flush := func() {
		if i, ok := index[id]; ok {
			items[i].MainPID = pid
			items[i].MemoryBytes = mem
		}
		id, pid, mem = "", 0, -1
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			flush()
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch key {
		case "Id":
			id = value
		case "MainPID":
			if parsed, err := strconv.Atoi(value); err == nil {
				pid = parsed
			}
		case "MemoryCurrent":
			// systemd 对不可得的内存回报 [not set] 或极大哨兵值，统一归到 -1。
			if parsed, err := strconv.ParseInt(value, 10, 64); err == nil && parsed >= 0 && parsed < 1<<50 {
				mem = parsed
			}
		}
	}
	flush()
}
