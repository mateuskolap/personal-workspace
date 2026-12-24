// Package agents prepara uma tarefa para um agente de codificação: acha os
// projetos, cria a worktree e abre o agente no Limux.
package agents

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/mateuskolap/personal-workspace/internal/core"
)

// Agent é um agente de codificação que roda no terminal.
type Agent struct {
	Bin, Name string
	Args      string // para os que precisam de um subcomando
	// HookFile é onde o "limux hooks setup" liga os avisos. Vazio: o Limux não
	// tem avisos para este agente.
	HookFile string
}

// Command é o que se digita para abrir o agente.
func (a Agent) Command() string { return strings.TrimSpace(a.Bin + " " + a.Args) }

var known = []Agent{
	{Bin: "claude", Name: "Claude Code", HookFile: "~/.claude/settings.json"},
	{Bin: "codex", Name: "Codex", HookFile: "~/.codex/hooks.json"},
	{Bin: "gemini", Name: "Gemini CLI", HookFile: "~/.gemini/settings.json"},
	{Bin: "agy", Name: "Antigravity", HookFile: "~/.gemini/config/hooks.json"},
	{Bin: "opencode", Name: "OpenCode", HookFile: "~/.config/opencode/plugins/limux-session.js"},
	{Bin: "copilot", Name: "GitHub Copilot"},
	{Bin: "cursor-agent", Name: "Cursor"},
	{Bin: "qwen", Name: "Qwen Code"},
	{Bin: "amp", Name: "Amp"},
	{Bin: "aider", Name: "Aider"},
	{Bin: "crush", Name: "Crush"},
	{Bin: "goose", Name: "Goose", Args: "session"},
}

// Installed devolve só os agentes que existem nesta máquina.
func Installed() []Agent {
	var out []Agent
	for _, a := range known {
		if installed(os.Getenv("PATH"), a.Bin) {
			out = append(out, a)
		}
	}
	return out
}

func installed(path, bin string) bool {
	for _, dir := range filepath.SplitList(path) {
		// O VS Code põe no PATH um "copilot" que só oferece a instalação.
		real, err := filepath.EvalSymlinks(filepath.Join(dir, bin))
		if err != nil || strings.Contains(real, "/copilot-shim/") {
			continue
		}
		if st, err := os.Stat(real); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return true
		}
	}
	return false
}

// Hooked diz se os avisos do Limux já estão ligados no agente.
func (a Agent) Hooked(e *core.Env) bool {
	b, err := os.ReadFile(e.Path(a.HookFile))
	return err == nil && strings.Contains(string(b), "limux")
}

// Last é o agente usado da última vez.
func Last(e *core.Env) string {
	b, _ := os.ReadFile(e.StateDir("ai-agent"))
	return strings.TrimSpace(string(b))
}

// Remember guarda a escolha para a próxima vez.
func Remember(e *core.Env, bin string) {
	if os.MkdirAll(e.StateDir(), 0o755) == nil {
		_ = os.WriteFile(e.StateDir("ai-agent"), []byte(bin+"\n"), 0o644) // é só uma conveniência
	}
}
