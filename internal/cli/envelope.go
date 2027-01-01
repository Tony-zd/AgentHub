// Package cli 实现 AgentHub 的 Cobra 命令树与统一输出。
//
// 规范来源：docs/design/08-cli-specification.md。
package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"agenthub.dev/agenthub/internal/errors"
)

// Envelope 是 --output json 的统一信封（08 §5）。
type Envelope struct {
	SchemaVersion int               `json:"schema_version"`
	OK            bool              `json:"ok"`
	Command       string            `json:"command"`
	Data          any               `json:"data"`
	Warnings      []errors.Warning  `json:"warnings"`
	Error         *errors.Error     `json:"error"`
}

// NewEnvelope 构造成功信封。
func NewEnvelope(command string, data any, warnings ...errors.Warning) *Envelope {
	if warnings == nil {
		warnings = []errors.Warning{}
	}
	return &Envelope{
		SchemaVersion: 1,
		OK:            true,
		Command:       command,
		Data:          data,
		Warnings:      warnings,
		Error:         nil,
	}
}

// NewErrorEnvelope 构造失败信封。
func NewErrorEnvelope(command string, e *errors.Error, warnings ...errors.Warning) *Envelope {
	if warnings == nil {
		warnings = []errors.Warning{}
	}
	return &Envelope{
		SchemaVersion: 1,
		OK:            false,
		Command:       command,
		Data:          nil,
		Warnings:      warnings,
		Error:         e,
	}
}

// WriteJSON 把信封写到 w（紧凑但可读）。
func WriteJSON(w io.Writer, env *Envelope) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(env)
}

// Printer 负责 text/json 两种输出。
type Printer struct {
	Out    io.Writer
	ErrOut io.Writer
	JSON   bool
}

// NewPrinter 构造 Printer。
func NewPrinter(jsonMode bool) *Printer {
	return &Printer{Out: os.Stdout, ErrOut: os.Stderr, JSON: jsonMode}
}

// Text 以人读方式输出一行（JSON 模式下静默，改由 PrintJSON 输出）。
func (p *Printer) Text(format string, args ...any) {
	if p.JSON {
		return
	}
	fmt.Fprintf(p.Out, format+"\n", args...)
}

// PrintJSON 输出 JSON 信封。
func (p *Printer) PrintJSON(env *Envelope) error {
	return WriteJSON(p.Out, env)
}
