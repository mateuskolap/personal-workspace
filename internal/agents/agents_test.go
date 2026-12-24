package agents

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mateuskolap/personal-workspace/internal/core"
)

func write(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

func run(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// setup cria um "GitHub" local com a branch main e um projeto clonado dele.
func setup(t *testing.T) (*core.Env, Project, *bytes.Buffer) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", os.Getenv("PATH"))
	write(t, home+"/.gitconfig", "[user]\nname=t\nemail=t@example.com\n[init]\ndefaultBranch=main\n", 0o644)
	origin := filepath.Join(home, "origin")
	run(t, home, "init", "-q", origin)
	write(t, origin+"/.gitignore", ".env\nauth.json\n/banco.sqlite\n", 0o644)
	run(t, origin, "add", ".")
	run(t, origin, "commit", "-qm", "um")
	dir := filepath.Join(home, "Dev", "loja")
	run(t, home, "clone", "-q", origin, dir)
	out := &bytes.Buffer{}
	e := (&core.Env{Home: home}).With(context.Background(), out, false)
	list := Projects(e)
	if len(list) != 1 || list[0].Name != "loja" || list[0].Dir != dir {
		t.Fatalf("projetos: %+v", list)
	}
	return e, list[0], out
}

func TestBranchName(t *testing.T) {
	for in, want := range map[string]string{
		"feat/Validação de telefone": "feat/validacao-de-telefone",
		"  corrigir   login! ":       "corrigir-login",
		"feat/":                      "", "feat//x": "", "": "", "../x": "", "a..b": "a.b", "x.lock": "x", "-x-": "x",
		"fix/#123: erro~1^": "fix/123-erro-1",
	} {
		if got := BranchName(in); got != want {
			t.Errorf("%q: %q, queria %q", in, got, want)
		}
	}
}

func TestInstalledIgnoresVSCodeStub(t *testing.T) {
	dir := t.TempDir()
	write(t, dir+"/copilot-shim/copilot", "#!/bin/sh\n", 0o755)
	write(t, dir+"/bin/codex", "#!/bin/sh\n", 0o755)
	write(t, dir+"/bin/amp", "não é executável", 0o644)
	if err := os.Symlink(dir+"/copilot-shim/copilot", dir+"/bin/copilot"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+"/bin")
	if got := Installed(); len(got) != 1 || got[0].Bin != "codex" {
		t.Errorf("agentes: %+v", got)
	}
}

func TestCreateWorktree(t *testing.T) {
	e, p, out := setup(t)
	write(t, p.Dir+"/.env", "A=1", 0o600)
	write(t, p.Dir+"/banco.sqlite", "dados", 0o644)
	// O commit novo do GitHub tem de entrar na worktree.
	write(t, e.Home+"/origin/novo", "x", 0o644)
	run(t, e.Home+"/origin", "add", ".")
	run(t, e.Home+"/origin", "commit", "-qm", "dois")

	if b := p.Bases(e); len(b) != 1 || b[0] != "origin/main" {
		t.Fatalf("bases: %v", b)
	}
	w, err := p.Create(e, "feat/x", "origin/main")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if w.Dir != e.Path("~/Dev/worktrees/loja/feat-x") || !core.Exists(w.Dir+"/novo") {
		t.Errorf("worktree errada: %+v\n%s", w, out)
	}
	if st, err := os.Stat(w.Dir + "/.env"); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf(".env não foi copiado como era: %v", err)
	}
	if core.Exists(w.Dir + "/banco.sqlite") {
		t.Error("copiou um arquivo que não era de configuração")
	}
	if len(Projects(e)) != 1 {
		t.Error("a worktree virou projeto")
	}
	if got, ok := ProjectAt(e, w.Dir); !ok || got.Dir != p.Dir {
		t.Errorf("projeto da worktree: %+v", got)
	}
	list, err := p.Worktrees(e)
	if err != nil || len(list) != 2 || !list[0].Main || list[1].Branch != "feat/x" || list[1].Main {
		t.Errorf("worktrees: %+v %v", list, err)
	}
	if _, err := p.Create(e, "feat/x", "origin/main"); err == nil {
		t.Error("devia recusar uma pasta que já existe")
	}
}

func TestCreateOffline(t *testing.T) {
	e, p, out := setup(t)
	run(t, p.Dir, "remote", "set-url", "origin", e.Home+"/sumiu")
	if _, err := p.Create(e, "x", "origin/main"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "não consegui atualizar main") {
		t.Errorf("não avisou:\n%s", out)
	}
}

func TestExistingBranches(t *testing.T) {
	e, p, _ := setup(t)
	run(t, e.Home+"/origin", "branch", "remota")
	run(t, p.Dir, "fetch", "-q")
	run(t, p.Dir, "branch", "local")
	got := strings.Join(p.Branches(e), " ")
	if !strings.Contains(got, "remota") || !strings.Contains(got, "local") || strings.Contains(got, "main") || strings.Contains(got, "HEAD") {
		t.Errorf("branches: %s", got)
	}
	for _, b := range []string{"remota", "local"} {
		if w, err := p.Create(e, b, ""); err != nil || !core.Exists(w.Dir) {
			t.Errorf("%s: %v", b, err)
		}
	}
	if up, _ := git(e, p.WorktreeDir(e, "remota"), "rev-parse", "--abbrev-ref", "@{upstream}"); up != "origin/remota" {
		t.Errorf("a branch remota devia acompanhar o GitHub: %q", up)
	}
}

func TestDelete(t *testing.T) {
	e, p, _ := setup(t)
	for _, b := range []string{"limpa", "suja", "commits"} {
		if _, err := p.Create(e, b, "origin/main"); err != nil {
			t.Fatal(err)
		}
	}
	write(t, p.WorktreeDir(e, "suja")+"/a", "x", 0o644)
	c := p.WorktreeDir(e, "commits")
	write(t, c+"/a", "x", 0o644)
	run(t, c, "add", ".")
	run(t, c, "commit", "-qm", "meu")
	// Uma worktree feita à mão, em outro lugar, não é do ws.
	run(t, p.Dir, "worktree", "add", "-q", "-b", "mao", e.Home+"/mao")

	list := Created(e)
	if len(list) != 3 {
		t.Fatalf("worktrees do ws: %+v", list)
	}
	for _, o := range list {
		err := o.Delete(e)
		if dirty := o.Branch == "suja"; (err != nil) != dirty || core.Exists(o.Dir) != dirty {
			t.Errorf("%s: %v", o.Branch, err)
		}
	}
	for b, want := range map[string]bool{"limpa": false, "suja": true, "commits": true, "mao": true} {
		if p.hasRef(e, "refs/heads/"+b) != want {
			t.Errorf("branch %s: existe=%v, queria %v", b, !want, want)
		}
	}
}

func TestDryRunCreatesNothing(t *testing.T) {
	e, p, out := setup(t)
	write(t, p.Dir+"/.env", "A=1", 0o600)
	if _, err := p.Create(e.With(e.Ctx, out, true), "x", "origin/main"); err != nil {
		t.Fatal(err)
	}
	if core.Exists(e.Path("~/Dev/worktrees")) || p.hasRef(e, "refs/heads/x") {
		t.Error("o dry-run criou algo")
	}
}

func TestSetup(t *testing.T) {
	e := (&core.Env{}).With(context.Background(), nil, false)
	bin, dir := t.TempDir(), t.TempDir()
	for _, b := range []string{"composer", "npm"} {
		write(t, bin+"/"+b, "#!/bin/sh\n", 0o755)
	}
	t.Setenv("PATH", bin)
	write(t, dir+"/package-lock.json", "{}", 0o644)
	if got := Setup(e, dir); got != "" {
		t.Errorf("lock sem package.json: %q", got)
	}
	write(t, dir+"/package.json", "{}", 0o644)
	write(t, dir+"/composer.json", "{}", 0o644)
	if got := Setup(e, dir); got != "composer install && npm ci" {
		t.Errorf("%q", got)
	}
	write(t, dir+"/vendor/x", "", 0o644)
	write(t, dir+"/node_modules/x", "", 0o644)
	if got := Setup(e, dir); got != "" {
		t.Errorf("já instalado: %q", got)
	}
}
