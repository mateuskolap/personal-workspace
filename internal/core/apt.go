package core

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// AptInstalled diz se um pacote está instalado.
func (e *Env) AptInstalled(pkg string) bool { return e.AptVersion(pkg) != "" }

// AptVersion devolve a versão instalada de um pacote, ou "".
func (e *Env) AptVersion(pkg string) string {
	out, err := e.Query("dpkg-query", "-W", "-f=${db:Status-Status} ${Version}", pkg)
	if err != nil {
		return ""
	}
	v, ok := strings.CutPrefix(out, "installed ")
	if !ok {
		return ""
	}
	return v
}

// AptPackages lista os pacotes instalados que casam com um padrão.
func (e *Env) AptPackages(pattern string) map[string]string {
	out, _ := e.Query("dpkg-query", "-W", "-f=${db:Status-Status} ${Package} ${Version}\n", pattern)
	pkgs := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) == 3 && f[0] == "installed" {
			pkgs[f[1]] = f[2]
		}
	}
	return pkgs
}

// AptUpdates diz quais dos pacotes têm versão nova, segundo as listas locais.
func (e *Env) AptUpdates(pkgs ...string) []string {
	if len(pkgs) == 0 {
		return nil
	}
	out, _ := e.Query("env", append([]string{"LC_ALL=C", "apt-cache", "policy"}, pkgs...)...)
	return parsePolicy(out)
}

func parsePolicy(out string) []string {
	var updates []string
	var pkg, installed string
	for _, l := range strings.Split(out, "\n") {
		switch t := strings.TrimSpace(l); {
		case !strings.HasPrefix(l, " ") && strings.HasSuffix(l, ":"):
			pkg = strings.TrimSuffix(l, ":")
		case strings.HasPrefix(t, "Installed: "):
			installed = strings.TrimPrefix(t, "Installed: ")
		case strings.HasPrefix(t, "Candidate: "):
			if c := strings.TrimPrefix(t, "Candidate: "); installed != "(none)" && c != installed {
				updates = append(updates, pkg)
			}
		}
	}
	return updates
}

// AptHas diz se um pacote pode ser instalado pelas fontes atuais.
func (e *Env) AptHas(pkg string) bool {
	out, _ := e.Query("env", "LC_ALL=C", "apt-cache", "policy", pkg)
	return strings.Contains(out, "Candidate: ") && !strings.Contains(out, "Candidate: (none)")
}

func (e *Env) aptGet(args ...string) error {
	base := []string{"env", "DEBIAN_FRONTEND=noninteractive", "NEEDRESTART_SUSPEND=1",
		"apt-get", "-o", "DPkg::Lock::Timeout=180"}
	return e.Sudo(append(base, args...)...)
}

// AptRefresh atualiza as listas de pacotes, uma vez por execução.
func (e *Env) AptRefresh() error {
	e.run.mu.Lock()
	done := e.run.aptUpdated
	e.run.aptUpdated = true
	e.run.mu.Unlock()
	if done {
		return nil
	}
	return e.aptGet("update")
}

// Apt instala os pacotes que faltam.
func (e *Env) Apt(pkgs ...string) error {
	var missing []string
	for _, p := range pkgs {
		if strings.HasPrefix(p, "/") || (!e.AptInstalled(p) && (!e.DryRun || e.once("apt:"+p))) {
			missing = append(missing, p)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	if err := e.AptRefresh(); err != nil {
		return err
	}
	return e.aptGet(append([]string{"install", "-y"}, missing...)...)
}

// AptUpgrade atualiza só os pacotes pedidos, se houver versão nova.
func (e *Env) AptUpgrade(pkgs ...string) error {
	if len(pkgs) == 0 {
		return nil
	}
	if err := e.AptRefresh(); err != nil {
		return err
	}
	if !e.DryRun {
		if pkgs = e.AptUpdates(pkgs...); len(pkgs) == 0 {
			return nil
		}
	}
	return e.aptGet(append([]string{"install", "-y", "--only-upgrade"}, pkgs...)...)
}

// AptRemove remove os pacotes que estiverem instalados.
func (e *Env) AptRemove(pkgs ...string) error {
	var present []string
	for _, p := range pkgs {
		if e.AptInstalled(p) {
			present = append(present, p)
		}
	}
	if len(present) == 0 {
		return nil
	}
	return e.aptGet(append([]string{"remove", "-y"}, present...)...)
}

// AptRepo é uma fonte de pacotes de terceiros.
type AptRepo struct {
	Name       string // nome do arquivo em sources.list.d
	URI        string
	Suite      string
	Components string
	KeyURL     string
	KeyPath    string
}

// AptSource cadastra uma fonte, se ela ainda não existir.
func (e *Env) AptSource(r AptRepo) error {
	if sourceConfigured("/etc/apt/sources.list.d", r.URI) || !e.once("repo:"+r.URI) {
		return nil
	}
	if err := e.Apt("ca-certificates"); err != nil {
		return err
	}
	key, err := e.Download(r.KeyURL, "")
	if err != nil {
		return err
	}
	src := fmt.Sprintf("Types: deb\nURIs: %s\nSuites: %s\n", r.URI, r.Suite)
	if r.Components != "" {
		src += fmt.Sprintf("Components: %s\n", r.Components)
	}
	src += fmt.Sprintf("Architectures: %s\nSigned-By: %s\n", runtime.GOARCH, r.KeyPath)
	list := "/tmp/ws/" + r.Name + ".sources"
	if !e.DryRun {
		data, err := os.ReadFile(key)
		if err != nil {
			return err
		}
		if strings.HasSuffix(r.KeyPath, ".gpg") {
			if data, err = dearmor(data); err != nil {
				return fmt.Errorf("chave de %s: %w", r.Name, err)
			}
			if err := os.WriteFile(key, data, 0o644); err != nil {
				return err
			}
		}
		list = filepath.Join(filepath.Dir(key), r.Name+".sources")
		if err := os.WriteFile(list, []byte(src), 0o644); err != nil {
			return err
		}
	}
	if err := e.Sudo("install", "-D", "-m", "644", key, r.KeyPath); err != nil {
		return err
	}
	if err := e.Sudo("install", "-m", "644", list, "/etc/apt/sources.list.d/"+r.Name+".sources"); err != nil {
		return err
	}
	e.ForgetAptRefresh()
	return nil
}

// ForgetAptRefresh obriga a próxima instalação a atualizar as listas.
func (e *Env) ForgetAptRefresh() {
	e.run.mu.Lock()
	e.run.aptUpdated = false
	e.run.mu.Unlock()
}

func sourceConfigured(dir, uri string) bool {
	uri = strings.TrimSuffix(uri, "/")
	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	for _, f := range files {
		if !strings.HasSuffix(f, ".list") && !strings.HasSuffix(f, ".sources") {
			continue
		}
		b, _ := os.ReadFile(f)
		disabled := strings.Contains(string(b), "Enabled: no")
		for _, l := range strings.Split(string(b), "\n") {
			if l = strings.TrimSpace(l); !disabled && !strings.HasPrefix(l, "#") && strings.Contains(l, uri) {
				return true
			}
		}
	}
	return false
}

// dearmor converte uma chave PGP em texto para o formato binário que o apt lê.
func dearmor(data []byte) ([]byte, error) {
	text := strings.ReplaceAll(string(data), "\r", "")
	if !strings.HasPrefix(strings.TrimSpace(text), "-----BEGIN PGP") {
		return data, nil // já é binária
	}
	_, body, ok := strings.Cut(text, "\n\n")
	if !ok {
		return nil, errors.New("formato inesperado")
	}
	var b strings.Builder
	for _, l := range strings.Split(body, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "-----") || strings.HasPrefix(l, "=") {
			break
		}
		b.WriteString(l)
	}
	return base64.StdEncoding.DecodeString(b.String())
}
