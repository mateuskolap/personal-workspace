package modules

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/mateuskolap/personal-workspace/internal/core"
)

//go:embed assets/php-shim
var phpShim []byte

var (
	phpVersionRe = regexp.MustCompile(`^[0-9]\.[0-9]+$`)
	phpExtRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	phpShims     = []string{"php", "phpize", "php-config", "phpdbg"}
)

// Pacotes phpX.Y-* que não são extensões.
var phpNotExt = map[string]bool{"cli": true, "common": true, "fpm": true, "cgi": true, "dev": true, "phpdbg": true, "litespeed": true}

func phpInstalled(e *core.Env) []string {
	var out []string
	for pkg := range e.AptPackages("php[0-9].[0-9]*-cli") {
		out = append(out, strings.TrimSuffix(strings.TrimPrefix(pkg, "php"), "-cli"))
	}
	return sortVersions(out)
}

func phpActive(e *core.Env) string { return readTrim(e.ConfigDir("php-version")) }

func phpSource(e *core.Env) error {
	const uri = "https://packages.sury.org/php"
	return e.AptSource(core.AptRepo{
		Name: "php", URI: uri + "/", Suite: e.OS.Codename, Components: "main",
		KeyURL: uri + "/apt.gpg", KeyPath: "/usr/share/keyrings/ws-sury-php.gpg",
	})
}

func phpPackages(e *core.Env, version string) []string {
	pkgs := []string{"php" + version + "-cli", "php" + version + "-common"}
	for _, x := range e.Defaults.PHP.Extensions {
		pkgs = append(pkgs, "php"+version+"-"+x)
	}
	// A partir do 8.5 o opcache faz parte do PHP e não tem pacote.
	if compareVersions(version, "8.5") < 0 {
		pkgs = append(pkgs, "php"+version+"-opcache")
	}
	return pkgs
}

func phpInstallVersions(e *core.Env, versions []string) error {
	for _, v := range versions {
		if !phpVersionRe.MatchString(v) {
			return fmt.Errorf("versão inválida: %q (use algo como 8.4)", v)
		}
	}
	if err := phpSource(e); err != nil {
		return err
	}
	pkgs := []string{"unzip"} // o Composer usa para extrair os pacotes
	for _, v := range versions {
		pkgs = append(pkgs, phpPackages(e, v)...)
	}
	if err := e.Apt(pkgs...); err != nil {
		return err
	}
	for _, name := range phpShims {
		if err := e.WriteFile(e.DataDir("shims", name), phpShim, 0o755); err != nil {
			return err
		}
	}
	return ensureShell(e)
}

func phpUse(e *core.Env, version string) error {
	if !phpVersionRe.MatchString(version) {
		return fmt.Errorf("versão inválida: %q (use algo como 8.4)", version)
	}
	if installed := phpInstalled(e); !e.DryRun && !contains(installed, version) {
		return fmt.Errorf("o PHP %s não está instalado (há %s); rode: ws php install %s",
			version, strings.Join(installed, ", "), version)
	}
	return e.WriteFile(e.ConfigDir("php-version"), []byte(version+"\n"), 0o644)
}

func composerPath(e *core.Env) string { return e.DataDir("bin", "composer") }

type composerRelease struct {
	Path    string `json:"path"`
	Version string `json:"version"`
}

func composerLatest(e *core.Env) (composerRelease, error) {
	return core.Cached(e, "composer", func() (composerRelease, error) {
		var r struct {
			Stable []composerRelease `json:"stable"`
		}
		b, err := e.Get("https://getcomposer.org/versions")
		if err != nil {
			return composerRelease{}, err
		}
		if err := json.Unmarshal(b, &r); err != nil {
			return composerRelease{}, err
		}
		if len(r.Stable) == 0 {
			return composerRelease{}, errors.New("getcomposer.org não informou a versão estável")
		}
		return r.Stable[0], nil
	})
}

// composerInstall põe o Composer em uma pasta do ws, sem sudo e separado de
// qualquer outro que exista na máquina.
func composerInstall(e *core.Env) error {
	r, err := composerLatest(e)
	if err != nil {
		return fmt.Errorf("procurar o Composer: %w", err)
	}
	if composerVersion(e) == r.Version {
		return nil
	}
	url := "https://getcomposer.org" + r.Path
	sum, err := e.Get(url + ".sha256sum")
	if err != nil {
		return err
	}
	fields := strings.Fields(string(sum))
	if len(fields) == 0 {
		return errors.New("o Composer não informou o SHA-256")
	}
	phar, err := e.Download(url, fields[0])
	if err != nil || e.DryRun {
		return err
	}
	data, err := os.ReadFile(phar)
	if err != nil {
		return err
	}
	if err := e.WriteFile(composerPath(e), data, 0o755); err != nil {
		return err
	}
	return e.WriteFile(e.DataDir("composer-version"), []byte(r.Version+"\n"), 0o644)
}

func composerVersion(e *core.Env) string {
	if !core.Exists(composerPath(e)) {
		return ""
	}
	return readTrim(e.DataDir("composer-version"))
}

// phpExtensions lista as extensões disponíveis de uma versão e marca as que
// estão instaladas.
func phpExtensions(e *core.Env, version string) []Choice {
	prefix := "php" + version + "-"
	installed := e.AptPackages(prefix + "*")
	names := map[string]bool{}
	out, _ := e.Query("apt-cache", "pkgnames", prefix)
	for _, p := range strings.Fields(out) {
		names[strings.TrimPrefix(p, prefix)] = true
	}
	for p := range installed {
		names[strings.TrimPrefix(p, prefix)] = true
	}
	var list []Choice
	for n := range names {
		if !phpNotExt[n] && !strings.HasSuffix(n, "-dbgsym") {
			list = append(list, Choice{Value: n, Label: n, On: installed[prefix+n] != ""})
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].On != list[j].On {
			return list[i].On
		}
		return list[i].Value < list[j].Value
	})
	return list
}

// phpExt instala extensões e remove as que vierem com "-" na frente. A versão
// pode ser o primeiro argumento; sem ela, vale a ativa.
func phpExt(e *core.Env, args []string) error {
	version := phpActive(e)
	if len(args) > 0 && phpVersionRe.MatchString(args[0]) {
		version, args = args[0], args[1:]
	}
	if version == "" {
		return errors.New("nenhuma versão do PHP está ativa")
	}
	if len(args) == 0 {
		return errors.New("informe as extensões, por exemplo: ws php ext xdebug -soap")
	}
	var add, del []string
	for _, a := range args {
		name, remove := strings.CutPrefix(a, "-")
		if !phpExtRe.MatchString(name) || phpNotExt[name] {
			return fmt.Errorf("extensão inválida: %q", name)
		}
		if remove {
			del = append(del, "php"+version+"-"+name)
		} else {
			add = append(add, "php"+version+"-"+name)
		}
	}
	if err := e.Apt(add...); err != nil {
		return err
	}
	if err := e.AptRemove(del...); err != nil {
		return err
	}
	return sitesRestartPHP(e, version)
}

func php() *Module {
	pick := func(e *core.Env) ([]Choice, error) {
		v := phpInstalled(e)
		if len(v) == 0 {
			return nil, errors.New("nenhuma versão do PHP instalada")
		}
		return choices(v, phpActive(e)), nil
	}
	return &Module{
		ID: "php", Group: GroupLanguages, Name: "PHP + Composer", Summary: "Várias versões do PHP lado a lado, com troca sem sudo",
		Status: func(e *core.Env) Status {
			var s Status
			versions, active := phpInstalled(e), phpActive(e)
			composer := composerVersion(e)
			shim := core.Exists(e.DataDir("shims", "php"))
			switch {
			case len(versions) > 0 && composer != "" && shim && contains(versions, active):
				s.State = Installed
			case len(versions) > 0 || composer != "":
				s.State = Partial
			}
			s.add("Versão ativa", active)
			s.add("Instaladas", strings.Join(versions, "  "))
			s.add("Composer", composer)
			if s.State == Missing {
				return s
			}
			var updates []string
			var pkgs []string
			for p := range e.AptPackages("php[0-9].[0-9]*") {
				pkgs = append(pkgs, p)
			}
			if n := len(e.AptUpdates(pkgs...)); n > 0 {
				updates = append(updates, fmt.Sprintf("%d pacotes do PHP", n))
			}
			if r, err := composerLatest(e); err == nil && composer != "" && r.Version != composer {
				updates = append(updates, "Composer "+r.Version)
			}
			s.Update = strings.Join(updates, ", ")
			if f := findUp(".php-version"); f != "" {
				s.Notes = append(s.Notes, fmt.Sprintf("%s pede o PHP %s nesta pasta", e.Short(f), readTrim(f)))
			}
			return s
		},
		Actions: []Action{
			{ID: "use", Key: "t", Label: "trocar", Usage: "<versão>", Choices: pick, Quick: true,
				Run: func(e *core.Env, args []string) error {
					v, err := oneArg(args, "a versão, por exemplo: ws php use 8.4")
					if err != nil {
						return err
					}
					return phpUse(e, v)
				}},
			{ID: Install, Key: "i", Label: "instalar", Usage: "[versão...]",
				Choices: func(e *core.Env) ([]Choice, error) {
					have := phpInstalled(e)
					set := map[string]bool{}
					for _, v := range append(append([]string{}, have...), e.Defaults.PHP.Versions...) {
						set[v] = true
					}
					out, _ := e.Query("apt-cache", "pkgnames", "php")
					for _, p := range strings.Fields(out) {
						v := strings.TrimSuffix(strings.TrimPrefix(p, "php"), "-cli")
						if strings.HasSuffix(p, "-cli") && phpVersionRe.MatchString(v) {
							set[v] = true
						}
					}
					var all []string
					for v := range set {
						all = append(all, v)
					}
					var list []Choice
					for _, v := range sortVersions(all) {
						on := contains(have, v)
						list = append(list, Choice{Value: v, Label: v, On: on || (len(have) == 0 && contains(e.Defaults.PHP.Versions, v))})
					}
					return list, nil
				}, Multi: true,
				Run: func(e *core.Env, args []string) error {
					versions := args
					if len(args) == 0 {
						versions = e.Defaults.PHP.Versions
					}
					var add []string
					for _, v := range versions {
						// Desmarcar aqui não remove: para isso existe "remover".
						if !strings.HasPrefix(v, "-") {
							add = append(add, v)
						}
					}
					if len(add) == 0 {
						return nil
					}
					if err := phpInstallVersions(e, add); err != nil {
						return err
					}
					if phpActive(e) == "" {
						active := e.Defaults.PHP.Default
						if !contains(add, active) {
							active = add[0]
						}
						if err := phpUse(e, active); err != nil {
							return err
						}
					}
					if composerVersion(e) != "" {
						return nil
					}
					return composerInstall(e)
				}},
			updateAction(func(e *core.Env) error {
				var pkgs []string
				for _, v := range phpInstalled(e) {
					for p := range e.AptPackages("php" + v + "-*") {
						pkgs = append(pkgs, p)
					}
				}
				sort.Strings(pkgs)
				updated, err := changes(e, func() error { return e.AptUpgrade(pkgs...) })
				if err != nil {
					return err
				}
				if updated {
					if err := sitesRestartPHP(e, phpInstalled(e)...); err != nil {
						return err
					}
				}
				return composerInstall(e)
			}),
			{ID: "ext", Key: "e", Label: "extensões", Usage: "[versão] <extensão...> (com - na frente, remove)", Multi: true,
				Choices: func(e *core.Env) ([]Choice, error) {
					v := phpActive(e)
					if v == "" {
						return nil, errors.New("nenhuma versão do PHP está ativa")
					}
					return phpExtensions(e, v), nil
				}, Run: phpExt},
			{ID: "pin", Key: "p", Label: "fixar na pasta", Usage: "<versão>", Choices: pick, Quick: true,
				Run: func(e *core.Env, args []string) error {
					v, err := oneArg(args, "a versão, por exemplo: ws php pin 8.3")
					if err != nil {
						return err
					}
					if !phpVersionRe.MatchString(v) {
						return fmt.Errorf("versão inválida: %q", v)
					}
					wd, err := os.Getwd()
					if err != nil {
						return err
					}
					return e.WriteFile(filepath.Join(wd, ".php-version"), []byte(v+"\n"), 0o644)
				}},
			{ID: Configure, Key: "c", Label: "configurar", Run: func(e *core.Env, _ []string) error {
				if v := phpInstalled(e); len(v) > 0 {
					return phpInstallVersions(e, v)
				}
				return errors.New("instale o PHP primeiro")
			}},
			{ID: Remove, Key: "r", Label: "remover", Usage: "[versão]", Confirm: "Os pacotes dessa versão do PHP serão removidos.",
				Choices: func(e *core.Env) ([]Choice, error) {
					c, err := pick(e)
					return append(c, Choice{Value: "tudo", Label: "todas as versões e o Composer"}), err
				},
				Run: func(e *core.Env, args []string) error {
					target := "tudo"
					if len(args) > 0 {
						target = args[0]
					}
					versions := phpInstalled(e)
					if target != "tudo" {
						if !contains(versions, target) {
							return fmt.Errorf("o PHP %s não está instalado", target)
						}
						if target == phpActive(e) && len(versions) > 1 {
							return fmt.Errorf("o PHP %s é o ativo; troque de versão antes de remover", target)
						}
						versions = []string{target}
					}
					for _, v := range versions {
						if s := sitesUsing(e, v); len(s) > 0 {
							return fmt.Errorf("o PHP %s é usado por %s; troque com ws sites php ou remova o site antes", v, strings.Join(s, ", "))
						}
					}
					var pkgs []string
					for _, v := range versions {
						for p := range e.AptPackages("php" + v + "-*") {
							pkgs = append(pkgs, p)
						}
					}
					sort.Strings(pkgs)
					if err := e.AptRemove(pkgs...); err != nil || target != "tudo" {
						return err
					}
					files := []string{composerPath(e), e.DataDir("composer-version"), e.ConfigDir("php-version")}
					for _, n := range phpShims {
						files = append(files, e.DataDir("shims", n))
					}
					for _, f := range files {
						if err := e.RemoveFile(f); err != nil {
							return err
						}
					}
					return nil
				}},
		},
	}
}

// findUp procura um arquivo na pasta atual e nas de cima.
func findUp(name string) string {
	d, err := os.Getwd()
	for err == nil {
		if p := filepath.Join(d, name); core.Exists(p) {
			return p
		}
		if d == filepath.Dir(d) {
			break
		}
		d = filepath.Dir(d)
	}
	return ""
}
