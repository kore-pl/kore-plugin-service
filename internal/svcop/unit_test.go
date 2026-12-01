package svcop

import "testing"

// TestValidateUnitNameAccepts 覆盖真实存在的单元名形态：普通、模板实例、带冒号、定时器与 socket。
func TestValidateUnitNameAccepts(t *testing.T) {
	for _, name := range []string{
		"nginx.service", "ssh.service", "kore.service",
		"getty@tty1.service", "systemd-fsck@dev-disk-bypart1.service",
		"dbus.socket", "logrotate.timer", "a.service", "A1_-:.service",
	} {
		got, msg := ValidateUnitName(name)
		if msg != "" {
			t.Fatalf("%q 应合法，却被拒：%s", name, msg)
		}
		if got != name {
			t.Fatalf("%q 归一化后变成 %q", name, got)
		}
	}
}

// TestValidateUnitNameRejects 是注入面的核心断言：glob、路径、空白、错误后缀一律拒绝。
func TestValidateUnitNameRejects(t *testing.T) {
	cases := map[string]string{
		"":                  "空名",
		"   ":               "纯空白",
		"*":                 "glob",
		"*.service":         "glob 后缀",
		"../etc/passwd":     "路径穿越",
		"/etc/systemd/x":    "绝对路径",
		"nginx":             "缺后缀",
		"nginx.conf":        "错误后缀",
		"nginx.service; rm": "命令拼接",
		"nginx service":     "含空格",
		"$(id).service":     "命令替换",
		"`id`.service":      "反引号",
		"nginx.service|id":  "管道",
		"nginx\tservice":    "制表符",
	}
	for name, label := range cases {
		if _, msg := ValidateUnitName(name); msg == "" {
			t.Fatalf("%s（%q）必须被拒绝", label, name)
		}
	}
	// 超长名单独构造（避免上面的字面量难读）。
	long := make([]byte, 300)
	for i := range long {
		long[i] = 'a'
	}
	if _, msg := ValidateUnitName(string(long) + ".service"); msg == "" {
		t.Fatal("超长单元名必须被拒绝")
	}
}

// TestCheckProtection 覆盖保护名单：精确名、模板实例、前缀族与普通单元。
func TestCheckProtection(t *testing.T) {
	for _, unit := range []string{
		"kore.service", "ssh.service", "sshd.socket", "systemd-journald.service",
		"dbus.service", "docker.service", "nginx.service", "polkit.service",
	} {
		protection := CheckProtection(unit)
		if !protection.Protected {
			t.Fatalf("%q 必须在保护名单内", unit)
		}
		if !protection.RequiresAck {
			t.Fatalf("%q 必须要求二次确认", unit)
		}
		if protection.Reason == "" {
			t.Fatalf("%q 必须有保护原因", unit)
		}
	}
	// 前缀族：未逐条枚举的 systemd-* / dbus-* 也必须受保护。
	for _, unit := range []string{"systemd-some-new-thing.service", "dbus-whatever.socket"} {
		if !CheckProtection(unit).Protected {
			t.Fatalf("%q 属于保护前缀族，必须受保护", unit)
		}
	}
	// 内核 ADR-0073 §3.3 形状层保护名单的 socket / 实例形态必须在插件层同步命中，
	// 否则「形状层拒绝 + 插件层二次校验」的双保险出现缺口。
	for _, unit := range []string{
		"dbus.socket", "ssh.socket", "sshd@eth0.service", "ssh@tty1.service",
		"systemd-journald.socket", "kore.service",
	} {
		protection := CheckProtection(unit)
		if !protection.Protected || !protection.RequiresAck {
			t.Fatalf("%q 命中内核保护名单，插件层必须拒绝且要求二次确认：%+v", unit, protection)
		}
	}
	if CheckProtection("myapp.service").Protected {
		t.Fatal("普通业务单元不应被标记为受保护")
	}
}

// TestNormalizeFilter 校验过滤白名单：非法值必须报错，不能静默当 all。
func TestNormalizeFilter(t *testing.T) {
	valid := map[string]string{"": "all", "all": "all", "running": "running",
		"stopped": "stopped", "failed": "failed", "  RUNNING ": "running"}
	for input, want := range valid {
		got, msg := NormalizeFilter(input)
		if msg != "" {
			t.Fatalf("%q 应合法，却被拒：%s", input, msg)
		}
		if got != want {
			t.Fatalf("%q 归一为 %q，期望 %q", input, got, want)
		}
	}
	for _, input := range []string{"active", "dead", "failed; rm -rf /", "all ", "1"} {
		if _, msg := NormalizeFilter(input); msg == "" && input != "all " {
			t.Fatalf("%q 必须被拒绝", input)
		}
	}
}
