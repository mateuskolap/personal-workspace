package agents

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/mateuskolap/personal-workspace/internal/core"
)

const (
	projectsDir  = "~/Dev"
	worktreesDir = "~/Dev/worktrees"
)

// Project é um repositório Git em ~/Dev.
type Project struct {
	Name, Dir string
	used      time.Time
}

// Worktree é uma pasta de trabalho de um projeto.
type Worktree struct {
	Dir, Branch string
	Main        bool // a pasta original do projeto
}

func git(e *core.Env, dir string, args ...string) (string, error) {
	return e.Query("git", append([]string{"-C", dir}, args...)...)
}

// Projects lista os repositórios, do usado mais recentemente para o mais antigo.
func Projects(e *core.Env) []Project {
	root := e.Path(projectsDir)
	var out []Project
	for _, p := range []string{"*/.git", "*/*/.git"} {
		found, _ := filepath.Glob(filepath.Join(root, p))
		for _, g := range found {
			// Em uma worktree, .git é um arquivo.
			if st, err := os.Stat(g); err == nil && st.IsDir() {
				out = append(out, project(e, filepath.Dir(g)))
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].used.After(out[j].used) })
	return out
}

func project(e *core.Env, dir string) Project {
	p := Project{Name: filepath.Base(dir), Dir: dir}
	if rel, err := filepath.Rel(e.Path(projectsDir), dir); err == nil && !strings.HasPrefix(rel, "..") {
		p.Name = rel
	}
	// O registro muda a cada commit e a cada troca de branch.
	for _, f := range []string{"logs/HEAD", "HEAD"} {
		if st, err := os.Stat(filepath.Join(dir, ".git", f)); err == nil {
			p.used = st.ModTime()
			break
		}
	}
	return p
}

// ProjectAt acha o projeto de uma pasta, mesmo dentro de uma worktree.
func ProjectAt(e *core.Env, dir string) (Project, bool) {
	out, err := git(e, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil || filepath.Base(out) != ".git" {
		return Project{}, false
	}
	return project(e, filepath.Dir(out)), true
}

// Worktrees lista as pastas de trabalho; a do próprio projeto vem primeiro.
func (p Project) Worktrees(e *core.Env) ([]Worktree, error) {
	out, err := git(e, p.Dir, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, fmt.Errorf("listar as worktrees de %s: %w", p.Name, err)
	}
	var list []Worktree
	for i, block := range strings.Split(out, "\n\n") {
		w := Worktree{Main: i == 0}
		gone := false
		for _, l := range strings.Split(block, "\n") {
			key, val, _ := strings.Cut(l, " ")
			switch key {
			case "worktree":
				w.Dir = val
			case "branch":
				w.Branch = strings.TrimPrefix(val, "refs/heads/")
			case "prunable":
				gone = true
			}
		}
		if w.Dir != "" && !gone {
			list = append(list, w)
		}
	}
	return list, nil
}

// Bases são os pontos de partida de uma branch nova: a principal do GitHub e a
// que está aberta na pasta do projeto.
func (p Project) Bases(e *core.Env) []string {
	var out []string
	if b, err := git(e, p.Dir, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
		out = append(out, b)
	}
	cur, _ := git(e, p.Dir, "branch", "--show-current")
	if _, err := git(e, p.Dir, "rev-parse", "--verify", "--quiet", "HEAD"); err != nil || cur == "" {
		return out // sem commits, ou fora de uma branch
	}
	if len(out) == 0 || out[0] != "origin/"+cur {
		out = append(out, cur)
	}
	return out
}

// Branches lista as que ainda não têm worktree, das mais recentes para as mais
// antigas. As que só existem no GitHub aparecem sem o "origin/".
func (p Project) Branches(e *core.Env) []string {
	seen := map[string]bool{"HEAD": true}
	list, _ := p.Worktrees(e)
	for _, w := range list {
		seen[w.Branch] = true
	}
	refs, _ := git(e, p.Dir, "for-each-ref", "--sort=-committerdate", "--format=%(refname)", "refs/heads", "refs/remotes/origin")
	var out []string
	for _, r := range strings.Fields(refs) {
		b := strings.TrimPrefix(strings.TrimPrefix(r, "refs/heads/"), "refs/remotes/origin/")
		if !seen[b] {
			seen[b] = true
			out = append(out, b)
		}
	}
	return out
}

func (p Project) hasRef(e *core.Env, ref string) bool {
	_, err := git(e, p.Dir, "rev-parse", "--verify", "--quiet", ref)
	return err == nil
}

// Exists diz se a branch já existe, aqui ou no GitHub.
func (p Project) Exists(e *core.Env, branch string) bool {
	return p.hasRef(e, "refs/heads/"+branch) || p.hasRef(e, "refs/remotes/origin/"+branch)
}

var (
	accents = strings.NewReplacer("á", "a", "à", "a", "â", "a", "ã", "a", "é", "e", "ê", "e", "í", "i",
		"ó", "o", "ô", "o", "õ", "o", "ú", "u", "ü", "u", "ç", "c")
	notBranch = regexp.MustCompile(`[^a-z0-9._]+`)
	dots      = regexp.MustCompile(`\.{2,}`)
)

// BranchName transforma o que foi digitado em um nome de branch válido:
// "feat/Validar telefone" vira "feat/validar-telefone". Vazio quando falta o
// nome depois da última barra.
func BranchName(text string) string {
	parts := strings.Split(accents.Replace(strings.ToLower(strings.TrimSpace(text))), "/")
	for i, s := range parts {
		s = dots.ReplaceAllString(notBranch.ReplaceAllString(s, "-"), ".")
		s = strings.Trim(strings.TrimSuffix(strings.Trim(s, "-."), ".lock"), "-.")
		if s == "" {
			return ""
		}
		parts[i] = s
	}
	return strings.Join(parts, "/")
}

// WorktreeDir é onde fica a worktree de uma branch.
func (p Project) WorktreeDir(e *core.Env, branch string) string {
	flat := func(s string) string { return strings.ReplaceAll(s, "/", "-") }
	return filepath.Join(e.Path(worktreesDir), flat(p.Name), flat(branch))
}

// fetch atualiza uma branch do GitHub. Sem rede, segue com o que já existe.
func (p Project) fetch(e *core.Env, branch string) {
	ctx, cancel := context.WithTimeout(e.Ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", p.Dir, "fetch", "--quiet", "origin", branch)
	// Sem terminal, o Git e o SSH falham em vez de pedir senha por cima da tela.
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "SSH_ASKPASS_REQUIRE=never")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Run(); err != nil {
		e.Log("! não consegui atualizar %s do GitHub; usei a versão que já estava aqui", branch)
	}
}

// Create cria a worktree de uma branch. Se a branch não existe, ela nasce de base.
func (p Project) Create(e *core.Env, branch, base string) (Worktree, error) {
	w := Worktree{Dir: p.WorktreeDir(e, branch), Branch: branch}
	if core.Exists(w.Dir) {
		return w, fmt.Errorf("a pasta %s já existe", e.Short(w.Dir))
	}
	args := []string{"-C", p.Dir, "worktree", "add"}
	remote := "refs/remotes/origin/" + branch
	switch {
	case p.hasRef(e, "refs/heads/"+branch):
		args = append(args, w.Dir, branch)
	case p.hasRef(e, remote):
		if !e.DryRun {
			p.fetch(e, branch)
		}
		args = append(args, "--track", "-b", branch, w.Dir, "origin/"+branch)
	case base == "":
		return w, errors.New("o projeto ainda não tem commits; faça o primeiro antes de criar uma worktree")
	default:
		if b, ok := strings.CutPrefix(base, "origin/"); ok && !e.DryRun {
			p.fetch(e, b)
		}
		args = append(args, "--no-track", "-b", branch, w.Dir, base)
	}
	if err := e.Run("git", args...); err != nil {
		return w, err
	}
	return w, p.copyLocal(e, w)
}

// copyLocal leva para a worktree os arquivos que o Git ignora e sem os quais o
// projeto não roda.
func (p Project) copyLocal(e *core.Env, w Worktree) error {
	for _, pattern := range []string{".env", ".env.*", "auth.json", ".claude/settings.local.json"} {
		files, _ := filepath.Glob(filepath.Join(p.Dir, pattern))
		for _, f := range files {
			rel, err := filepath.Rel(p.Dir, f)
			if err != nil {
				return err
			}
			dest := filepath.Join(w.Dir, rel)
			if _, err := git(e, p.Dir, "check-ignore", "--quiet", rel); err != nil || core.Exists(dest) {
				continue
			}
			st, err := os.Stat(f)
			if errors.Is(err, fs.ErrNotExist) || (err == nil && !st.Mode().IsRegular()) {
				continue
			}
			data, err := os.ReadFile(f)
			if err != nil {
				return fmt.Errorf("copiar %s: %w", rel, err)
			}
			if err := e.WriteFile(dest, data, st.Mode().Perm()); err != nil {
				return fmt.Errorf("copiar %s: %w", rel, err)
			}
		}
	}
	return nil
}

// Setup é o comando que instala as dependências que faltam em uma pasta.
func Setup(e *core.Env, dir string) string {
	has := func(name string) bool { return core.Exists(filepath.Join(dir, name)) }
	var cmds []string
	if has("composer.json") && !has("vendor") && e.Has("composer") {
		cmds = append(cmds, "composer install")
	}
	if !has("node_modules") {
		for _, l := range []struct{ lock, bin, cmd string }{
			{"package-lock.json", "npm", "npm ci"}, {"pnpm-lock.yaml", "pnpm", "pnpm install"},
			{"yarn.lock", "yarn", "yarn install"}, {"bun.lock", "bun", "bun install"},
		} {
			// Um package-lock.json sozinho não é um projeto de Node.
			if has(l.lock) && has("package.json") && e.Has(l.bin) {
				cmds = append(cmds, l.cmd)
				break
			}
		}
	}
	if has("uv.lock") && !has(".venv") && e.Has("uv") {
		cmds = append(cmds, "uv sync")
	}
	return strings.Join(cmds, " && ")
}

// Old é uma worktree criada pelo ws, com o que se perderia ao apagá-la.
type Old struct {
	Worktree
	Project Project
	Dirty   int  // arquivos sem commit
	Merged  bool // a branch não tem nada que já não esteja na principal
	Open    bool // está aberta no Limux
}

// Created lista as worktrees criadas pelo ws em todos os projetos.
func Created(e *core.Env) []Old {
	open := OpenDirs(e)
	root := e.Path(worktreesDir) + string(filepath.Separator)
	var out []Old
	for _, p := range Projects(e) {
		list, err := p.Worktrees(e)
		if err != nil {
			continue
		}
		for _, w := range list {
			if w.Main || !strings.HasPrefix(w.Dir, root) {
				continue
			}
			o := Old{Worktree: w, Project: p}
			_, o.Open = open[w.Dir]
			if s, err := git(e, w.Dir, "status", "--porcelain"); err != nil {
				o.Dirty = 1 // na dúvida, não apaga
			} else if s != "" {
				o.Dirty = len(strings.Split(s, "\n"))
			}
			if b, err := git(e, p.Dir, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil && w.Branch != "" {
				n, err := git(e, p.Dir, "rev-list", "--count", "refs/heads/"+w.Branch, "--not", b)
				o.Merged = err == nil && n == "0"
			}
			out = append(out, o)
		}
	}
	return out
}

// Delete apaga a pasta. A branch só sai junto se já estiver na principal.
func (o Old) Delete(e *core.Env) error {
	switch {
	case o.Open:
		return fmt.Errorf("%s está aberta no Limux; feche o workspace antes", e.Short(o.Dir))
	case o.Dirty > 0:
		return fmt.Errorf("%s tem mudanças sem commit; não apaguei", e.Short(o.Dir))
	case o.Branch == "":
		return fmt.Errorf("%s não está em uma branch, e os commits poderiam se perder; não apaguei", e.Short(o.Dir))
	}
	// Sem --force, o Git também recusa se algo mudou neste meio-tempo.
	if err := e.Run("git", "-C", o.Project.Dir, "worktree", "remove", o.Dir); err != nil {
		return err
	}
	if !o.Merged {
		e.Log("  a branch %s ficou, porque tem commits que não estão na principal", o.Branch)
		return nil
	}
	return e.Run("git", "-C", o.Project.Dir, "branch", "-D", o.Branch)
}
