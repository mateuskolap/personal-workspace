package modules

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/mateuskolap/personal-workspace/internal/core"
)

// ---- Laravel ----

func composerBin(e *core.Env, name string) string {
	for _, d := range []string{"~/.config/composer/vendor/bin/", "~/.composer/vendor/bin/"} {
		if p := e.Path(d + name); core.Exists(p) {
			return p
		}
	}
	return ""
}

func laravel() *Module {
	bin := "~/.laravel/bin/laravel"
	version := func(e *core.Env) string {
		out, _ := e.Query(e.Path(bin), "--version")
		if f := strings.Fields(out); len(f) > 0 {
			return f[len(f)-1]
		}
		return ""
	}
	installCLI := func(e *core.Env) error {
		if err := e.Apt("curl", "xz-utils"); err != nil {
			return err
		}
		return e.RunScript("https://laravel.com/install.sh", "sh", []string{"LARAVEL_CLI_NO_MODIFY_PATH=1"})
	}
	return &Module{
		ID: "laravel", Group: GroupWeb, Name: "Laravel", Summary: "Laravel CLI (PHP, Rust e Go) e Laravel LSP", Needs: []string{"php", "node"},
		Status: func(e *core.Env) Status {
			var s Status
			cli, lsp := version(e), composerBin(e, "laravel-lsp")
			switch {
			case cli != "" && lsp != "":
				s.State = Installed
			case cli != "" || lsp != "":
				s.State = Partial
			}
			s.add("Laravel CLI", cli)
			s.add("Laravel LSP", map[bool]string{true: "instalado", false: ""}[lsp != ""])
			if cli != "" {
				if r, err := e.GitHubLatest("laravel/cli"); err == nil && compareVersions(r.Version(), cli) > 0 {
					s.Update = "Laravel CLI " + r.Version()
				}
			}
			return s
		},
		Actions: []Action{
			{ID: "new", Key: "n", Label: "novo projeto", Usage: "<nome> --php|--rust|--go", Interactive: true,
				Choices: func(*core.Env) ([]Choice, error) {
					return []Choice{{Value: "--php", Label: "PHP"}, {Value: "--rust", Label: "Rust"}, {Value: "--go", Label: "Go"}}, nil
				},
				Fields: func(_ *core.Env, args []string) []Field {
					if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
						return nil // o nome já veio na linha de comando
					}
					return []Field{{Key: "laravel.name", Label: "Nome do projeto"}, {Key: "laravel.dir", Label: "Criar dentro de", Default: "~/Dev"}}
				},
				Run: func(e *core.Env, args []string) error {
					dir := e.Path(e.Answers["laravel.dir"])
					if name := e.Answers["laravel.name"]; name != "" {
						args = append([]string{name}, args...)
					}
					if len(args) == 0 || strings.HasPrefix(args[0], "-") {
						return errors.New("informe o nome do projeto")
					}
					if dir != "" && !e.DryRun {
						if err := os.MkdirAll(dir, 0o755); err != nil {
							return err
						}
					}
					return e.InteractiveIn(dir, "laravel", append([]string{"new"}, args...)...)
				}},
			installAction(func(e *core.Env) error {
				if version(e) == "" {
					if err := installCLI(e); err != nil {
						return err
					}
				}
				if composerBin(e, "laravel-lsp") == "" {
					if err := e.Run("composer", "global", "require", "--no-interaction", "laravel/lsp"); err != nil {
						return err
					}
				}
				return ensureShell(e)
			}),
			updateAction(func(e *core.Env) error {
				if r, err := e.GitHubLatest("laravel/cli"); err != nil || r.Version() != version(e) {
					if err := installCLI(e); err != nil {
						return err
					}
				}
				return e.Run("composer", "global", "update", "--no-interaction", "laravel/lsp", "--with-dependencies")
			}),
			configAction(nil, ensureShell),
			removeAction("O Laravel CLI e o LSP serão removidos. Seus projetos ficam.", func(e *core.Env) error {
				if composerBin(e, "laravel-lsp") != "" {
					if err := e.Run("composer", "global", "remove", "--no-interaction", "laravel/lsp"); err != nil {
						return err
					}
				}
				return e.RemoveFile(bin)
			}),
		},
	}
}

// ---- Node ----

var nodeVersionRe = regexp.MustCompile(`^(v?[0-9]+(\.[0-9]+){0,2}|lts/[a-z*]+)$`)

func nodeInstalled(e *core.Env) []string {
	dirs, _ := filepath.Glob(e.Path("~/.nvm/versions/node/v*"))
	var out []string
	for _, d := range dirs {
		out = append(out, strings.TrimPrefix(filepath.Base(d), "v"))
	}
	return sortVersions(out)
}

func nodeDefault(e *core.Env) string { return readTrim(e.Path("~/.nvm/alias/default")) }

// matching devolve a versão instalada mais nova que atende a "24" ou "24.16".
func matching(installed []string, want string) string {
	want = strings.TrimPrefix(want, "v")
	for i := len(installed) - 1; i >= 0; i-- {
		if want != "" && (installed[i] == want || strings.HasPrefix(installed[i], want+".")) {
			return installed[i]
		}
	}
	return ""
}

type nodeRelease struct {
	Version string `json:"version"`
	LTS     any    `json:"lts"`
}

// nodeLatest devolve a versão mais nova de cada linha principal.
func nodeLatest(e *core.Env) ([]nodeRelease, error) {
	return core.Cached(e, "node", func() ([]nodeRelease, error) {
		b, err := e.Get("https://nodejs.org/dist/index.json")
		if err != nil {
			return nil, err
		}
		var all, out []nodeRelease
		if err := json.Unmarshal(b, &all); err != nil {
			return nil, err
		}
		seen := map[string]bool{}
		for _, r := range all {
			major, _, _ := strings.Cut(r.Version, ".")
			if !seen[major] && len(out) < 8 {
				seen[major] = true
				out = append(out, r)
			}
		}
		return out, nil
	})
}

func nvm(e *core.Env, args ...string) error {
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = core.ShellQuote(a)
	}
	return e.RunEnv([]string{"NVM_DIR=" + e.Path("~/.nvm")}, "bash", "-c", `. "$NVM_DIR/nvm.sh" --no-use && nvm `+strings.Join(quoted, " "))
}

func nvmInstall(e *core.Env) error {
	r, err := e.GitHubLatest("nvm-sh/nvm")
	if err != nil {
		return fmt.Errorf("procurar o nvm: %w", err)
	}
	dir := e.Path("~/.nvm")
	if !core.Exists(filepath.Join(dir, "nvm.sh")) {
		return e.Run("git", "clone", "--quiet", "--depth", "1", "--branch", r.Tag, "https://github.com/nvm-sh/nvm.git", dir)
	}
	if nvmVersion(e) == r.Version() {
		return nil
	}
	if !core.Exists(filepath.Join(dir, ".git")) {
		e.Log("! o nvm não foi instalado pelo Git; atualize-o pelo instalador dele")
		return nil
	}
	if err := e.Run("git", "-C", dir, "fetch", "--quiet", "--depth", "1", "origin", "tag", r.Tag); err != nil {
		return err
	}
	return e.Run("git", "-C", dir, "checkout", "--quiet", r.Tag)
}

func nvmVersion(e *core.Env) string {
	var p struct {
		Version string `json:"version"`
	}
	b, _ := os.ReadFile(e.Path("~/.nvm/package.json"))
	_ = json.Unmarshal(b, &p)
	return p.Version
}

func node() *Module {
	pick := func(e *core.Env) ([]Choice, error) {
		v := nodeInstalled(e)
		if len(v) == 0 {
			return nil, errors.New("nenhuma versão do Node instalada")
		}
		return choices(v, matching(v, nodeDefault(e))), nil
	}
	valid := func(v string) error {
		if !nodeVersionRe.MatchString(v) {
			return fmt.Errorf("versão inválida: %q (use algo como 24)", v)
		}
		return nil
	}
	return &Module{
		ID: "node", Group: GroupLanguages, Name: "Node", Summary: "Versões do Node com nvm", Needs: []string{"git"},
		Status: func(e *core.Env) Status {
			var s Status
			v, nv := nodeInstalled(e), nvmVersion(e)
			active := matching(v, nodeDefault(e))
			switch {
			case nv != "" && len(v) > 0:
				s.State = Installed
			case nv != "":
				s.State = Partial
			}
			s.add("Versão padrão", active)
			s.add("Instaladas", strings.Join(v, "  "))
			s.add("nvm", nv)
			if latest, err := nodeLatest(e); s.State != Missing && err == nil {
				for _, r := range latest {
					n := strings.TrimPrefix(r.Version, "v")
					major, _, _ := strings.Cut(n, ".")
					if have := matching(v, major); have != "" && have != n {
						s.Update = "Node " + n
						break
					}
				}
			}
			return s
		},
		Actions: []Action{
			{ID: "use", Key: "t", Label: "trocar", Usage: "<versão>", Choices: pick, Quick: true, Run: func(e *core.Env, args []string) error {
				v, err := oneArg(args, "a versão, por exemplo: ws node use 24")
				if err != nil {
					return err
				}
				if err := valid(v); err != nil {
					return err
				}
				if matching(nodeInstalled(e), v) == "" {
					return fmt.Errorf("o Node %s não está instalado; rode: ws node install %s", v, v)
				}
				if err := nvm(e, "alias", "default", v); err != nil {
					return err
				}
				e.Log("Vale nos próximos terminais. Neste, rode: nvm use %s", v)
				return nil
			}},
			{ID: Install, Key: "i", Label: "instalar", Usage: "[versão...]", Multi: true,
				Choices: func(e *core.Env) ([]Choice, error) {
					latest, err := nodeLatest(e)
					if err != nil {
						return nil, err
					}
					have := nodeInstalled(e)
					var out []Choice
					for _, r := range latest {
						major, _, _ := strings.Cut(strings.TrimPrefix(r.Version, "v"), ".")
						label := major + "  (" + r.Version + ")"
						if name, ok := r.LTS.(string); ok {
							label += "  LTS " + name
						}
						on := matching(have, major) != "" || (len(have) == 0 && contains(e.Defaults.Node.Versions, major))
						out = append(out, Choice{Value: major, Label: label, On: on})
					}
					return out, nil
				},
				Run: func(e *core.Env, args []string) error {
					if len(args) == 0 {
						args = e.Defaults.Node.Versions
					}
					if !core.Exists(e.Path("~/.nvm/nvm.sh")) {
						if err := nvmInstall(e); err != nil {
							return err
						}
					}
					for _, v := range args {
						if strings.HasPrefix(v, "-") {
							continue
						}
						if err := valid(v); err != nil {
							return err
						}
						if matching(nodeInstalled(e), v) != "" {
							continue
						}
						if err := nvm(e, "install", v); err != nil {
							return err
						}
					}
					// O nvm cria o alias com a primeira versão que instala.
					if len(nodeInstalled(e)) == 0 || nodeDefault(e) == "" {
						if err := nvm(e, "alias", "default", e.Defaults.Node.Default); err != nil {
							return err
						}
					}
					return ensureShell(e)
				}},
			updateAction(func(e *core.Env) error {
				if err := nvmInstall(e); err != nil {
					return err
				}
				latest, err := nodeLatest(e)
				if err != nil {
					return err
				}
				have := nodeInstalled(e)
				for _, r := range latest {
					n := strings.TrimPrefix(r.Version, "v")
					major, _, _ := strings.Cut(n, ".")
					old := matching(have, major)
					if old == "" || old == n {
						continue
					}
					if err := nvm(e, "install", n, "--reinstall-packages-from="+old); err != nil {
						return err
					}
					if matching(have, nodeDefault(e)) == old {
						if err := nvm(e, "alias", "default", major); err != nil {
							return err
						}
					}
				}
				return nil
			}),
			configAction(nil, ensureShell),
			{ID: Remove, Key: "r", Label: "remover", Usage: "<versão>|tudo", Confirm: "Essa versão do Node e os pacotes globais dela serão apagados.",
				Choices: func(e *core.Env) ([]Choice, error) {
					c, err := pick(e)
					return append(c, Choice{Value: "tudo", Label: "o nvm e todas as versões"}), err
				},
				Run: func(e *core.Env, args []string) error {
					if len(args) == 0 || args[0] == "tudo" {
						return e.RemoveDir("~/.nvm")
					}
					if err := valid(args[0]); err != nil {
						return err
					}
					if v := nodeInstalled(e); matching(v, args[0]) == matching(v, nodeDefault(e)) && len(v) > 1 {
						return errors.New("essa é a versão padrão; troque antes de remover")
					}
					return nvm(e, "uninstall", args[0])
				}},
		},
	}
}

// ---- Python ----

var pythonVersionRe = regexp.MustCompile(`^3\.[0-9]+(\.[0-9]+)?$`)

func pythonInstalled(e *core.Env) []string {
	dirs, _ := filepath.Glob(e.Path("~/.local/share/uv/python/cpython-3.*"))
	seen := map[string]bool{}
	var out []string
	for _, d := range dirs {
		v := strings.Split(strings.TrimPrefix(filepath.Base(d), "cpython-"), "-")[0]
		if p := strings.SplitN(v, ".", 3); len(p) >= 2 && !strings.Contains(filepath.Base(d), "freethreaded") {
			v = p[0] + "." + p[1]
		}
		if pythonVersionRe.MatchString(v) && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return sortVersions(out)
}

func pythonDefault(e *core.Env) string { return readTrim(e.Path("~/.config/uv/.python-version")) }

func uvVersion(e *core.Env) string {
	out, _ := e.Query("uv", "--version")
	if f := strings.Fields(out); len(f) > 1 {
		return f[1]
	}
	return ""
}

// pythonUse muda o padrão do uv e o comando "python". O "python3" continua
// sendo o do Ubuntu, porque programas do sistema dependem dele.
func pythonUse(e *core.Env, v string) error {
	if !pythonVersionRe.MatchString(v) {
		return fmt.Errorf("versão inválida: %q (use algo como 3.14)", v)
	}
	if pythonDefault(e) != v {
		if err := e.Run("uv", "python", "pin", "--global", v); err != nil {
			return err
		}
	}
	path, err := e.Query("uv", "python", "find", "--managed-python", v)
	if err != nil || path == "" {
		if e.DryRun {
			return nil
		}
		return fmt.Errorf("o Python %s não está instalado; rode: ws python install %s", v, v)
	}
	return e.Symlink(path, "~/.local/bin/python")
}

func python() *Module {
	pick := func(e *core.Env) ([]Choice, error) {
		v := pythonInstalled(e)
		if len(v) == 0 {
			return nil, errors.New("nenhuma versão instalada pelo uv")
		}
		return choices(v, pythonDefault(e)), nil
	}
	return &Module{
		ID: "python", Group: GroupLanguages, Name: "Python", Summary: "Versões do Python com uv",
		Status: func(e *core.Env) Status {
			var s Status
			uv, v := uvVersion(e), pythonInstalled(e)
			switch {
			case uv != "" && len(v) > 0:
				s.State = Installed
			case uv != "":
				s.State = Partial
			}
			s.add("Versão padrão", pythonDefault(e))
			s.add("Instaladas", strings.Join(v, "  "))
			s.add("uv", uv)
			if uv != "" {
				if r, err := e.GitHubLatest("astral-sh/uv"); err == nil && compareVersions(r.Version(), uv) > 0 {
					s.Update = "uv " + r.Version()
				}
			}
			return s
		},
		Actions: []Action{
			{ID: "use", Key: "t", Label: "trocar", Usage: "<versão>", Choices: pick, Quick: true, Run: func(e *core.Env, args []string) error {
				v, err := oneArg(args, "a versão, por exemplo: ws python use 3.13")
				if err != nil {
					return err
				}
				if !contains(pythonInstalled(e), v) {
					return fmt.Errorf("o Python %s não está instalado; rode: ws python install %s", v, v)
				}
				return pythonUse(e, v)
			}},
			{ID: Install, Key: "i", Label: "instalar", Usage: "[versão...]", Multi: true,
				Choices: func(e *core.Env) ([]Choice, error) {
					have := pythonInstalled(e)
					var out []Choice
					for _, v := range []string{"3.14", "3.13", "3.12", "3.11", "3.10"} {
						out = append(out, Choice{Value: v, Label: v, On: contains(have, v) || (len(have) == 0 && contains(e.Defaults.Python.Versions, v))})
					}
					return out, nil
				},
				Run: func(e *core.Env, args []string) error {
					if len(args) == 0 {
						args = e.Defaults.Python.Versions
					}
					if uvVersion(e) == "" {
						if err := e.RunScript("https://astral.sh/uv/install.sh", "sh", []string{"UV_NO_MODIFY_PATH=1"}); err != nil {
							return err
						}
					}
					have := pythonInstalled(e)
					var add []string
					for _, v := range args {
						if strings.HasPrefix(v, "-") || contains(have, v) {
							continue
						}
						if !pythonVersionRe.MatchString(v) {
							return fmt.Errorf("versão inválida: %q", v)
						}
						add = append(add, v)
					}
					if len(add) > 0 {
						if err := e.Run("uv", append([]string{"python", "install"}, add...)...); err != nil {
							return err
						}
					}
					if pythonDefault(e) == "" {
						v := e.Defaults.Python.Default
						if !contains(add, v) && !contains(have, v) {
							v = add[0]
						}
						if err := pythonUse(e, v); err != nil {
							return err
						}
					}
					return ensureShell(e)
				}},
			updateAction(func(e *core.Env) error {
				if err := e.Run("uv", "self", "update"); err != nil {
					return err
				}
				if len(pythonInstalled(e)) == 0 {
					return nil
				}
				return e.Run("uv", "python", "upgrade")
			}),
			configAction(nil, ensureShell),
			{ID: Remove, Key: "r", Label: "remover", Usage: "<versão>", Choices: pick, Confirm: "Ambientes virtuais que usam essa versão deixam de funcionar.",
				Run: func(e *core.Env, args []string) error {
					v, err := oneArg(args, "a versão")
					if err != nil {
						return err
					}
					if !pythonVersionRe.MatchString(v) {
						return fmt.Errorf("versão inválida: %q", v)
					}
					if v == pythonDefault(e) && len(pythonInstalled(e)) > 1 {
						return errors.New("essa é a versão padrão; troque antes de remover")
					}
					return e.Run("uv", "python", "uninstall", v)
				}},
		},
	}
}

// ---- Go ----

type goFile struct {
	Name   string `json:"filename"`
	OS     string `json:"os"`
	Arch   string `json:"arch"`
	Kind   string `json:"kind"`
	SHA256 string `json:"sha256"`
}

type goRelease struct {
	Version string   `json:"version"`
	Files   []goFile `json:"files"`
}

func goLatest(e *core.Env) (goRelease, error) {
	return core.Cached(e, "go", func() (goRelease, error) {
		b, err := e.Get("https://go.dev/dl/?mode=json")
		if err != nil {
			return goRelease{}, err
		}
		var all []goRelease
		if err := json.Unmarshal(b, &all); err != nil {
			return goRelease{}, err
		}
		if len(all) == 0 {
			return goRelease{}, errors.New("go.dev não informou a versão estável")
		}
		return all[0], nil
	})
}

func goVersion() string { return firstLine(readTrim("/usr/local/go/VERSION")) }

func goInstall(e *core.Env) error {
	r, err := goLatest(e)
	if err != nil {
		return fmt.Errorf("procurar o Go: %w", err)
	}
	if goVersion() == r.Version {
		return nil
	}
	for _, f := range r.Files {
		if f.OS != "linux" || f.Arch != runtime.GOARCH || f.Kind != "archive" {
			continue
		}
		path, err := e.Download("https://go.dev/dl/"+f.Name, f.SHA256)
		if err != nil {
			return err
		}
		// Extrai ao lado e só depois troca, para nunca ficar sem Go.
		return steps(
			func() error { return e.Sudo("rm", "-rf", "/usr/local/go.ws-new") },
			func() error { return e.Sudo("mkdir", "/usr/local/go.ws-new") },
			func() error {
				return e.Sudo("tar", "-C", "/usr/local/go.ws-new", "--strip-components=1", "--no-same-owner", "-xzf", path)
			},
			func() error { return e.Sudo("rm", "-rf", "/usr/local/go") },
			func() error { return e.Sudo("mv", "/usr/local/go.ws-new", "/usr/local/go") },
		)
	}
	return fmt.Errorf("%s não tem versão para %s", r.Version, runtime.GOARCH)
}

func golang() *Module {
	return &Module{
		ID: "go", Group: GroupLanguages, Name: "Go", Summary: "Go oficial, em /usr/local/go",
		Status: func(e *core.Env) Status {
			var s Status
			v := goVersion()
			if v != "" {
				s.State = Installed
				if r, err := goLatest(e); err == nil && r.Version != v {
					s.Update = r.Version
				}
			}
			s.add("Versão", strings.TrimPrefix(v, "go"))
			return s
		},
		Actions: []Action{
			installAction(func(e *core.Env) error {
				if goVersion() == "" {
					if err := goInstall(e); err != nil {
						return err
					}
				}
				return ensureShell(e)
			}),
			updateAction(goInstall),
			configAction(nil, ensureShell),
			removeAction("O Go sai de /usr/local/go. Para compilar o ws de novo, será preciso rodar ./install.sh.", func(e *core.Env) error {
				if goVersion() == "" {
					return nil
				}
				return e.Sudo("rm", "-rf", "/usr/local/go")
			}),
		},
	}
}

// ---- Rust ----

var toolchainRe = regexp.MustCompile(`^(stable|beta|nightly|[0-9]+\.[0-9]+(\.[0-9]+)?)(-[A-Za-z0-9_-]+)?$`)

func rustToolchains(e *core.Env) (list []string, active string) {
	out, _ := e.Query("rustup", "toolchain", "list")
	for _, l := range strings.Split(out, "\n") {
		name, rest, _ := strings.Cut(l, " ")
		if !toolchainRe.MatchString(name) {
			continue
		}
		name, _, _ = strings.Cut(name, "-")
		list = append(list, name)
		if strings.Contains(rest, "default") {
			active = name
		}
	}
	return list, active
}

func rust() *Module {
	pick := func(e *core.Env) ([]Choice, error) {
		v, active := rustToolchains(e)
		if len(v) == 0 {
			return nil, errors.New("nenhuma toolchain instalada")
		}
		return choices(v, active), nil
	}
	components := func(e *core.Env) error {
		have, _ := e.Query("rustup", "component", "list", "--installed")
		var missing []string
		for _, c := range e.Defaults.Rust.Components {
			if !strings.Contains("\n"+have, "\n"+c) {
				missing = append(missing, c)
			}
		}
		if len(missing) == 0 {
			return nil
		}
		return e.Run("rustup", append([]string{"component", "add"}, missing...)...)
	}
	return &Module{
		ID: "rust", Group: GroupLanguages, Name: "Rust", Summary: "rustup com clippy, rustfmt e rust-analyzer",
		Status: func(e *core.Env) Status {
			var s Status
			list, active := rustToolchains(e)
			version, _ := e.Query("rustc", "--version")
			if f := strings.Fields(version); len(f) > 1 {
				version = f[1]
			}
			switch {
			case active != "" && version != "":
				s.State = Installed
			case e.Has("rustup"):
				s.State = Partial
			}
			s.add("Toolchain ativa", active)
			s.add("Versão", version)
			s.add("Instaladas", strings.Join(list, "  "))
			if active == "stable" {
				latest, err := core.Cached(e, "rust", func() (string, error) {
					b, err := e.Get("https://static.rust-lang.org/release-stable.txt")
					return strings.TrimSpace(string(b)), err
				})
				if err == nil && compareVersions(latest, version) > 0 {
					s.Update = "Rust " + latest
				}
			}
			return s
		},
		Actions: []Action{
			{ID: "use", Key: "t", Label: "trocar", Usage: "<toolchain>", Choices: pick, Quick: true, Run: func(e *core.Env, args []string) error {
				v, err := oneArg(args, "a toolchain, por exemplo: ws rust use stable")
				if err != nil {
					return err
				}
				if !toolchainRe.MatchString(v) {
					return fmt.Errorf("toolchain inválida: %q", v)
				}
				return e.Run("rustup", "default", v)
			}},
			{ID: Install, Key: "i", Label: "instalar", Usage: "[toolchain...]", Multi: true,
				Choices: func(e *core.Env) ([]Choice, error) {
					have, _ := rustToolchains(e)
					var out []Choice
					for _, v := range []string{"stable", "beta", "nightly"} {
						out = append(out, Choice{Value: v, Label: v, On: contains(have, v) || (len(have) == 0 && v == e.Defaults.Rust.Default)})
					}
					return out, nil
				},
				Run: func(e *core.Env, args []string) error {
					// O Rust usa o compilador C para ligar os programas.
					if err := e.Apt("build-essential"); err != nil {
						return err
					}
					if !e.Has("rustup") {
						if err := e.RunScript("https://sh.rustup.rs", "sh", nil, "-y", "--no-modify-path", "--default-toolchain", e.Defaults.Rust.Default); err != nil {
							return err
						}
					}
					have, _ := rustToolchains(e)
					for _, v := range args {
						if strings.HasPrefix(v, "-") || contains(have, v) {
							continue
						}
						if !toolchainRe.MatchString(v) {
							return fmt.Errorf("toolchain inválida: %q", v)
						}
						if err := e.Run("rustup", "toolchain", "install", v); err != nil {
							return err
						}
					}
					if err := components(e); err != nil {
						return err
					}
					return ensureShell(e)
				}},
			updateAction(func(e *core.Env) error { return e.Run("rustup", "update") }),
			configAction(nil, components, ensureShell),
			{ID: Remove, Key: "r", Label: "remover", Usage: "<toolchain>|tudo", Confirm: "A toolchain será apagada.",
				Choices: func(e *core.Env) ([]Choice, error) {
					c, err := pick(e)
					return append(c, Choice{Value: "tudo", Label: "o rustup e tudo o que ele instalou"}), err
				},
				Run: func(e *core.Env, args []string) error {
					if len(args) == 0 || args[0] == "tudo" {
						return e.Run("rustup", "self", "uninstall", "-y")
					}
					if !toolchainRe.MatchString(args[0]) {
						return fmt.Errorf("toolchain inválida: %q", args[0])
					}
					return e.Run("rustup", "toolchain", "uninstall", args[0])
				}},
		},
	}
}
