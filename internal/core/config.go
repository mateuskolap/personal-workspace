package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const homeMark = "{{HOME}}"

// ConfigFile é uma configuração guardada no repositório e usada na máquina.
type ConfigFile struct {
	Name  string // como aparece na tela
	Repo  string // caminho dentro do repositório
	Local string // caminho na máquina

	// Canon tira o que é só desta máquina, antes de comparar ou salvar.
	Canon func(data []byte) ([]byte, error)
	// Merge devolve ao arquivo o que Canon tirou, antes de aplicar.
	Merge func(repo, local []byte) ([]byte, error)
	// Read e Apply substituem a leitura e a escrita de um arquivo comum.
	Read  func(e *Env) ([]byte, error)
	Apply func(e *Env, data []byte) error
}

// DiffState compara a máquina com o repositório.
type DiffState int

const (
	Same         DiffState = iota
	LocalChanged           // mudou nesta máquina
	RepoChanged            // mudou no repositório
	BothChanged            // mudou nos dois, ou nunca foi aplicado aqui
	LocalMissing           // só existe no repositório
	RepoMissing            // só existe nesta máquina
	Absent                 // não existe em nenhum dos dois
)

func (s DiffState) String() string {
	return [...]string{"igual", "mudou nesta máquina", "mudou no repositório",
		"diferente nos dois lados", "falta nesta máquina", "ainda não está no repositório", "ausente"}[s]
}

// Diff é a comparação de um ConfigFile.
type Diff struct {
	File        ConfigFile
	State       DiffState
	Repo, Local []byte
}

// RepoPath é o caminho completo no repositório.
func (c ConfigFile) RepoPath(e *Env) string { return filepath.Join(e.Repo, c.Repo) }

func (c ConfigFile) readLocal(e *Env) ([]byte, error) {
	if c.Read != nil {
		return c.Read(e)
	}
	data, err := os.ReadFile(e.Path(c.Local))
	if err != nil {
		return nil, err
	}
	if c.Canon != nil {
		if data, err = c.Canon(data); err != nil {
			return nil, fmt.Errorf("%s: %w", c.Local, err)
		}
	}
	return bytes.ReplaceAll(data, []byte(e.Home), []byte(homeMark)), nil
}

// Diff compara o arquivo nos dois lados. O último conteúdo aplicado ou salvo
// diz qual dos lados mudou.
func (c ConfigFile) Diff(e *Env) (Diff, error) {
	d := Diff{File: c}
	var errRepo, errLocal error
	d.Repo, errRepo = os.ReadFile(c.RepoPath(e))
	d.Local, errLocal = c.readLocal(e)
	noRepo, noLocal := errors.Is(errRepo, fs.ErrNotExist), errors.Is(errLocal, fs.ErrNotExist)
	if errRepo != nil && !noRepo {
		return d, errRepo
	}
	if errLocal != nil && !noLocal {
		return d, errLocal
	}
	base := readApplied(e)[c.Repo]
	switch {
	case noRepo && noLocal:
		d.State = Absent
	case noRepo:
		d.State = RepoMissing
	case noLocal:
		d.State = LocalMissing
	case bytes.Equal(d.Repo, d.Local):
		d.State = Same
	case base == hash(d.Repo):
		d.State = LocalChanged
	case base == hash(d.Local):
		d.State = RepoChanged
	default:
		d.State = BothChanged
	}
	return d, nil
}

// ApplyConfig leva a versão do repositório para a máquina, com backup.
func (e *Env) ApplyConfig(c ConfigFile) error {
	d, err := c.Diff(e)
	if err != nil {
		return err
	}
	if d.State == Absent || d.State == RepoMissing {
		return nil
	}
	if d.State != Same {
		data := bytes.ReplaceAll(d.Repo, []byte(homeMark), []byte(e.Home))
		if c.Merge != nil {
			local, err := os.ReadFile(e.Path(c.Local))
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			if data, err = c.Merge(data, local); err != nil {
				return err
			}
		}
		if c.Apply != nil {
			err = c.Apply(e, data)
		} else {
			err = e.WriteFile(c.Local, data, 0o644)
		}
		if err != nil {
			return err
		}
	}
	return e.markApplied(c, d.Repo)
}

// ApplyConfigs aplica o que for seguro: nunca passa por cima de uma mudança
// feita nesta máquina.
func (e *Env) ApplyConfigs(files []ConfigFile) error {
	for _, c := range files {
		d, err := c.Diff(e)
		if err != nil {
			return err
		}
		if d.State == LocalChanged || d.State == BothChanged {
			e.Log("! %s está diferente nesta máquina; mantive a sua versão (veja ws sync)", c.Name)
			continue
		}
		if err := e.ApplyConfig(c); err != nil {
			return fmt.Errorf("%s: %w", c.Name, err)
		}
	}
	return nil
}

// SaveConfig leva a versão da máquina para o repositório. Recusa arquivos que
// pareçam ter segredos.
func (e *Env) SaveConfig(c ConfigFile) error {
	d, err := c.Diff(e)
	if err != nil {
		return err
	}
	if d.State == Absent || d.State == LocalMissing || d.State == Same {
		return nil
	}
	if s := FindSecrets(d.Local); len(s) > 0 {
		return fmt.Errorf("%s parece ter segredos (%s); mova-os para ~/.bashrc.local", c.Name, strings.Join(s, ", "))
	}
	e.change("✎ salvar %s em %s", c.Name, c.Repo)
	if e.DryRun {
		return nil
	}
	if err := atomicWrite(c.RepoPath(e), d.Local, 0o644); err != nil {
		return err
	}
	return e.markApplied(c, d.Local)
}

func hash(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func readApplied(e *Env) map[string]string {
	m := map[string]string{}
	if b, err := os.ReadFile(e.StateDir("applied.json")); err == nil {
		_ = json.Unmarshal(b, &m) // sem histórico, tudo vira "diferente nos dois lados"
	}
	if m == nil {
		m = map[string]string{}
	}
	return m
}

func (e *Env) markApplied(c ConfigFile, data []byte) error {
	m := readApplied(e)
	if e.DryRun || m[c.Repo] == hash(data) {
		return nil
	}
	m[c.Repo] = hash(data)
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(e.StateDir("applied.json"), b, 0o644)
}

// UnifiedDiff mostra o que muda do repositório para a máquina.
func (e *Env) UnifiedDiff(d Diff) string {
	dir, err := os.MkdirTemp("", "ws-diff-")
	if err != nil {
		return err.Error()
	}
	defer os.RemoveAll(dir)
	a, b := filepath.Join(dir, "repositorio"), filepath.Join(dir, "maquina")
	if err := errors.Join(os.WriteFile(a, d.Repo, 0o600), os.WriteFile(b, d.Local, 0o600)); err != nil {
		return err.Error()
	}
	out, _ := e.Query("diff", "-u", "--label", "repositório", "--label", "esta máquina", a, b)
	return out
}

// GitCommit grava no Git só os caminhos pedidos, sem tocar no resto.
func (e *Env) GitCommit(message string, paths []string) error {
	if len(paths) == 0 {
		return errors.New("nada para gravar")
	}
	if err := e.Run("git", append([]string{"-C", e.Repo, "add", "--"}, paths...)...); err != nil {
		return err
	}
	return e.Run("git", append([]string{"-C", e.Repo, "commit", "-m", message, "--"}, paths...)...)
}

// GitPending lista arquivos de config/ alterados e ainda sem commit.
func (e *Env) GitPending() []string {
	out, err := e.Query("git", "-C", e.Repo, "-c", "core.quotePath=false", "ls-files",
		"--modified", "--others", "--deleted", "--exclude-standard", "--", "config")
	if err != nil || out == "" {
		return nil
	}
	seen := map[string]bool{}
	var files []string
	for _, l := range strings.Split(out, "\n") {
		if l != "" && !seen[l] {
			seen[l] = true
			files = append(files, l)
		}
	}
	return files
}

// GitDiff mostra as mudanças de config/ que entrariam no commit.
func (e *Env) GitDiff(paths []string) string {
	out, _ := e.Query("git", append([]string{"-C", e.Repo, "diff", "HEAD", "--"}, paths...)...)
	return out
}
