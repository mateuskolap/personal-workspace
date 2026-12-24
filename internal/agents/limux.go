package agents

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/mateuskolap/personal-workspace/internal/core"
)

// InLimux diz se este terminal é do Limux.
func InLimux() bool { return os.Getenv("LIMUX_SOCKET") != "" }

// limux faz um pedido à janela aberta.
func limux(e *core.Env, method string, params map[string]any, out any) error {
	req, err := json.Marshal(map[string]any{"method": method, "params": params})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(e.Ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "limux", "--json", "--request", string(req))
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if s := strings.TrimSpace(stderr.String()); s != "" {
			err = errors.New(s)
		}
		return fmt.Errorf("limux %s: %w", method, err)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(stdout.Bytes(), out)
}

// OpenDirs são as pastas abertas no Limux, com o workspace de cada uma.
func OpenDirs(e *core.Env) map[string]string {
	var r struct {
		Workspaces []struct {
			Ref string `json:"workspace_ref"`
			Cwd string `json:"cwd"`
		} `json:"workspaces"`
	}
	open := map[string]string{}
	if !e.Has("limux") || limux(e, "workspace.list", map[string]any{}, &r) != nil {
		return open // fechado
	}
	for _, w := range r.Workspaces {
		open[w.Cwd] = w.Ref
	}
	return open
}

// Select mostra um workspace que já está aberto.
func Select(e *core.Env, ref string) error {
	return limux(e, "workspace.select", map[string]any{"workspace_id": ref}, nil)
}

// Open abre a pasta em um workspace novo, no grupo do projeto, com o agente e,
// ao lado, a instalação das dependências. Os dois comandos podem ser vazios.
func Open(e *core.Env, p Project, w Worktree, agent, setup string) error {
	name := w.Branch
	if name == "" || w.Main {
		name = p.Name
	}
	params := map[string]any{"name": name, "cwd": w.Dir}
	if agent != "" {
		params["command"] = agent
	}
	var ws struct {
		Ref string `json:"workspace_ref"`
	}
	if err := limux(e, "workspace.create", params, &ws); err != nil {
		return err
	}
	if err := group(e, p.Name, ws.Ref); err != nil {
		e.Log("! %v", err) // o workspace abriu; só ficou fora do grupo
	}
	if setup == "" {
		return nil
	}
	var r struct {
		Panes []struct {
			Ref string `json:"pane_ref"`
		} `json:"panes"`
	}
	in := map[string]any{"workspace_id": ws.Ref}
	if err := limux(e, "pane.list", in, &r); err != nil {
		return err
	}
	if err := limux(e, "pane.create", map[string]any{"workspace_id": ws.Ref, "direction": "right", "command": setup}, nil); err != nil {
		return err
	}
	if len(r.Panes) == 0 {
		return nil
	}
	// O painel novo toma o cursor; ele tem de ficar no agente.
	return limux(e, "pane.focus", map[string]any{"workspace_id": ws.Ref, "pane_id": r.Panes[0].Ref}, nil)
}

func group(e *core.Env, name, workspace string) error {
	var r struct {
		Groups []struct {
			Ref  string `json:"group_ref"`
			Name string `json:"name"`
		} `json:"groups"`
	}
	if err := limux(e, "workspace.group_list", map[string]any{}, &r); err != nil {
		return err
	}
	for _, g := range r.Groups {
		if g.Name == name {
			return limux(e, "workspace.set_group", map[string]any{"workspace_id": workspace, "group_id": g.Ref}, nil)
		}
	}
	return limux(e, "workspace.group_create", map[string]any{"name": name, "workspace_ids": []string{workspace}}, nil)
}

// FirstStart diz se é a primeira vez que isto é chamado desde que o Limux
// abriu. Cada abertura cria um socket novo, e é ele que identifica a janela.
func FirstStart(e *core.Env) bool {
	st, err := os.Stat(os.Getenv("LIMUX_SOCKET"))
	if err != nil {
		return false
	}
	id := fmt.Sprint(st.ModTime().UnixNano())
	mark := e.StateDir("ai-start")
	if b, _ := os.ReadFile(mark); string(b) == id {
		return false
	}
	return os.MkdirAll(e.StateDir(), 0o755) == nil && os.WriteFile(mark, []byte(id), 0o644) == nil
}

// CloseTerminal fecha o terminal em que o ws está rodando.
func CloseTerminal(e *core.Env) error {
	return limux(e, "surface.close", map[string]any{
		"workspace_id": os.Getenv("LIMUX_WORKSPACE_ID"), "surface_id": os.Getenv("LIMUX_SURFACE_ID"),
	}, nil)
}
