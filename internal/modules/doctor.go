package modules

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/mateuskolap/personal-workspace/internal/core"
)

// Finding é um resultado do diagnóstico.
type Finding struct {
	OK        bool
	Text, Fix string
}

// Doctor procura problemas comuns. Só lê.
func Doctor(e *core.Env) []Finding {
	var out []Finding
	ok := func(f string, a ...any) { out = append(out, Finding{OK: true, Text: fmt.Sprintf(f, a...)}) }
	bad := func(fix, f string, a ...any) { out = append(out, Finding{Text: fmt.Sprintf(f, a...), Fix: fix}) }

	if e.OS.ID == "ubuntu" && compareVersions(e.OS.Version, "24.04") >= 0 {
		ok("%s é compatível", e.OS.Name)
	} else {
		bad("Use o Ubuntu 24.04 ou mais novo.", "%s não foi testado com o ws", e.OS.Name)
	}

	if shellReady(e) {
		ok("O ~/.bashrc carrega o ws")
	} else {
		bad("Rode: ws terminal install", "O ~/.bashrc ainda não carrega o ws")
	}

	// Confere quem responde por cada comando no terminal do usuário, e não no
	// PATH interno do ws.
	shims := e.DataDir("shims") + string(filepath.Separator)
	for _, c := range []struct{ name, want, fix string }{
		{"php", shims, "Abra um terminal novo. Se continuar, rode: ws php config"},
		{"composer", e.DataDir("bin") + "/", "Abra um terminal novo. Se continuar, rode: ws php config"},
		{"node", e.Path("~/.nvm/"), "Abra um terminal novo. Se continuar, rode: ws node config"},
		{"laravel", e.Path("~/.laravel/"), "Abra um terminal novo. Se continuar, rode: ws laravel config"},
	} {
		installed := map[string]bool{
			"php": core.Exists(shims + "php"), "composer": core.Exists(composerPath(e)),
			"node": len(nodeInstalled(e)) > 0, "laravel": core.Exists(e.Path("~/.laravel/bin/laravel")),
		}[c.name]
		if !installed {
			continue
		}
		switch got := lookIn(e.ShellPath, c.name); {
		case strings.HasPrefix(got, c.want):
			ok("%s vem de %s", c.name, e.Short(got))
		case got == "":
			bad(c.fix, "%s está instalado, mas fora do PATH deste terminal", c.name)
		case strings.Contains(got, "/yerd/"):
			bad(c.fix, "O Yerd está na frente do ws no comando %s (%s)", c.name, e.Short(got))
		default:
			bad(c.fix, "%s vem de %s, e não do ws", c.name, e.Short(got))
		}
	}
	if core.Exists(e.Path("~/.local/share/yerd")) {
		ok("O Yerd está instalado e continua onde está; com o ws no terminal, o php do ws tem preferência")
	}

	if core.Exists(caddyPath(e)) {
		if unitIs(e, "active", caddyUnit) {
			ok("O Caddy está servindo os sites")
		} else {
			bad("Rode: ws sites config", "O Caddy está desligado, então os sites não abrem")
		}
		if caTrusted(e) {
			ok("O certificado dos sites é aceito pelo sistema")
		} else {
			bad("Rode: ws sites config", "O navegador vai recusar o certificado dos sites")
		}
		if c, err := sitesLoad(e); err != nil {
			bad("Corrija ou apague o arquivo.", "%v", err)
		} else {
			for _, s := range c.Sites {
				if !core.Exists(s.Dir) {
					bad("Rode: ws sites remove "+s.Host, "A pasta do site %s não existe mais (%s)", s.Host, e.Short(s.Dir))
				}
			}
		}
	}

	if e.Has("docker") {
		if _, err := e.Query("docker", "info", "--format", "{{.ID}}"); err == nil {
			ok("O Docker responde")
		} else {
			bad("Saia da sessão e entre de novo. Se continuar, rode: sudo systemctl start docker", "O Docker não responde sem sudo")
		}
	}

	var st syscall.Statfs_t
	if syscall.Statfs(e.Home, &st) == nil {
		free := st.Bavail * uint64(st.Bsize) >> 30
		if free < 10 {
			bad("Libere espaço antes de instalar tudo.", "Só restam %d GB livres", free)
		} else {
			ok("%d GB livres em disco", free)
		}
	}

	if s, err := os.Stat(e.Path("~/.bashrc.local")); err == nil {
		if s.Mode().Perm()&0o077 != 0 {
			bad("Rode: chmod 600 ~/.bashrc.local", "Outros usuários podem ler o ~/.bashrc.local")
		} else {
			ok("O ~/.bashrc.local só pode ser lido por você")
		}
	}
	if b, err := os.ReadFile(e.Path("~/.bashrc")); err == nil && len(core.FindSecrets(b)) > 0 {
		bad("Mova essas linhas para ~/.bashrc.local.", "O ~/.bashrc tem acessos ou segredos (%s)", strings.Join(core.FindSecrets(b), ", "))
	}

	if ghLogged(e) != "" {
		cmd := exec.CommandContext(e.Ctx, "gh", "repo", "view", "--json", "visibility", "-q", ".visibility")
		cmd.Dir = e.Repo
		switch b, err := cmd.Output(); {
		case err != nil:
			bad("Confira a conexão e o login: gh auth status", "Não consegui conferir se o repositório é privado")
		case strings.TrimSpace(string(b)) == "PRIVATE":
			ok("O repositório é privado")
		default:
			bad("Rode: gh repo edit --visibility private", "O repositório é público, e a Operator Mono é uma fonte paga")
		}
	}
	return out
}

func lookIn(path, name string) string {
	for _, d := range filepath.SplitList(path) {
		p := filepath.Join(d, name)
		if s, err := os.Stat(p); err == nil && !s.IsDir() && s.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}
