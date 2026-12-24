// Package core reúne o que todos os módulos usam: executar comandos com log,
// simular (dry-run), escrever arquivos com backup e comparar configurações.
package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// RepoDir é preenchido na compilação (install.sh, via -ldflags).
var RepoDir string

// Env é o ambiente de uma execução. Os módulos só alteram o sistema por meio
// dele, o que garante log, backup e --dry-run em todos.
type Env struct {
	Ctx      context.Context
	Home     string
	User     string
	Repo     string
	OS       OSInfo
	Defaults Defaults

	// DryRun mostra o que seria feito, sem alterar nada.
	DryRun bool
	// NoPrompt impede o sudo de pedir senha (a interface já a pediu antes).
	NoPrompt bool
	// Fresh ignora o cache ao procurar versões novas.
	Fresh bool
	// Answers guarda o que foi perguntado antes da execução (nome, e-mail...).
	Answers map[string]string
	// ShellPath é o PATH original, antes de o ws acrescentar as pastas dele.
	ShellPath string

	out io.Writer
	run *runState
}

// runState é compartilhado pelas cópias de um Env na mesma execução.
type runState struct {
	mu         sync.Mutex
	changes    int
	usedSudo   bool
	aptUpdated bool
	planned    map[string]bool
	tmp        string
	backup     *backupSession
}

// OSInfo identifica a distribuição.
type OSInfo struct {
	ID, Version, Codename, Name string
}

// Defaults vem de config/defaults.json.
type Defaults struct {
	PHP struct {
		Versions   []string `json:"versions"`
		Default    string   `json:"default"`
		Extensions []string `json:"extensions"`
	} `json:"php"`
	Node struct {
		Versions []string `json:"versions"`
		Default  string   `json:"default"`
	} `json:"node"`
	Python struct {
		Versions []string `json:"versions"`
		Default  string   `json:"default"`
	} `json:"python"`
	Rust struct {
		Default    string   `json:"default"`
		Components []string `json:"components"`
	} `json:"rust"`
	Databases map[string]Database `json:"databases"`
}

// Database é a versão e a porta de um banco.
type Database struct {
	Version string `json:"version"`
	Port    int    `json:"port"`
}

// NewEnv monta o ambiente do usuário atual.
func NewEnv(ctx context.Context) (*Env, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("descobrir a pasta do usuário: %w", err)
	}
	u, err := user.Current()
	if err != nil {
		return nil, fmt.Errorf("descobrir o usuário: %w", err)
	}
	e := &Env{
		Ctx: ctx, Home: home, User: u.Username,
		OS:        readOS("/etc/os-release"),
		Answers:   map[string]string{},
		ShellPath: os.Getenv("PATH"),
		out:       io.Discard,
		run:       newRunState(),
	}
	if e.Repo, err = findRepo(e); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(e.Repo, "config", "defaults.json"))
	if err != nil {
		return nil, fmt.Errorf("ler as versões padrão: %w", err)
	}
	if err := json.Unmarshal(data, &e.Defaults); err != nil {
		return nil, fmt.Errorf("config/defaults.json inválido: %w", err)
	}
	return e, os.Setenv("PATH", e.toolPath())
}

func newRunState() *runState { return &runState{planned: map[string]bool{}} }

// With devolve uma cópia para uma nova execução, com contadores zerados.
func (e *Env) With(ctx context.Context, out io.Writer, dryRun bool) *Env {
	c := *e
	c.Ctx, c.out, c.DryRun, c.run = ctx, out, dryRun, newRunState()
	c.Answers = map[string]string{}
	for k, v := range e.Answers {
		c.Answers[k] = v
	}
	return &c
}

func findRepo(e *Env) (string, error) {
	candidates := []string{os.Getenv("WS_REPO")}
	if b, err := os.ReadFile(e.ConfigDir("repo")); err == nil {
		candidates = append(candidates, strings.TrimSpace(string(b)))
	}
	candidates = append(candidates, RepoDir)
	if wd, err := os.Getwd(); err == nil {
		for d := wd; ; d = filepath.Dir(d) {
			candidates = append(candidates, d)
			if d == filepath.Dir(d) {
				break
			}
		}
	}
	for _, c := range candidates {
		if c != "" && Exists(filepath.Join(c, "config", "defaults.json")) {
			return c, nil
		}
	}
	return "", errors.New("não encontrei a pasta do personal-workspace; rode ./install.sh nela ou defina WS_REPO")
}

func readOS(path string) OSInfo {
	b, _ := os.ReadFile(path)
	kv := map[string]string{}
	for _, l := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			kv[k] = strings.Trim(v, `"`)
		}
	}
	return OSInfo{ID: kv["ID"], Version: kv["VERSION_ID"], Codename: kv["VERSION_CODENAME"], Name: kv["PRETTY_NAME"]}
}

// Pastas do ws, no padrão XDG.
func (e *Env) ConfigDir(p ...string) string { return e.sub(".config/ws", p) }
func (e *Env) StateDir(p ...string) string  { return e.sub(".local/state/ws", p) }
func (e *Env) DataDir(p ...string) string   { return e.sub(".local/share/ws", p) }
func (e *Env) CacheDir(p ...string) string  { return e.sub(".cache/ws", p) }

func (e *Env) sub(base string, p []string) string {
	return filepath.Join(append([]string{e.Home, base}, p...)...)
}

// Path troca "~/" pela pasta do usuário.
func (e *Env) Path(p string) string {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		return filepath.Join(e.Home, rest)
	}
	return p
}

// Short faz o contrário de Path, para mostrar na tela.
func (e *Env) Short(p string) string {
	if rest, ok := strings.CutPrefix(p, e.Home+"/"); ok {
		return "~/" + rest
	}
	return p
}

// toolPath põe na frente as pastas que os módulos usam, para que um programa
// recém-instalado já seja encontrado nesta mesma execução.
func (e *Env) toolPath() string {
	dirs := []string{
		e.DataDir("shims"), e.DataDir("bin"), e.Path("~/.local/bin"), e.Path("~/.cargo/bin"),
		e.Path("~/.laravel/bin"), "/usr/local/go/bin", e.Path("~/go/bin"),
	}
	return strings.Join(append(dirs, e.ShellPath), ":")
}

// Log escreve uma linha de mensagem no registro.
func (e *Env) Log(format string, a ...any) {
	e.run.mu.Lock()
	defer e.run.mu.Unlock()
	fmt.Fprintf(e.out, format+"\n", a...)
}

// change registra uma alteração (feita ou simulada) e a mostra.
func (e *Env) change(format string, a ...any) {
	e.run.mu.Lock()
	e.run.changes++
	e.run.mu.Unlock()
	e.Log(format, a...)
}

// Changes diz quantas alterações foram feitas (ou seriam, em dry-run).
func (e *Env) Changes() int { e.run.mu.Lock(); defer e.run.mu.Unlock(); return e.run.changes }

// UsedSudo diz se alguma etapa usou (ou usaria) sudo.
func (e *Env) UsedSudo() bool { e.run.mu.Lock(); defer e.run.mu.Unlock(); return e.run.usedSudo }

// Close apaga os arquivos temporários da execução.
func (e *Env) Close() {
	if e.run.tmp != "" {
		os.RemoveAll(e.run.tmp)
		e.run.tmp = ""
	}
}

// Has diz se um programa existe no PATH.
func (e *Env) Has(name string) bool { _, err := exec.LookPath(name); return err == nil }

// Query executa um comando que só lê. Funciona também em dry-run.
func (e *Env) Query(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(e.Ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 2 * time.Second
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	return strings.TrimSpace(out.String()), err
}

// Run executa um comando que altera o sistema.
func (e *Env) Run(name string, args ...string) error { return e.exec(nil, name, args) }

// RunEnv é como Run, com variáveis de ambiente a mais.
func (e *Env) RunEnv(vars []string, name string, args ...string) error {
	return e.exec(vars, name, args)
}

// Sudo executa um comando como root.
func (e *Env) Sudo(args ...string) error {
	e.run.mu.Lock()
	e.run.usedSudo = true
	e.run.mu.Unlock()
	if os.Geteuid() == 0 {
		return e.exec(nil, args[0], args[1:])
	}
	if e.NoPrompt && !e.DryRun {
		args = append([]string{"-n"}, args...)
	}
	return e.exec(nil, "sudo", args)
}

// Interactive executa um comando ligado ao terminal (login, logs, assistentes).
func (e *Env) Interactive(name string, args ...string) error {
	return e.InteractiveIn("", name, args...)
}

// InteractiveIn é como Interactive, em outra pasta.
func (e *Env) InteractiveIn(dir, name string, args ...string) error {
	e.change("$ %s", quote(name, args))
	if e.DryRun {
		return nil
	}
	cmd := exec.CommandContext(e.Ctx, name, args...)
	cmd.Dir = dir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

func (e *Env) exec(vars []string, name string, args []string) error {
	e.change("$ %s", quote(name, args))
	if e.DryRun {
		return nil
	}
	if err := e.Ctx.Err(); err != nil {
		return err
	}
	cmd := exec.CommandContext(e.Ctx, name, args...)
	cmd.Env = append(os.Environ(), vars...)
	cmd.Dir = e.Home
	// Pede para encerrar em vez de matar: um apt interrompido à força deixa o
	// dpkg quebrado.
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	w := &lockedWriter{e: e}
	cmd.Stdout, cmd.Stderr = w, w
	if err := cmd.Run(); err != nil {
		if e.Ctx.Err() != nil {
			return e.Ctx.Err()
		}
		return fmt.Errorf("%s: %w", quote(name, args), err)
	}
	return nil
}

type lockedWriter struct{ e *Env }

func (w *lockedWriter) Write(p []byte) (int, error) {
	w.e.run.mu.Lock()
	defer w.e.run.mu.Unlock()
	return w.e.out.Write(p)
}

// quote monta a linha de comando como ela seria digitada.
func quote(name string, args []string) string {
	parts := []string{name}
	for _, a := range args {
		parts = append(parts, ShellQuote(a))
	}
	return strings.Join(parts, " ")
}

// ShellQuote protege um argumento para uso no shell.
func ShellQuote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_=./:@%+,~^", r)
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// once devolve true só na primeira vez que a chave aparece nesta execução.
func (e *Env) once(key string) bool {
	e.run.mu.Lock()
	defer e.run.mu.Unlock()
	if e.run.planned[key] {
		return false
	}
	e.run.planned[key] = true
	return true
}

// TempDir é uma pasta temporária, apagada por Close.
func (e *Env) TempDir() (string, error) {
	if e.run.tmp == "" {
		d, err := os.MkdirTemp("", "ws-")
		if err != nil {
			return "", err
		}
		// O usuário _apt precisa ler os .deb baixados.
		if err := os.Chmod(d, 0o755); err != nil {
			return "", err
		}
		e.run.tmp = d
	}
	return e.run.tmp, nil
}

// Exists diz se um caminho existe.
func Exists(p string) bool { _, err := os.Stat(p); return err == nil }

// LogFile abre o registro de uma execução nova.
func (e *Env) LogFile() (*os.File, error) {
	if err := os.MkdirAll(e.StateDir("logs"), 0o700); err != nil {
		return nil, err
	}
	return os.OpenFile(e.StateDir("logs", time.Now().Format("20060102-150405")+".log"),
		os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
}
