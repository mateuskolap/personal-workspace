package tui

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/mateuskolap/personal-workspace/internal/core"
	"github.com/mateuskolap/personal-workspace/internal/modules"
)

type calls struct{ args [][]string }

func fake(id string, state modules.State, c *calls, fail error) *modules.Module {
	run := func(e *core.Env, args []string) error {
		if err := e.WriteFile("~/"+id, []byte(strings.Join(args, ",")+e.Answers["nome"]), 0o644); err != nil {
			return err
		}
		if !e.DryRun {
			c.args = append(c.args, append([]string{id}, args...))
			return fail
		}
		return nil
	}
	return &modules.Module{ID: id, Name: "Módulo " + id, Summary: "resumo",
		Status: func(*core.Env) modules.Status {
			return modules.Status{State: state, Rows: []modules.Row{{Label: "Versão", Value: "1"}}}
		},
		Actions: []modules.Action{
			{ID: "use", Key: "t", Label: "trocar", Quick: true, Run: run, Choices: func(*core.Env) ([]modules.Choice, error) {
				return []modules.Choice{{Value: "1", Label: "1  (atual)"}, {Value: "2", Label: "2"}}, nil
			}},
			{ID: modules.Install, Key: "i", Label: "instalar", Run: run},
			{ID: "ext", Key: "e", Label: "extensões", Multi: true, Run: run, Choices: func(*core.Env) ([]modules.Choice, error) {
				return []modules.Choice{{Value: "a", Label: "a", On: true}, {Value: "b", Label: "b"}, {Value: "c", Label: "c", On: true}}, nil
			}},
			{ID: "nome", Key: "n", Label: "nomear", Run: run, Fields: func(*core.Env, []string) []modules.Field {
				return []modules.Field{{Key: "nome", Label: "Nome", Default: "ana"}}
			}},
			{ID: "wipe", Key: "x", Label: "apagar dados", Confirm: "Apaga tudo.", TypeToConfirm: "apagar", Run: run},
		}}
}

type harness struct {
	t *testing.T
	m *model
	c *calls
}

func start(t *testing.T, w, h int, fail error) *harness {
	t.Helper()
	c := &calls{}
	e := (&core.Env{Home: t.TempDir(), Repo: t.TempDir()}).With(context.Background(), nil, false)
	m := newModel(context.Background(), e, []*modules.Module{fake("um", modules.Installed, c, nil), fake("dois", modules.Missing, c, fail), fake("tres", modules.Missing, c, nil)})
	x := &harness{t, m, c}
	x.send(tea.WindowSizeMsg{Width: w, Height: h})
	x.run(m.refresh())
	return x
}

func (x *harness) send(msg tea.Msg) {
	x.t.Helper()
	_, cmd := x.m.Update(msg)
	x.run(cmd)
}

// run executa os comandos do Bubble Tea até acabarem, menos animações.
func (x *harness) run(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	ch := make(chan tea.Msg, 1)
	go func() { ch <- cmd() }()
	select {
	case msg := <-ch:
		if b, ok := msg.(tea.BatchMsg); ok {
			for _, c := range b {
				x.run(c)
			}
		} else if msg != nil && reflect.TypeOf(msg).PkgPath() == reflect.TypeOf(statusMsg{}).PkgPath() {
			x.send(msg)
		}
	case <-time.After(300 * time.Millisecond): // cursor piscando
	}
}

func (x *harness) keys(ks ...string) {
	x.t.Helper()
	special := map[string]rune{"enter": tea.KeyEnter, "esc": tea.KeyEscape, "down": tea.KeyDown, "up": tea.KeyUp, "tab": tea.KeyTab}
	for _, k := range ks {
		if c, ok := special[k]; ok {
			x.send(tea.KeyPressMsg{Code: c})
			continue
		}
		if k == "space" {
			x.send(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
			continue
		}
		x.send(tea.KeyPressMsg{Code: []rune(k)[0], Text: k})
	}
}

func (x *harness) screen() string { return ansi.Strip(x.m.View().Content) }

func (x *harness) sees(parts ...string) {
	x.t.Helper()
	s := x.screen()
	for _, p := range parts {
		if !strings.Contains(s, p) {
			x.t.Fatalf("não vi %q em:\n%s", p, s)
		}
	}
}

// click encontra um texto na tela e clica nele.
func (x *harness) click(text string) {
	x.t.Helper()
	for y, l := range strings.Split(x.screen(), "\n") {
		if i := strings.Index(l, text); i >= 0 {
			x.send(tea.MouseClickMsg{X: lipgloss.Width(l[:i]), Y: y, Button: tea.MouseLeft})
			return
		}
	}
	x.t.Fatalf("não achei %q para clicar em:\n%s", text, x.screen())
}

func (x *harness) called(want ...[]string) {
	x.t.Helper()
	if !reflect.DeepEqual(x.c.args, want) {
		x.t.Fatalf("chamadas %v, queria %v", x.c.args, want)
	}
}

func TestQuickAction(t *testing.T) {
	x := start(t, 100, 30, nil)
	x.keys("down", "down", "down")
	x.sees("Módulo um", "● instalado", "[t] trocar")
	x.keys("t", "down", "enter")
	x.sees("Concluído")
	x.called([]string{"um", "2"})
	x.keys("enter")
	x.sees("[t] trocar")
}

func TestMouse(t *testing.T) {
	x := start(t, 100, 30, nil)
	x.click("Módulo um")
	x.sees("[t] trocar")
	x.click("[t] trocar")
	x.click("  2")
	x.called([]string{"um", "2"})
	x.click("[enter] fechar")
	x.click("[e] extensões")
	x.click("[ ] b")
	x.click("[✓] a")
	x.click("[enter] continuar")
	x.sees("O que será feito", "~/um")
	x.click("[enter] confirmar")
	x.called([]string{"um", "2"}, []string{"um", "-a", "b"})
}

func TestBatchInstallAndRetry(t *testing.T) {
	x := start(t, 100, 30, errors.New("deu errado"))
	x.sees("1 de 3 módulos instalados", "Falta instalar")
	x.keys("i")
	x.sees("Marque os módulos")
	x.keys("a", "i")
	x.sees("O que será feito", "~/dois", "~/tres")
	x.called()
	x.keys("enter")
	x.sees("Terminou com falhas", "Módulo dois: deu errado", "✓ Módulo tres", "[r] tentar de novo")
	x.called([]string{"dois"}, []string{"tres"})
	if len(x.m.failed()) != 1 {
		t.Fatal("falhas erradas")
	}
	x.keys("r")
	if len(x.m.job.mods) != 1 || x.m.job.mods[0].ID != "dois" {
		t.Error("devia repetir só o que falhou")
	}
}

func TestEscapeRunsNothing(t *testing.T) {
	x := start(t, 100, 30, nil)
	x.keys("down", "down", "down", "i")
	x.sees("O que será feito")
	x.keys("esc")
	x.sees("[i] instalar")
	x.keys("n", "esc", "t", "esc")
	x.called()
}

func TestTypeToConfirm(t *testing.T) {
	x := start(t, 100, 30, nil)
	x.keys("down", "down", "down", "x")
	x.sees("Apaga tudo.", "Digite apagar")
	x.keys("enter")
	x.keys("a", "p", "enter")
	x.called()
	x.keys("a", "g", "a", "r", "enter")
	x.called([]string{"um"})
}

func TestFields(t *testing.T) {
	x := start(t, 100, 30, nil)
	x.keys("down", "down", "down", "n")
	x.sees("Nome", "ana")
	x.keys("s", "enter", "enter")
	x.called([]string{"um"})
	if got := x.m.answers()["nome"]; got != "anas" {
		t.Errorf("resposta %q", got)
	}
}

func TestMissingModuleOnlyOffersInstall(t *testing.T) {
	x := start(t, 100, 30, nil)
	x.keys("down", "down", "down", "down")
	if s := x.screen(); strings.Contains(s, "[t] trocar") || !strings.Contains(s, "[i] instalar") {
		t.Errorf("ações erradas:\n%s", s)
	}
	x.keys("t")
	x.sees("Instale primeiro")
}

// Nenhuma tela pode passar do tamanho da janela, ou o terminal desalinha.
func TestFitsWindow(t *testing.T) {
	for _, size := range [][2]int{{70, 16}, {80, 24}, {200, 60}, {40, 10}} {
		x := start(t, size[0], size[1], errors.New(strings.Repeat("erro comprido ", 30)))
		check := func(where string) {
			t.Helper()
			lines := strings.Split(x.m.View().Content, "\n")
			if len(lines) > size[1] {
				t.Errorf("%s em %v: %d linhas", where, size, len(lines))
			}
			for _, l := range lines {
				if w := lipgloss.Width(l); w > size[0] && size[0] >= minWidth {
					t.Errorf("%s em %v: linha com %d colunas: %q", where, size, w, ansi.Strip(l))
				}
			}
		}
		check("início")
		x.keys("a", "i")
		check("resumo")
		x.keys("enter")
		check("resultado")
		x.keys("enter", "down")
		check("sincronizar")
		x.keys("down")
		check("diagnóstico")
		x.keys("down")
		check("módulo")
		x.keys("e")
		check("opções")
	}
}

// O menu segue as categorias; a instalação continua na ordem das dependências.
func TestMenuGroups(t *testing.T) {
	c := &calls{}
	git, php := fake("git", modules.Missing, c, nil), fake("php", modules.Missing, c, nil)
	git.Group, php.Group = modules.GroupCode, modules.GroupLanguages
	e := (&core.Env{Home: t.TempDir(), Repo: t.TempDir()}).With(context.Background(), nil, false)
	x := &harness{t, newModel(context.Background(), e, []*modules.Module{git, php}), c}
	x.send(tea.WindowSizeMsg{Width: 100, Height: 30})
	x.run(x.m.refresh())

	s, last := x.screen(), -1
	for _, want := range []string{modules.GroupLanguages, "○ Módulo php", modules.GroupCode, "○ Módulo git"} {
		i := strings.Index(s, want)
		if i <= last {
			t.Fatalf("%q fora de ordem em:\n%s", want, s)
		}
		last = i
	}
	x.keys("down", "down", "down")
	if id := x.m.module().ID; id != "php" {
		t.Errorf("primeiro do menu: %s", id)
	}
	x.click("○ Módulo git")
	if id := x.m.module().ID; id != "git" {
		t.Errorf("o clique abriu %s", id)
	}
	x.keys("up", "up", "up", "up", "a", "i", "enter")
	x.called([]string{"git"}, []string{"php"})
}

func TestCleanLog(t *testing.T) {
	if got := clean("\x1b[31ma\x1b[0m\r\nb 10%\rb 100%\nc\td\x07"); got != "a\nb 100%\nc    d" {
		t.Errorf("%q", got)
	}
}
