package modules

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/mateuskolap/personal-workspace/internal/core"
)

// ---- Git ----

func gitConfig(e *core.Env, key string) string {
	v, _ := e.Query("git", "config", "--global", key)
	return v
}

func gitSet(e *core.Env, key, value string) error {
	if value == "" || gitConfig(e, key) == value {
		return nil
	}
	return e.Run("git", "config", "--global", key, value)
}

func ghLogged(e *core.Env) string {
	b, _ := os.ReadFile(e.Path("~/.config/gh/hosts.yml"))
	m := regexp.MustCompile(`(?m)^\s+user:\s*(\S+)`).FindSubmatch(b)
	if m == nil {
		return ""
	}
	return string(m[1])
}

func git() *Module {
	identity := func(e *core.Env) error {
		if err := steps(
			func() error { return gitSet(e, "user.name", e.Answers["git.name"]) },
			func() error { return gitSet(e, "user.email", e.Answers["git.email"]) },
			func() error {
				if gitConfig(e, "init.defaultBranch") != "" {
					return nil
				}
				return gitSet(e, "init.defaultBranch", "main")
			},
		); err != nil {
			return err
		}
		if ghLogged(e) != "" && !strings.Contains(gitConfig(e, "credential.https://github.com.helper"), "gh") {
			return e.Run("gh", "auth", "setup-git")
		}
		return nil
	}
	fields := func(all bool) func(*core.Env, []string) []Field {
		return func(e *core.Env, _ []string) []Field {
			var f []Field
			if v := gitConfig(e, "user.name"); all || v == "" {
				f = append(f, Field{"git.name", "Seu nome no Git", v})
			}
			if v := gitConfig(e, "user.email"); all || v == "" {
				f = append(f, Field{"git.email", "Seu e-mail no Git", v})
			}
			return f
		}
	}
	source := func(e *core.Env) error {
		const uri = "https://cli.github.com/packages"
		return e.AptSource(core.AptRepo{Name: "github-cli", URI: uri, Suite: "stable", Components: "main",
			KeyURL: uri + "/githubcli-archive-keyring.gpg", KeyPath: "/etc/apt/keyrings/githubcli-archive-keyring.gpg"})
	}
	install := installAction(func(e *core.Env) error {
		if err := e.Apt("git"); err != nil {
			return err
		}
		if !e.Has("gh") {
			if err := source(e); err != nil {
				return err
			}
			if err := e.Apt("gh"); err != nil {
				return err
			}
		}
		if err := identity(e); err != nil {
			return err
		}
		if ghLogged(e) == "" {
			e.Log("Falta entrar no GitHub: ws git login")
		}
		return nil
	})
	install.Fields = fields(false)
	configure := configAction(nil, identity)
	configure.Fields = fields(true)
	return &Module{
		ID: "git", Name: "Git + GitHub", Summary: "Git, GitHub CLI e a sua identidade",
		Status: func(e *core.Env) Status {
			var s Status
			g, _ := e.Query("git", "--version")
			gh, _ := e.Query("gh", "--version")
			g = strings.TrimPrefix(g, "git version ")
			if f := strings.Fields(gh); len(f) > 2 {
				gh = f[2]
			}
			name, email := gitConfig(e, "user.name"), gitConfig(e, "user.email")
			switch {
			case g != "" && gh != "" && name != "" && email != "":
				s.State = Installed
			case g != "" || gh != "":
				s.State = Partial
			}
			s.add("Git", g)
			s.add("GitHub CLI", gh)
			s.add("Identidade", strings.TrimSpace(name+" "+email))
			s.add("Conta", ghLogged(e))
			if u := e.AptUpdates("git", "gh"); len(u) > 0 {
				s.Update = strings.Join(u, ", ")
			}
			if gh != "" && ghLogged(e) == "" {
				s.Notes = append(s.Notes, "você ainda não entrou no GitHub")
			}
			return s
		},
		Actions: []Action{
			install,
			{ID: "login", Key: "l", Label: "entrar no GitHub", Interactive: true, Run: func(e *core.Env, _ []string) error {
				if err := e.Interactive("gh", "auth", "login", "--hostname", "github.com", "--git-protocol", "https"); err != nil {
					return err
				}
				return e.Run("gh", "auth", "setup-git")
			}},
			updateAction(func(e *core.Env) error {
				// O gh do Ubuntu fica parado no tempo; a fonte oficial o mantém em dia.
				if err := source(e); err != nil {
					return err
				}
				return e.AptUpgrade("git", "gh")
			}),
			configure,
			removeAction("O GitHub CLI será removido. O Git fica, porque o ws depende dele.", func(e *core.Env) error {
				return e.AptRemove("gh")
			}),
		},
	}
}

// ---- VS Code ----

func vscodeExtensions(e *core.Env) ([]byte, error) {
	b, err := os.ReadFile(e.Path("~/.vscode/extensions/extensions.json"))
	if err != nil {
		return nil, err
	}
	var list []struct {
		Identifier struct {
			ID string `json:"id"`
		} `json:"identifier"`
	}
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, fmt.Errorf("lista de extensões do VS Code: %w", err)
	}
	if len(list) == 0 {
		return nil, fs.ErrNotExist
	}
	seen := map[string]bool{}
	var ids []string
	for _, x := range list {
		if id := strings.ToLower(x.Identifier.ID); id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return []byte(strings.Join(ids, "\n") + "\n"), nil
}

func vscodeApplyExtensions(e *core.Env, data []byte) error {
	have, err := vscodeExtensions(e)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	installed := strings.Fields(string(have))
	var args []string
	for _, id := range strings.Fields(string(data)) {
		if !contains(installed, id) {
			args = append(args, "--install-extension", id)
		}
	}
	if len(args) == 0 {
		return nil
	}
	return e.Run("code", args...)
}

func vscode() *Module {
	files := []core.ConfigFile{
		{Name: "settings.json", Repo: "config/vscode/settings.json", Local: "~/.config/Code/User/settings.json"},
		{Name: "atalhos", Repo: "config/vscode/keybindings.json", Local: "~/.config/Code/User/keybindings.json"},
		{Name: "extensões", Repo: "config/vscode/extensions.txt", Local: "~/.vscode/extensions/extensions.json",
			Read: vscodeExtensions, Apply: vscodeApplyExtensions},
	}
	return &Module{
		ID: "vscode", Name: "VS Code", Summary: "Editor, configurações, atalhos, tema e extensões", Configs: files,
		Status: func(e *core.Env) Status {
			var s Status
			v, _, _ := strings.Cut(e.AptVersion("code"), "-")
			if v != "" {
				s.State = Installed
			}
			s.add("Versão", v)
			if ext, err := vscodeExtensions(e); err == nil {
				s.add("Extensões", fmt.Sprint(len(strings.Fields(string(ext)))))
			}
			if len(e.AptUpdates("code")) > 0 {
				s.Update = "VS Code"
			}
			return s
		},
		Actions: []Action{
			installAction(func(e *core.Env) error {
				if !e.AptInstalled("code") {
					// Mesmos nomes que o pacote usa; outros criariam uma fonte duplicada.
					if err := e.AptSource(core.AptRepo{Name: "vscode", URI: "https://packages.microsoft.com/repos/code", Suite: "stable", Components: "main",
						KeyURL: "https://packages.microsoft.com/keys/microsoft.asc", KeyPath: "/usr/share/keyrings/microsoft.gpg"}); err != nil {
						return err
					}
					if err := e.Apt("code"); err != nil {
						return err
					}
				}
				return e.ApplyConfigs(files)
			}),
			updateAction(func(e *core.Env) error {
				if err := e.AptUpgrade("code"); err != nil {
					return err
				}
				return e.Run("code", "--update-extensions")
			}),
			configAction(files),
			removeAction("O VS Code será removido. Suas configurações e extensões ficam.", func(e *core.Env) error { return e.AptRemove("code") }),
		},
	}
}

// ---- Claude Code ----

// Hooks que outros programas escrevem no settings.json com caminhos desta
// máquina. Eles não vão para o repositório e não se perdem ao aplicar.
var machineHook = regexp.MustCompile(`herdr-agent-state|limux`)

func decodeJSON(data []byte) (map[string]any, error) {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	m := map[string]any{}
	return m, d.Decode(&m)
}

func encodeJSON(m map[string]any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	err := enc.Encode(m)
	return b.Bytes(), err
}

// splitHooks separa os hooks comuns dos que são só desta máquina.
func splitHooks(hooks map[string]any) (shared, machine map[string]any) {
	shared, machine = map[string]any{}, map[string]any{}
	for event, v := range hooks {
		groups, ok := v.([]any)
		if !ok {
			shared[event] = v
			continue
		}
		var a, b []any
		for _, g := range groups {
			group, ok := g.(map[string]any)
			handlers, ok2 := group["hooks"].([]any)
			if !ok || !ok2 {
				a = append(a, g)
				continue
			}
			var ha, hb []any
			for _, h := range handlers {
				cmd, _ := h.(map[string]any)
				if text, _ := cmd["command"].(string); machineHook.MatchString(text) {
					hb = append(hb, h)
				} else {
					ha = append(ha, h)
				}
			}
			with := func(list []any) map[string]any {
				c := map[string]any{}
				for k, v := range group {
					c[k] = v
				}
				c["hooks"] = list
				return c
			}
			if len(ha) > 0 {
				a = append(a, with(ha))
			}
			if len(hb) > 0 {
				b = append(b, with(hb))
			}
		}
		if len(a) > 0 {
			shared[event] = a
		}
		if len(b) > 0 {
			machine[event] = b
		}
	}
	return shared, machine
}

func claudeCanon(data []byte) ([]byte, error) {
	m, err := decodeJSON(data)
	if err != nil {
		return nil, err
	}
	if h, ok := m["hooks"].(map[string]any); ok {
		shared, _ := splitHooks(h)
		if m["hooks"] = shared; len(shared) == 0 {
			delete(m, "hooks")
		}
	}
	return encodeJSON(m)
}

func claudeMerge(repo, local []byte) ([]byte, error) {
	m, err := decodeJSON(repo)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(local)) == 0 {
		return encodeJSON(m)
	}
	l, err := decodeJSON(local)
	if err != nil {
		return nil, fmt.Errorf("o arquivo desta máquina não é um JSON válido: %w", err)
	}
	h, _ := l["hooks"].(map[string]any)
	if _, machine := splitHooks(h); len(machine) > 0 {
		hooks, _ := m["hooks"].(map[string]any)
		if hooks == nil {
			hooks = map[string]any{}
		}
		for event, v := range machine {
			have, _ := hooks[event].([]any)
			hooks[event] = append(have, v.([]any)...)
		}
		m["hooks"] = hooks
	}
	return encodeJSON(m)
}

func rtkVersion(e *core.Env) string {
	out, _ := e.Query("rtk", "--version")
	return strings.TrimPrefix(out, "rtk ")
}

func rtkInstall(e *core.Env) error {
	r, err := e.GitHubLatest("rtk-ai/rtk")
	if err != nil {
		return err
	}
	if rtkVersion(e) == r.Version() {
		return nil
	}
	suffix := map[string]string{"x86_64": "-unknown-linux-musl.tar.gz", "aarch64": "-unknown-linux-gnu.tar.gz"}[core.Arch()]
	a, err := r.Find("rtk-"+core.Arch(), suffix)
	if err != nil {
		return err
	}
	return e.InstallBinary(a, "rtk")
}

func claude() *Module {
	files := []core.ConfigFile{
		{Name: "settings.json", Repo: "config/claude/settings.json", Local: "~/.claude/settings.json", Canon: claudeCanon, Merge: claudeMerge},
		{Name: "CLAUDE.md", Repo: "config/claude/CLAUDE.md", Local: "~/.claude/CLAUDE.md"},
		{Name: "RTK.md", Repo: "config/claude/RTK.md", Local: "~/.claude/RTK.md"},
	}
	version := func(e *core.Env) string {
		out, _ := e.Query("claude", "--version")
		v, _, _ := strings.Cut(out, " ")
		return v
	}
	return &Module{
		ID: "claude", Name: "Claude Code", Summary: "Claude Code com as suas configurações e o RTK", Configs: files,
		Status: func(e *core.Env) Status {
			var s Status
			c, r := version(e), rtkVersion(e)
			switch {
			case c != "" && r != "":
				s.State = Installed
			case c != "" || r != "":
				s.State = Partial
			}
			s.add("Claude Code", c)
			s.add("RTK", r)
			if r != "" {
				if l, err := e.GitHubLatest("rtk-ai/rtk"); err == nil && compareVersions(l.Version(), r) > 0 {
					s.Update = "RTK " + l.Version()
				}
			}
			if c != "" && !core.Exists(e.Path("~/.claude/.credentials.json")) {
				s.Notes = append(s.Notes, "você ainda não entrou na conta do Claude")
			}
			return s
		},
		Actions: []Action{
			installAction(func(e *core.Env) error {
				if version(e) == "" {
					if err := e.RunScript("https://claude.ai/install.sh", "bash", nil); err != nil {
						return err
					}
				}
				// Antes do settings.json, porque o hook dele chama o rtk.
				if rtkVersion(e) == "" {
					if err := rtkInstall(e); err != nil {
						return err
					}
				}
				return steps(func() error { return e.ApplyConfigs(files) }, func() error { return ensureShell(e) })
			}),
			{ID: "login", Key: "l", Label: "entrar", Interactive: true, Run: func(e *core.Env, _ []string) error {
				return e.Interactive("claude", "auth", "login")
			}},
			updateAction(func(e *core.Env) error {
				if err := e.Run("claude", "update"); err != nil {
					return err
				}
				return rtkInstall(e)
			}),
			configAction(files, ensureShell),
			removeAction("O Claude Code e o RTK serão removidos. Conversas e configurações em ~/.claude ficam.", func(e *core.Env) error {
				return steps(
					func() error { return e.RemoveFile("~/.local/bin/claude") },
					func() error { return e.RemoveDir("~/.local/share/claude") },
					func() error { return e.RemoveFile("~/.local/bin/rtk") },
				)
			}),
		},
	}
}

// ---- Limux ----

func limux() *Module {
	files := []core.ConfigFile{
		{Name: "Ghostty", Repo: "config/ghostty/config", Local: "~/.config/ghostty/config"},
		{Name: "aparência", Repo: "config/limux/settings.json", Local: "~/.config/limux/settings.json"},
		{Name: "atalhos", Repo: "config/limux/shortcuts.json", Local: "~/.config/limux/shortcuts.json"},
	}
	installDeb := func(e *core.Env) error {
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
	hooks := func(e *core.Env) error {
		if strings.Contains(readTrim(e.Path("~/.claude/settings.json")), "limux") {
			return nil
		}
		return e.Run("limux", "hooks", "setup", "claude")
	}
	return &Module{
		ID: "limux", Name: "Limux", Summary: "Terminal com espaços de trabalho e avisos do Claude Code", Needs: []string{"claude"}, Configs: files,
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
			on := strings.Contains(readTrim(e.Path("~/.claude/settings.json")), "limux")
			s.add("Avisos do Claude", map[bool]string{true: "ligados", false: ""}[on])
			return s
		},
		Actions: []Action{
			installAction(func(e *core.Env) error {
				if !e.AptInstalled("limux") {
					if err := installDeb(e); err != nil {
						return err
					}
				}
				return steps(func() error { return e.ApplyConfigs(files) }, func() error { return hooks(e) })
			}),
			updateAction(installDeb),
			configAction(files, hooks),
			removeAction("O Limux será removido. As configurações dele ficam.", func(e *core.Env) error {
				if e.Has("limux") {
					if err := e.Run("limux", "hooks", "uninstall", "claude"); err != nil {
						return err
					}
				}
				return e.AptRemove("limux")
			}),
		},
	}
}

// ---- DBeaver e Postman ----

func dbeaver() *Module {
	return &Module{
		ID: "dbeaver", Name: "DBeaver", Summary: "Cliente de banco de dados",
		Status: func(e *core.Env) Status {
			var s Status
			v := e.AptVersion("dbeaver-ce")
			if v != "" {
				s.State = Installed
			}
			s.add("Versão", v)
			if len(e.AptUpdates("dbeaver-ce")) > 0 {
				s.Update = "DBeaver"
			}
			return s
		},
		Actions: []Action{
			installAction(func(e *core.Env) error {
				if e.AptInstalled("dbeaver-ce") {
					return nil
				}
				return steps(func() error { return dbeaverSource(e) }, func() error { return e.Apt("dbeaver-ce") })
			}),
			updateAction(func(e *core.Env) error {
				return steps(func() error { return dbeaverSource(e) }, func() error { return e.AptUpgrade("dbeaver-ce") })
			}),
			configAction(nil),
			removeAction("O DBeaver será removido. As conexões salvas ficam.", func(e *core.Env) error { return e.AptRemove("dbeaver-ce") }),
		},
	}
}

func dbeaverSource(e *core.Env) error {
	return e.AptSource(core.AptRepo{Name: "dbeaver", URI: "https://dbeaver.io/debs/dbeaver-ce", Suite: "/",
		KeyURL: "https://dbeaver.io/debs/dbeaver.gpg.key", KeyPath: "/usr/share/keyrings/dbeaver.gpg"})
}

func postman() *Module {
	version := func(e *core.Env) string {
		out, _ := e.Query("snap", "list", "postman")
		if l := strings.Split(out, "\n"); len(l) > 1 {
			if f := strings.Fields(l[1]); len(f) > 1 {
				return f[1]
			}
		}
		return ""
	}
	return &Module{
		ID: "postman", Name: "Postman", Summary: "Cliente de APIs, pelo Snap",
		Status: func(e *core.Env) Status {
			var s Status
			v := version(e)
			if v != "" {
				s.State = Installed
			}
			s.add("Versão", v)
			s.add("Atualização", "automática, pelo Snap")
			return s
		},
		Actions: []Action{
			installAction(func(e *core.Env) error {
				if version(e) != "" {
					return nil
				}
				if err := e.Apt("snapd"); err != nil {
					return err
				}
				return e.Sudo("snap", "install", "postman")
			}),
			updateAction(func(e *core.Env) error { return e.Sudo("snap", "refresh", "postman") }),
			configAction(nil),
			removeAction("O Postman será removido. O que está na sua conta fica.", func(e *core.Env) error {
				if version(e) == "" {
					return nil
				}
				return e.Sudo("snap", "remove", "postman")
			}),
		},
	}
}

// ---- Fonte ----

func font() *Module {
	const dest = "~/.local/share/fonts/operator-mono"
	files := func(e *core.Env) []string {
		f, _ := filepath.Glob(filepath.Join(e.Repo, "config/fonts/operator-mono/*.otf"))
		return f
	}
	installed := func(e *core.Env) int {
		out, _ := e.Query("fc-list", ":", "file", "family")
		return strings.Count(out, "Operator Mono")
	}
	install := func(e *core.Env) error {
		list := files(e)
		if len(list) == 0 {
			return errors.New("os arquivos da Operator Mono não estão em config/fonts/operator-mono")
		}
		if err := e.Apt("fontconfig"); err != nil {
			return err
		}
		if installed(e) >= len(list) {
			return nil
		}
		for _, f := range list {
			data, err := os.ReadFile(f)
			if err != nil {
				return err
			}
			if err := e.WriteFile(dest+"/"+filepath.Base(f), data, 0o644); err != nil {
				return err
			}
		}
		return e.Run("fc-cache", "-f")
	}
	return &Module{
		ID: "font", Name: "Fonte", Summary: "Operator Mono",
		Status: func(e *core.Env) Status {
			var s Status
			n, want := installed(e), len(files(e))
			switch {
			case n > 0 && n >= want:
				s.State = Installed
			case n > 0:
				s.State = Partial
			}
			s.add("Operator Mono", fmt.Sprintf("%d de %d arquivos", n, want))
			return s
		},
		Actions: []Action{
			installAction(install), updateAction(install), configAction(nil, install),
			removeAction("A fonte sai da sua pasta. Uma cópia instalada para todo o sistema não é afetada.", func(e *core.Env) error {
				if err := e.RemoveDir(dest); err != nil {
					return err
				}
				return e.Run("fc-cache", "-f")
			}),
		},
	}
}

// ---- Ferramentas opcionais ----

type tool struct{ id, pkg, bin, about string }

var toolList = []tool{
	{"fzf", "fzf", "fzf", "busca rápida no histórico e em arquivos"},
	{"zoxide", "zoxide", "zoxide", "cd que lembra das pastas (comando z)"},
	{"bat", "bat", "batcat", "cat com cores"},
	{"eza", "eza", "eza", "ls com ícones e Git"},
	{"lazygit", "lazygit", "lazygit", "Git em tela cheia"},
	{"delta", "git-delta", "delta", "diff do Git com cores"},
}

func tools() *Module {
	lazygitAsset := func(e *core.Env) error {
		r, err := e.GitHubLatest("jesseduffield/lazygit")
		if err != nil {
			return err
		}
		arch := map[string]string{"x86_64": "x86_64", "aarch64": "arm64"}[core.Arch()]
		for _, a := range r.Assets {
			if n := strings.ToLower(a.Name); strings.HasSuffix(n, "_linux_"+arch+".tar.gz") {
				return e.InstallBinary(a, "lazygit")
			}
		}
		return errors.New("o lazygit não publicou um arquivo para esta máquina")
	}
	find := func(id string) (tool, error) {
		for _, t := range toolList {
			if t.id == id {
				return t, nil
			}
		}
		return tool{}, fmt.Errorf("ferramenta desconhecida: %q", id)
	}
	remove := func(e *core.Env, t tool) error {
		if t.id == "delta" && gitConfig(e, "core.pager") == "delta" {
			// Sem isso, o git diff para de funcionar.
			if err := e.Run("git", "config", "--global", "--unset", "core.pager"); err != nil {
				return err
			}
		}
		if t.id == "lazygit" && !e.AptInstalled(t.pkg) {
			return e.RemoveFile("~/.local/bin/lazygit")
		}
		return e.AptRemove(t.pkg)
	}
	return &Module{
		ID: "tools", Name: "Ferramentas extras", Summary: "Opcionais para o terminal", Optional: true,
		Status: func(e *core.Env) Status {
			var s Status
			n := 0
			var pkgs []string
			for _, t := range toolList {
				v := ""
				if e.Has(t.bin) {
					n++
					v = "instalado"
					pkgs = append(pkgs, t.pkg)
				}
				s.add(t.id, strings.TrimSpace(v+"  "+t.about))
			}
			switch {
			case n == len(toolList):
				s.State = Installed
			case n > 0:
				s.State = Partial
			}
			s.Update = strings.Join(e.AptUpdates(pkgs...), ", ")
			return s
		},
		Actions: []Action{
			{ID: Install, Key: "i", Label: "instalar", Usage: "[ferramenta...]", Multi: true,
				Choices: func(e *core.Env) ([]Choice, error) {
					var out []Choice
					for _, t := range toolList {
						out = append(out, Choice{Value: t.id, Label: t.id + "  " + t.about, On: e.Has(t.bin)})
					}
					return out, nil
				},
				Run: func(e *core.Env, args []string) error {
					if len(args) == 0 {
						for _, t := range toolList {
							args = append(args, t.id)
						}
					}
					for _, a := range args {
						name, del := strings.CutPrefix(a, "-")
						t, err := find(name)
						if err != nil {
							return err
						}
						switch {
						case del:
							err = remove(e, t)
						case e.Has(t.bin):
						case t.id == "lazygit" && !e.AptHas("lazygit"):
							err = lazygitAsset(e) // o Ubuntu 24.04 não tem o pacote
						default:
							err = e.Apt(t.pkg)
						}
						if err != nil {
							return err
						}
						if t.id == "delta" && !del && gitConfig(e, "core.pager") == "" {
							if err := gitSet(e, "core.pager", "delta"); err != nil {
								return err
							}
						}
					}
					return ensureShell(e)
				}},
			updateAction(func(e *core.Env) error {
				var pkgs []string
				for _, t := range toolList {
					if e.AptInstalled(t.pkg) {
						pkgs = append(pkgs, t.pkg)
					}
				}
				if err := e.AptUpgrade(pkgs...); err != nil {
					return err
				}
				if core.Exists(e.Path("~/.local/bin/lazygit")) {
					return lazygitAsset(e)
				}
				return nil
			}),
			configAction(nil, ensureShell),
			{ID: Remove, Key: "r", Label: "remover", Usage: "[ferramenta...]", Confirm: "As ferramentas escolhidas serão removidas.",
				Choices: func(e *core.Env) ([]Choice, error) {
					var out []Choice
					for _, t := range toolList {
						if e.Has(t.bin) {
							out = append(out, Choice{Value: t.id, Label: t.id})
						}
					}
					if len(out) == 0 {
						return nil, errors.New("nenhuma ferramenta instalada")
					}
					return out, nil
				},
				Run: func(e *core.Env, args []string) error {
					if len(args) == 0 {
						for _, t := range toolList {
							args = append(args, t.id)
						}
					}
					for _, a := range args {
						t, err := find(a)
						if err != nil {
							return err
						}
						if err := remove(e, t); err != nil {
							return err
						}
					}
					return nil
				}},
		},
	}
}
