package modules

import (
	_ "embed"
	"strings"

	"github.com/mateuskolap/personal-workspace/internal/core"
)

var (
	//go:embed assets/env.sh
	envSh []byte
	//go:embed assets/init.bash
	initBash []byte
)

// ensureShell liga o ws ao terminal. Todo módulo que depende do PATH a chama.
func ensureShell(e *core.Env) error {
	return steps(
		func() error { return e.WriteFile(e.ConfigDir("env.sh"), envSh, 0o644) },
		func() error { return e.WriteFile(e.ConfigDir("init.bash"), initBash, 0o644) },
		func() error {
			return e.WriteBlock("~/.bashrc", `[ -f "$HOME/.config/ws/init.bash" ] && . "$HOME/.config/ws/init.bash"`)
		},
		func() error {
			return e.WriteBlock("~/.profile", `[ -f "$HOME/.config/ws/env.sh" ] && . "$HOME/.config/ws/env.sh"`)
		},
	)
}

func shellReady(e *core.Env) bool {
	return strings.Contains(readTrim(e.Path("~/.bashrc")), "ws/init.bash") && core.Exists(e.ConfigDir("init.bash"))
}

func terminal() *Module {
	files := []core.ConfigFile{
		{Name: "prompt", Repo: "config/bash/prompt.bash", Local: "~/.config/ws/prompt.bash"},
		{Name: "aliases", Repo: "config/bash/aliases.bash", Local: "~/.config/ws/aliases.bash"},
	}
	return &Module{
		ID: "terminal", Group: GroupTerminal, Name: "Terminal", Summary: "Bash com o seu prompt, aliases e PATH", Configs: files,
		Status: func(e *core.Env) Status {
			var s Status
			switch prompt := core.Exists(e.ConfigDir("prompt.bash")); {
			case shellReady(e) && prompt:
				s.State = Installed
			case shellReady(e) || prompt:
				s.State = Partial
			}
			s.add("Shell", "Bash")
			s.add("Particular", "~/.bashrc.local (fora do Git)")
			if !core.Exists(e.Path("~/.bashrc.local")) {
				s.Notes = append(s.Notes, "~/.bashrc.local ainda não existe; é nele que ficam VPN, SSH e tokens")
			}
			return s
		},
		Actions: []Action{
			installAction(func(e *core.Env) error {
				return steps(
					func() error { return ensureShell(e) },
					func() error { return e.ApplyConfigs(files) },
					func() error {
						if core.Exists(e.Path("~/.bashrc.local")) {
							return nil
						}
						return e.WriteFile("~/.bashrc.local", []byte("# Só desta máquina: VPN, aliases de SSH, tokens. Nunca vai para o Git.\n"), 0o600)
					},
				)
			}),
			updateAction(ensureShell),
			configAction(files, ensureShell),
			removeAction("O prompt, os aliases e o PATH do ws saem do seu terminal. O ~/.bashrc.local fica.", func(e *core.Env) error {
				return steps(
					func() error { return e.RemoveBlock("~/.bashrc") },
					func() error { return e.RemoveBlock("~/.profile") },
					func() error { return e.RemoveFile(files[0].Local) },
					func() error { return e.RemoveFile(files[1].Local) },
				)
			}),
		},
	}
}
