package tui

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/mateuskolap/personal-workspace/internal/core"
)

type aiHarness struct {
	t *testing.T
	m *aiModel
}

func startAI(t *testing.T, w, h int) *aiHarness {
	t.Helper()
	home, bin := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("LIMUX_SOCKET", "")
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	for _, a := range []string{"claude", "codex"} {
		if err := os.WriteFile(filepath.Join(bin, a), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{"loja", "blog"} {
		dir := filepath.Join(home, "Dev", p)
		script := `git init -q -b main "$0" && cd "$0" && git -c user.name=t -c user.email=t@e.com commit -q --allow-empty -m um && git branch antiga`
		if out, err := exec.Command("sh", "-c", script, dir).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	e := (&core.Env{Home: home}).With(context.Background(), nil, false)
	x := &aiHarness{t, newAssistant(e)}
	x.m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	return x
}

// keys tecla e, no fim, espera o trabalho em segundo plano.
func (x *aiHarness) keys(ks ...string) {
	x.t.Helper()
	special := map[string]rune{"enter": tea.KeyEnter, "esc": tea.KeyEscape, "down": tea.KeyDown, "tab": tea.KeyTab}
	for _, k := range ks {
		var msgs []tea.KeyPressMsg
		if c, ok := special[k]; ok {
			msgs = append(msgs, tea.KeyPressMsg{Code: c})
		} else {
			for _, r := range k {
				msgs = append(msgs, tea.KeyPressMsg{Code: r, Text: string(r)})
			}
		}
		for _, msg := range msgs {
			_, cmd := x.m.Update(msg)
			if x.m.step == aiWork && cmd != nil {
				x.m.Update(cmd())
			}
		}
	}
}

func (x *aiHarness) sees(parts ...string) {
	x.t.Helper()
	s := ansi.Strip(x.m.View().Content)
	for _, p := range parts {
		if !strings.Contains(s, p) {
			x.t.Fatalf("não vi %q em:\n%s", p, s)
		}
	}
}

func TestAssistantNewWorktree(t *testing.T) {
	x := startAI(t, 80, 20)
	x.sees("Qual projeto?", "loja", "blog")
	x.keys("loj", "enter")
	x.sees("Onde trabalhar?", "Nova worktree", "branch main")
	x.keys("enter", "enter")
	x.sees("Escreva o nome da tarefa")
	x.keys("Validar CPF")
	x.sees("feat/validar-cpf", "~/Dev/worktrees/loja/feat-validar-cpf", "a partir de  main")
	x.keys("enter")
	x.sees("Claude Code", "Codex", "Só o terminal")
	if strings.Contains(ansi.Strip(x.m.View().Content), "Gemini") {
		t.Error("mostrou um agente que não está instalado")
	}
	x.keys("codex", "enter")
	if !x.m.done || x.m.agent.Bin != "codex" || !core.Exists(x.m.e.Path("~/Dev/worktrees/loja/feat-validar-cpf")) {
		t.Fatalf("done=%v agente=%q err=%v\n%s", x.m.done, x.m.agent.Bin, x.m.err, x.m.log)
	}
	// O último agente usado vem primeiro.
	again := &aiHarness{t, newAssistant(x.m.e)}
	again.m.Update(tea.WindowSizeMsg{Width: 80, Height: 20})
	again.keys("loja", "enter", "continuar", "enter")
	again.sees("> Codex", "feat/validar-cpf")
}

func TestAssistantBackAndErrors(t *testing.T) {
	x := startAI(t, 80, 20)
	x.keys("loja", "enter", "enter", "Antiga")
	x.keys("esc", "esc")
	x.sees("Qual projeto?")
	x.keys("loja", "enter", "já existe", "enter")
	x.sees("Qual branch?", "antiga")
	x.keys("esc")

	// A pasta de destino já existe.
	if err := os.MkdirAll(x.m.e.Path("~/Dev/worktrees/loja/feat-x"), 0o755); err != nil {
		t.Fatal(err)
	}
	x.keys("enter", "x", "enter", "enter")
	x.sees("Não deu certo", "já existe")
	x.keys("enter")
	x.sees("Onde trabalhar?")
	if x.m.done || x.m.err != nil {
		t.Error("devia poder tentar de novo")
	}
}

func TestAssistantFitsWindow(t *testing.T) {
	for _, size := range [][2]int{{40, 10}, {78, 18}, {200, 50}} {
		x := startAI(t, size[0], size[1])
		check := func() {
			t.Helper()
			lines := strings.Split(x.m.View().Content, "\n")
			if len(lines) > size[1] {
				t.Errorf("%v: %d linhas", size, len(lines))
			}
			for _, l := range lines {
				if lipgloss.Width(l) > size[0] {
					t.Errorf("%v: linha larga: %q", size, ansi.Strip(l))
				}
			}
		}
		check()
		for _, k := range []string{"enter", "enter", "nome bem comprido para a tarefa caber em qualquer janela", "enter"} {
			x.keys(k)
			check()
		}
	}
}
