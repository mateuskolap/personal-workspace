package modules

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/mateuskolap/personal-workspace/internal/agents"
	"github.com/mateuskolap/personal-workspace/internal/core"
)

// limuxHooks liga os avisos do Limux em cada agente instalado.
func limuxHooks(e *core.Env) error {
	for _, a := range agents.Installed() {
		if a.HookFile == "" || a.Hooked(e) {
			continue
		}
		if err := e.Run("limux", "hooks", "setup", a.Bin); err != nil {
			return err
		}
	}
	return nil
}

func limuxInstall(e *core.Env) error {
	r, err := e.GitHubLatest("am-will/limux")
	if err != nil {
		return fmt.Errorf("procurar o Limux: %w", err)
	}
	if strings.HasPrefix(e.AptVersion("limux"), r.Version()) {
		return nil
	}
	deb := map[string]string{"x86_64": "_amd64.deb", "aarch64": "_arm64.deb"}[core.Arch()]
	a, err := r.Find("limux_", deb)
	if err != nil {
		return err
	}
	path, err := e.DownloadAsset(a)
	if err != nil {
		return err
	}
	return e.Apt(path)
}

func worktreeChoices(e *core.Env) ([]Choice, error) {
	var out []Choice
	for _, o := range agents.Created(e) {
		note := "pode apagar"
		switch {
		case o.Open:
			note = "aberta no Limux"
		case o.Dirty > 0:
			note = Count(o.Dirty, "arquivo sem commit", "arquivos sem commit")
		case !o.Merged:
			note = "tem commits próprios; a branch fica"
		}
		out = append(out, Choice{Value: o.Dir, Label: fmt.Sprintf("%s  %s  (%s)", o.Project.Name, o.Branch, note)})
	}
	if len(out) == 0 {
		return nil, errors.New("nenhuma worktree criada pelo ws")
	}
	return out, nil
}

func worktreesDelete(e *core.Env, args []string) error {
	if len(args) == 0 {
		list, err := worktreeChoices(e)
		if err != nil {
			return err
		}
		for _, c := range list {
			e.Log("%s\n    %s", c.Label, e.Short(c.Value))
		}
		return errors.New("informe as pastas que quer apagar")
	}
	var errs []error
	created := agents.Created(e)
	for _, arg := range args {
		err := fmt.Errorf("%s não é uma worktree criada pelo ws", arg)
		for _, o := range created {
			if o.Dir == e.Path(arg) {
				err = o.Delete(e)
			}
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func limux() *Module {
	files := []core.ConfigFile{
		{Name: "Ghostty", Repo: "config/ghostty/config", Local: "~/.config/ghostty/config"},
		{Name: "aparência e assistente", Repo: "config/limux/settings.json", Local: "~/.config/limux/settings.json"},
		{Name: "atalhos", Repo: "config/limux/shortcuts.json", Local: "~/.config/limux/shortcuts.json"},
	}
	return &Module{
		ID: "limux", Group: GroupTerminal, Name: "Limux", Summary: "Terminal com espaços de trabalho para agentes de IA", Needs: []string{"claude"}, Configs: files,
		Status: func(e *core.Env) Status {
			var s Status
			v := e.AptVersion("limux")
			if v != "" {
				s.State = Installed
				if r, err := e.GitHubLatest("am-will/limux"); err == nil && !strings.HasPrefix(v, r.Version()) {
					s.Update = "Limux " + r.Version()
				}
			}
			s.add("Versão", v)
			var names, silent []string
			for _, a := range agents.Installed() {
				names = append(names, a.Name)
				if a.HookFile != "" && !a.Hooked(e) {
					silent = append(silent, a.Name)
				}
			}
			s.add("Agentes", strings.Join(names, ", "))
			if v == "" {
				return s
			}
			on := strings.Contains(readTrim(e.Path("~/.config/limux/settings.json")), "ws ai")
			s.add("Assistente", map[bool]string{true: "abre no botão +", false: "desligado"}[on])
			if n := len(agents.Created(e)); n > 0 {
				s.add("Worktrees", fmt.Sprint(n))
			}
			if len(silent) > 0 {
				s.Notes = append(s.Notes, "sem avisos do Limux: "+strings.Join(silent, ", ")+"; use configurar")
			}
			return s
		},
		Actions: []Action{
			{ID: "new", Key: "n", Label: "nova tarefa com IA", Interactive: true, Run: func(e *core.Env, _ []string) error {
				self, err := os.Executable()
				if err != nil {
					return err
				}
				return e.Interactive(self, "ai")
			}},
			{ID: "clean", Key: "l", Label: "limpar worktrees", Usage: "[pasta...]", Multi: true, Choices: worktreeChoices,
				Confirm: "As pastas marcadas serão apagadas, inclusive o que o Git ignora nelas, como .env e bancos SQLite. As que têm mudanças sem commit são recusadas.",
				Run:     worktreesDelete},
			installAction(func(e *core.Env) error {
				if !e.AptInstalled("limux") {
					if err := limuxInstall(e); err != nil {
						return err
					}
				}
				return steps(
					func() error { return e.ApplyConfigs(files) },
					func() error { return limuxHooks(e) },
					func() error { return ensureShell(e) },
				)
			}),
			updateAction(limuxInstall),
			configAction(files, limuxHooks, ensureShell),
			removeAction("O Limux será removido. As configurações dele e as worktrees ficam.", func(e *core.Env) error {
				if e.Has("limux") {
					for _, a := range agents.Installed() {
						if a.HookFile == "" || !a.Hooked(e) {
							continue
						}
						if err := e.Run("limux", "hooks", "uninstall", a.Bin); err != nil {
							return err
						}
					}
				}
				return e.AptRemove("limux")
			}),
		},
	}
}
