package modules

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/mateuskolap/personal-workspace/internal/core"
)

// SyncItem é uma configuração diferente entre a máquina e o repositório.
type SyncItem struct {
	Module *Module
	core.Diff
}

// Pending lista as diferenças dos módulos instalados.
func Pending(e *core.Env, all []*Module) ([]SyncItem, error) {
	var out []SyncItem
	var errs []error
	for _, m := range all {
		if len(m.Configs) == 0 || m.Status(e).State == Missing {
			continue
		}
		for _, c := range m.Configs {
			d, err := c.Diff(e)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s, %s: %w", m.Name, c.Name, err))
				continue
			}
			if d.State != core.Same && d.State != core.Absent {
				out = append(out, SyncItem{m, d})
			}
		}
	}
	return out, errors.Join(errs...)
}

// Commit grava config/ no Git, depois de procurar segredos em tudo o que
// entraria.
func Commit(e *core.Env, message string, push bool) error {
	files := e.GitPending()
	if len(files) == 0 {
		return errors.New("não há configuração nova para gravar")
	}
	for _, f := range files {
		if strings.HasSuffix(f, ".otf") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(e.Repo, f))
		if errors.Is(err, fs.ErrNotExist) {
			continue // arquivo apagado
		}
		if err != nil {
			return err
		}
		if s := core.FindSecrets(data); len(s) > 0 {
			return fmt.Errorf("%s parece ter segredos (%s); nada foi gravado", f, strings.Join(s, ", "))
		}
	}
	if strings.TrimSpace(message) == "" {
		message = CommitMessage(files)
	}
	if err := e.GitCommit(message, files); err != nil {
		return err
	}
	if push {
		return e.Run("git", "-C", e.Repo, "push")
	}
	return nil
}

// CommitMessage sugere a mensagem a partir das pastas alteradas.
func CommitMessage(files []string) string {
	seen := map[string]bool{}
	var parts []string
	for _, f := range files {
		p := strings.Split(f, "/")
		if len(p) > 2 && !seen[p[1]] {
			seen[p[1]] = true
			parts = append(parts, p[1])
		}
	}
	if len(parts) == 0 {
		return "config: atualiza as versões padrão"
	}
	return "config: atualiza " + strings.Join(parts, ", ")
}
