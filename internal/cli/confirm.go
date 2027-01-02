package cli

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"
)

// isTTYFile 判断文件是否为字符设备（终端）。
func isTTYFile(f *os.File) bool {
	if f == nil {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// confirmDecision 是可单测的确认决策：
//   - --yes 直接通过（仅代表跳过询问，不绕过任何安全校验）；
//   - JSON 模式或非交互（非 TTY）默认拒绝（调用方据此走“只输出计划”路径）；
//   - 交互模式读取一行，仅明确的 y/yes 视为同意；EOF/空/其它输入均为拒绝。
func confirmDecision(r io.Reader, interactive bool, jsonMode bool, yes bool, out io.Writer, prompt string) bool {
	if yes {
		return true
	}
	if jsonMode || !interactive || r == nil {
		return false
	}
	if out != nil {
		fmt.Fprintf(out, "%s [y/N]: ", prompt)
	}
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil && line == "" {
		return false
	}
	ans := strings.ToLower(strings.TrimSpace(line))
	return ans == "y" || ans == "yes"
}

// interactive 表示当前可进行终端交互询问（非 JSON 输出且 stdin/stdout 均为终端）。
func (a *App) interactive() bool {
	if a == nil || a.Printer == nil || a.Printer.JSON {
		return false
	}
	return isTTYFile(os.Stdin) && isTTYFile(os.Stdout)
}

// confirm 在终端询问用户；--yes 时直接返回 true。
func (a *App) confirm(prompt string) bool {
	return confirmDecision(os.Stdin, a.interactive(), a.Printer.JSON, a.Flags.Yes, a.Printer.Out, prompt)
}
