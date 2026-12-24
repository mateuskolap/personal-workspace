// Package cli implementa os comandos do ws fora da interface.
package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/mateuskolap/personal-workspace/internal/agents"
	"github.com/mateuskolap/personal-workspace/internal/core"
	"github.com/mateuskolap/personal-workspace/internal/modules"
	"github.com/mateuskolap/personal-workspace/internal/tui"
)

type app struct {
	e      *core.Env
	all    []*modules.Module
	in     *bufio.Reader
	tty    bool
	dryRun bool
	yes    bool
	every  bool
}

var errFailed = errors.New("alguns módulos falharam")

// IsTerminal diz se um arquivo é um terminal.
func IsTerminal(f *os.File) bool {
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0 && os.Getenv("TERM") != "dumb"
}

// Run executa um comando do ws.
func Run(ctx context.Context, e *core.Env, args []string) error {
	a := &app{e: e, all: modules.All(), in: bufio.NewReader(os.Stdin), tty: IsTerminal(os.Stdin)}
	var rest []string
	for i, s := range args {
		if s == "--" {
			rest = append(rest, args[i+1:]...)
			break
		}
		switch s {
		case "--dry-run":
			a.dryRun = true
		case "--yes", "-y":
			a.yes = true
		case "--all":
			a.every = true
		case "--help", "-h":
			return a.help(rest)
		default:
			rest = append(rest, s)
		}
	}
	if len(rest) == 0 {
		return a.help(nil)
	}
	cmd, rest := rest[0], rest[1:]
	switch cmd {
	case "help":
		return a.help(rest)
	case "status":
		return a.status(rest)
	case "install", "update", "config", "remove":
		return a.many(ctx, cmd, rest)
	case "sync":
		return a.sync(ctx)
	case "doctor":
		return a.doctor()
	case "restore":
		return a.restore(ctx, rest)
	case "ai":
		return a.ai(ctx, rest)
	}
	m := modules.Find(a.all, cmd)
	if m == nil {
		return fmt.Errorf("comando desconhecido: %s (veja ws help)", cmd)
	}
	if len(rest) == 0 {
		return a.status([]string{m.ID})
	}
	act := m.Action(rest[0])
	if act == nil {
		_ = a.help([]string{m.ID})
		return fmt.Errorf("%s não tem a ação %q", m.Name, rest[0])
	}
	return a.action(ctx, m, act, rest[1:])
}

func (a *app) help(args []string) error {
	if len(args) > 0 {
		m := modules.Find(a.all, args[0])
		if m == nil {
			return fmt.Errorf("módulo desconhecido: %s", args[0])
		}
		fmt.Printf("%s: %s\n\n", m.Name, m.Summary)
		for _, act := range m.Actions {
			fmt.Printf("  %-46s %s\n", strings.TrimSpace("ws "+m.ID+" "+act.ID+" "+act.Usage), act.Label)
		}
		return nil
	}
	fmt.Print(`ws: o seu ambiente de trabalho em um só app

  ws                          abre a interface
  ws status [módulo...]       mostra a situação
  ws install --all            instala tudo o que falta (ou: ws install php node)
  ws update [módulo...]       atualiza o que está instalado
  ws config <módulo...>       aplica as configurações do repositório
  ws remove <módulo...>       remove
  ws sync                     compara as configurações e grava no Git
  ws doctor                   procura problemas
  ws restore [backup]         lista ou restaura backups
  ws ai [projeto]             prepara uma worktree e abre um agente de IA nela
  ws <módulo> <ação>          por exemplo: ws php use 8.4
  ws help <módulo>            mostra as ações de um módulo

Opções: --dry-run (só mostra o que faria), --yes (não pergunta)

Módulos:
`)
	for _, m := range a.all {
		fmt.Printf("  %-10s %s\n", m.ID, m.Summary)
	}
	return nil
}

func (a *app) ask(question, def string) string {
	if def != "" {
		question += " [" + def + "]"
	}
	fmt.Print(question + ": ")
	type answer struct {
		line string
		err  error
	}
	ch := make(chan answer, 1)
	go func() {
		line, err := a.in.ReadString('\n')
		ch <- answer{line, err}
	}()
	select {
	case <-a.e.Ctx.Done(): // Ctrl+C no meio de uma pergunta
		fmt.Println()
		os.Exit(130)
	case r := <-ch:
		if r.err != nil {
			fmt.Println()
		}
		if line := strings.TrimSpace(r.line); line != "" {
			return line
		}
	}
	return def
}

// confirm só dá certo com uma resposta clara; sem terminal, a resposta é não.
func (a *app) confirm(question string) bool {
	if a.yes {
		return true
	}
	return a.tty && strings.HasPrefix(strings.ToLower(a.ask(question+" (s/N)", "")), "s")
}

func (a *app) askFields(e *core.Env, args []string, acts ...*modules.Action) {
	if !a.tty || a.yes || a.dryRun {
		return
	}
	for _, act := range acts {
		if act == nil || act.Fields == nil {
			continue
		}
		for _, f := range act.Fields(e, args) {
			if e.Answers[f.Key] == "" {
				e.Answers[f.Key] = a.ask(f.Label, f.Default)
			}
		}
	}
}

// start prepara uma execução com registro em arquivo.
func (a *app) start(ctx context.Context) (*core.Env, func(), error) {
	if a.dryRun {
		e := a.e.With(ctx, os.Stdout, true)
		return e, e.Close, nil
	}
	f, err := a.e.LogFile()
	if err != nil {
		return nil, nil, err
	}
	e := a.e.With(ctx, io.MultiWriter(os.Stdout, f), false)
	return e, func() { e.Close(); f.Close() }, nil
}

func (a *app) action(ctx context.Context, m *modules.Module, act *modules.Action, args []string) error {
	if act.Confirm != "" && !a.dryRun {
		fmt.Println(act.Confirm)
		if !a.confirm(fmt.Sprintf("%s: %s %s?", m.Name, act.Label, strings.Join(args, " "))) {
			return errors.New("cancelado")
		}
		// Apagar dados sempre pede a palavra, mesmo com --yes.
		if w := act.TypeToConfirm; w != "" && (!a.tty || a.ask(fmt.Sprintf("Digite %q para confirmar", w), "") != w) {
			return errors.New("cancelado")
		}
	}
	e, done, err := a.start(ctx)
	if err != nil {
		return err
	}
	defer done()
	a.askFields(e, args, act)
	if err := act.Run(e, args); err != nil {
		return err
	}
	if e.Changes() == 0 {
		fmt.Println("Nada a fazer.")
	}
	return nil
}

func (a *app) many(ctx context.Context, action string, ids []string) error {
	if len(ids) == 0 {
		if !a.every && action != modules.Update {
			return fmt.Errorf("diga quais módulos, ou use --all: ws %s --all", action)
		}
		if a.every && action == modules.Remove {
			return errors.New("para sua segurança, diga quais módulos remover")
		}
		for _, m := range a.all {
			installed := action != modules.Install && m.Status(a.e).State != modules.Missing
			if installed || (action == modules.Install && !m.Optional) {
				ids = append(ids, m.ID)
			}
		}
	}
	var mods []*modules.Module
	if action == modules.Install {
		var err error
		if mods, err = modules.Order(a.all, ids, func(m *modules.Module) modules.State { return m.Status(a.e).State }); err != nil {
			return err
		}
	} else {
		for _, id := range ids {
			m := modules.Find(a.all, id)
			if m == nil {
				return fmt.Errorf("módulo desconhecido: %s", id)
			}
			mods = append(mods, m)
		}
	}
	if action == modules.Remove {
		for _, m := range mods {
			if err := a.action(ctx, m, m.Action(modules.Remove), nil); err != nil {
				return fmt.Errorf("%s: %w", m.Name, err)
			}
		}
		return nil
	}
	if !a.dryRun && !a.yes {
		plan := a.e.With(ctx, os.Stdout, true)
		fmt.Println("O que será feito:")
		results := modules.RunMany(plan, mods, action, nil)
		plan.Close()
		if plan.Changes() == 0 {
			if err := failures(results); err != nil {
				return err
			}
			fmt.Println("\nTudo pronto, nada a fazer.")
			return nil
		}
		fmt.Println()
		if !a.confirm("Continuar?") {
			return errors.New("cancelado")
		}
	}
	e, done, err := a.start(ctx)
	if err != nil {
		return err
	}
	defer done()
	var acts []*modules.Action
	for _, m := range mods {
		acts = append(acts, m.Action(action))
	}
	a.askFields(e, nil, acts...)
	for {
		results := modules.RunMany(e, mods, action, nil)
		fmt.Println("\nResumo")
		mods = nil
		for _, r := range results {
			switch {
			case r.Err != nil:
				mods = append(mods, r.Module)
				fmt.Printf("  ✗ %-18s %s\n", r.Module.Name, modules.OneLine(r.Err))
			case r.Changes == 0:
				fmt.Printf("  · %-18s sem mudanças\n", r.Module.Name)
			case a.dryRun:
				fmt.Printf("  ~ %-18s %s\n", r.Module.Name, modules.Count(r.Changes, "mudança", "mudanças"))
			default:
				fmt.Printf("  ✓ %-18s pronto\n", r.Module.Name)
			}
		}
		if len(mods) == 0 {
			if !a.dryRun && e.Changes() > 0 {
				fmt.Println("\nAbra um terminal novo para usar o que foi instalado.")
			}
			return nil
		}
		if a.dryRun || a.yes || !a.tty || ctx.Err() != nil || !a.confirm("\nTentar de novo o que falhou?") {
			return failures(results)
		}
	}
}

func failures(results []modules.Result) error {
	for _, r := range results {
		if r.Err != nil {
			return errFailed
		}
	}
	return nil
}

func (a *app) status(ids []string) error {
	mods := a.all
	if len(ids) > 0 {
		mods = nil
		for _, id := range ids {
			m := modules.Find(a.all, id)
			if m == nil {
				return fmt.Errorf("módulo desconhecido: %s", id)
			}
			mods = append(mods, m)
		}
	}
	list := make([]modules.Status, len(mods))
	var wg sync.WaitGroup
	for i, m := range mods {
		wg.Go(func() { list[i] = m.Check(a.e) })
	}
	wg.Wait()
	for i, m := range mods {
		s := list[i]
		mark := map[modules.State]string{modules.Installed: "●", modules.Partial: "◐", modules.Missing: "○"}[s.State]
		line := fmt.Sprintf("%s %-20s %s", mark, m.Name, s.State)
		if s.Update != "" {
			line += "  ↑ " + s.Update
		}
		if s.Changes > 0 {
			line += "  (" + modules.Count(s.Changes, "mudança", "mudanças") + ")"
		}
		fmt.Println(line)
		if len(ids) == 0 {
			continue
		}
		for _, r := range s.Rows {
			fmt.Printf("    %-18s %s\n", r.Label, r.Value)
		}
		for _, n := range s.Notes {
			fmt.Println("    ! " + n)
		}
	}
	return nil
}

func (a *app) doctor() error {
	problems := 0
	for _, f := range modules.Doctor(a.e) {
		if f.OK {
			fmt.Println("✓ " + f.Text)
			continue
		}
		problems++
		fmt.Println("✗ " + f.Text)
		fmt.Println("    " + f.Fix)
	}
	if problems > 0 {
		return fmt.Errorf("%d para resolver", problems)
	}
	return nil
}

// ai abre o assistente de tarefas. Com --start, que vem do init.bash, só na
// primeira vez desde que o Limux abriu.
func (a *app) ai(ctx context.Context, args []string) error {
	start := len(args) == 1 && args[0] == "--start"
	if start {
		if !agents.InLimux() || !agents.FirstStart(a.e) {
			return nil
		}
		args = nil
	}
	if len(args) > 1 || (len(args) == 1 && strings.HasPrefix(args[0], "-")) {
		return errors.New("use: ws ai [pasta do projeto]")
	}
	if !a.tty {
		return errors.New("o assistente precisa de um terminal")
	}
	dir := "."
	if len(args) == 1 {
		dir = a.e.Path(args[0])
		if _, ok := agents.ProjectAt(a.e, dir); !ok {
			return fmt.Errorf("%s não é um repositório Git", args[0])
		}
	}
	e := a.e.With(ctx, os.Stdout, a.dryRun)
	defer e.Close()
	opened, err := tui.Assistant(ctx, e, dir)
	if err != nil || !opened || !start {
		return err
	}
	// A tarefa abriu em outro workspace, e este terminal ficou sem uso.
	return agents.CloseTerminal(e)
}

func (a *app) restore(ctx context.Context, args []string) error {
	if len(args) == 0 {
		list := a.e.Backups()
		if len(list) == 0 {
			fmt.Println("Nenhum backup ainda.")
		}
		for _, b := range list {
			when := b.ID
			if t, err := time.ParseInLocation("20060102-150405", b.ID[:min(15, len(b.ID))], time.Local); err == nil {
				when = t.Format("02/01/2006 15:04:05")
			}
			fmt.Printf("%s  (%s)\n", b.ID, when)
			for _, f := range b.Files {
				fmt.Println("    " + f)
			}
		}
		if len(list) > 0 {
			fmt.Println("\nPara restaurar: ws restore " + list[0].ID)
		}
		return nil
	}
	if !a.dryRun {
		if !a.confirm("Voltar esses arquivos ao estado do backup " + args[0] + "?") {
			return errors.New("cancelado")
		}
	}
	e, done, err := a.start(ctx)
	if err != nil {
		return err
	}
	defer done()
	return e.Restore(args[0])
}

func (a *app) sync(ctx context.Context) error {
	items, err := modules.Pending(a.e, a.all)
	if err != nil {
		fmt.Println("!", err)
	}
	e, done, err := a.start(ctx)
	if err != nil {
		return err
	}
	defer done()
	for _, it := range items {
		fmt.Printf("\n%s, %s: %s\n", it.Module.Name, it.File.Name, it.State)
		switch it.State {
		case core.LocalMissing, core.RepoMissing:
		default:
			fmt.Println(e.UnifiedDiff(it.Diff))
		}
		if a.dryRun || !a.tty {
			continue
		}
		switch strings.ToLower(a.ask("[s] salvar no repositório  [a] aplicar nesta máquina  [p] pular", "p")) {
		case "s":
			err = e.SaveConfig(it.File)
		case "a":
			err = e.ApplyConfig(it.File)
		default:
			err = nil
		}
		if err != nil {
			fmt.Println("✗", err)
		}
	}
	files := e.GitPending()
	if len(items) == 0 && len(files) == 0 {
		fmt.Println("Tudo sincronizado.")
		return nil
	}
	if len(files) == 0 || a.dryRun || !a.tty {
		return nil
	}
	fmt.Println("\nMudanças prontas para gravar no Git:")
	for _, f := range files {
		fmt.Println("  " + f)
	}
	if !a.confirm("Gravar?") {
		return nil
	}
	msg := a.ask("Mensagem", modules.CommitMessage(files))
	return modules.Commit(e, msg, a.confirm("Enviar para o GitHub também?"))
}
