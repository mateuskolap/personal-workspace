package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	blockStart = "# >>> ws >>>"
	blockEnd   = "# <<< ws <<<"
)

// WriteFile grava um arquivo do usuário. Não faz nada se o conteúdo já for o
// mesmo e guarda um backup do que existia.
func (e *Env) WriteFile(path string, data []byte, mode os.FileMode) error {
	path = e.Path(path)
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real // mantém o link e atualiza o arquivo de destino
	}
	old, err := os.ReadFile(path)
	exists := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if exists && bytes.Equal(old, data) {
		return nil
	}
	if e.DryRun && !e.once("file:"+path) {
		return nil // já aparece no resumo
	}
	verb := "criar"
	if exists {
		verb = "alterar"
	}
	e.change("✎ %s %s", verb, e.Short(path))
	if e.DryRun {
		return nil
	}
	if err := e.backupPath(path); err != nil {
		return fmt.Errorf("backup de %s: %w", e.Short(path), err)
	}
	if exists {
		if st, err := os.Stat(path); err == nil {
			mode = st.Mode().Perm()
		}
	}
	return atomicWrite(path, data, mode)
}

func atomicWrite(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".ws-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := errors.Join(f.Chmod(mode), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// WriteBlock mantém um trecho do ws dentro de um arquivo que é do usuário,
// como o ~/.bashrc, sem mexer no resto.
func (e *Env) WriteBlock(path, content string) error {
	old, err := os.ReadFile(e.Path(path))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return e.WriteFile(path, []byte(setBlock(string(old), content)), 0o644)
}

// RemoveBlock tira do arquivo o trecho do ws.
func (e *Env) RemoveBlock(path string) error {
	old, err := os.ReadFile(e.Path(path))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return e.WriteFile(path, []byte(setBlock(string(old), "")), 0o644)
}

// WriteSystemBlock é como WriteBlock, em um arquivo do sistema que todos podem
// ler, como o /etc/hosts. Conteúdo vazio tira o trecho.
func (e *Env) WriteSystemBlock(path, content string) error {
	old, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	data := setBlock(string(old), content)
	if data == string(old) || (e.DryRun && !e.once("file:"+path)) {
		return nil
	}
	tmp := "/tmp/ws/" + filepath.Base(path)
	if !e.DryRun {
		dir, err := e.TempDir()
		if err != nil {
			return err
		}
		tmp = filepath.Join(dir, filepath.Base(path))
		if err := os.WriteFile(tmp, []byte(data), 0o644); err != nil {
			return err
		}
	}
	e.Log("✎ trecho do ws em %s:\n%s", path, strings.TrimRight(content, "\n"))
	return e.Sudo("cp", tmp, path) // copia por cima: mantém dono e permissões
}

func setBlock(text, content string) string {
	block := ""
	if content != "" {
		block = blockStart + "\n" + strings.TrimRight(content, "\n") + "\n" + blockEnd + "\n"
	}
	i := strings.Index(text, blockStart)
	if i >= 0 {
		if j := strings.Index(text[i:], blockEnd); j >= 0 {
			rest := strings.TrimPrefix(text[i+j+len(blockEnd):], "\n")
			if block == "" {
				return strings.TrimSuffix(text[:i], "\n") + rest
			}
			return text[:i] + block + rest
		}
	}
	if block == "" {
		return text
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	if text != "" {
		text += "\n"
	}
	return text + block
}

// Symlink cria ou troca um link simbólico.
func (e *Env) Symlink(target, link string) error {
	link = e.Path(link)
	if cur, err := os.Readlink(link); err == nil && cur == target {
		return nil
	}
	e.change("✎ ligar %s → %s", e.Short(link), e.Short(target))
	if e.DryRun {
		return nil
	}
	if err := e.backupPath(link); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		return err
	}
	if err := os.Remove(link); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.Symlink(target, link)
}

// RemoveFile apaga um arquivo ou link, com backup.
func (e *Env) RemoveFile(path string) error {
	path = e.Path(path)
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	e.change("✗ apagar %s", e.Short(path))
	if e.DryRun {
		return nil
	}
	if err := e.backupPath(path); err != nil {
		return err
	}
	return os.Remove(path)
}

// RemoveDir apaga uma pasta inteira, sem backup. Só aceita pastas dentro da
// pasta do usuário.
func (e *Env) RemoveDir(path string) error {
	path = filepath.Clean(e.Path(path))
	rel, err := filepath.Rel(e.Home, path)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return fmt.Errorf("recusei apagar %s: fica fora da sua pasta", path)
	}
	if !Exists(path) {
		return nil
	}
	e.change("✗ apagar a pasta %s", e.Short(path))
	if e.DryRun {
		return nil
	}
	return os.RemoveAll(path)
}

// ---- backups ----

type backupEntry struct {
	Path    string      `json:"path"`
	Existed bool        `json:"existed"`
	Stored  string      `json:"stored,omitempty"`
	Link    string      `json:"link,omitempty"`
	Mode    fs.FileMode `json:"mode,omitempty"`
}

type backupSession struct {
	dir     string
	entries []backupEntry
}

// Backup é um conjunto de arquivos guardados antes de uma execução.
type Backup struct {
	ID    string
	Files []string
}

func (e *Env) backupPath(path string) error {
	e.run.mu.Lock()
	defer e.run.mu.Unlock()
	if e.run.backup == nil {
		root := e.StateDir("backups")
		if err := os.MkdirAll(root, 0o700); err != nil {
			return err
		}
		dir := filepath.Join(root, time.Now().Format("20060102-150405"))
		for i := 2; ; i++ {
			err := os.Mkdir(dir, 0o700)
			if err == nil {
				break
			}
			if !errors.Is(err, fs.ErrExist) {
				return err
			}
			dir = filepath.Join(root, fmt.Sprintf("%s-%d", time.Now().Format("20060102-150405"), i))
		}
		e.run.backup = &backupSession{dir: dir}
	}
	s := e.run.backup
	for _, en := range s.entries {
		if en.Path == path {
			return nil // o primeiro estado é o que vale
		}
	}
	en := backupEntry{Path: path}
	st, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return err
	case st.Mode()&fs.ModeSymlink != 0:
		en.Existed = true
		if en.Link, err = os.Readlink(path); err != nil {
			return err
		}
	default:
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		en.Existed, en.Mode = true, st.Mode().Perm()
		en.Stored = fmt.Sprintf("%03d-%s", len(s.entries), filepath.Base(path))
		if err := os.WriteFile(filepath.Join(s.dir, en.Stored), data, 0o600); err != nil {
			return err
		}
	}
	s.entries = append(s.entries, en)
	b, err := json.MarshalIndent(s.entries, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(s.dir, "manifest.json"), b, 0o600)
}

func (e *Env) readBackup(id string) ([]backupEntry, error) {
	if id == "" || id != filepath.Base(id) {
		return nil, fmt.Errorf("backup inválido: %q", id)
	}
	b, err := os.ReadFile(e.StateDir("backups", id, "manifest.json"))
	if err != nil {
		return nil, fmt.Errorf("backup %s não encontrado", id)
	}
	var entries []backupEntry
	return entries, json.Unmarshal(b, &entries)
}

// Backups lista os backups, do mais novo para o mais antigo.
func (e *Env) Backups() []Backup {
	dirs, _ := os.ReadDir(e.StateDir("backups"))
	var out []Backup
	for _, d := range dirs {
		entries, err := e.readBackup(d.Name())
		if err != nil {
			continue
		}
		b := Backup{ID: d.Name()}
		for _, en := range entries {
			b.Files = append(b.Files, e.Short(en.Path))
		}
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out
}

// Restore devolve os arquivos ao estado de um backup. O estado atual também é
// guardado antes, então dá para desfazer.
func (e *Env) Restore(id string) error {
	entries, err := e.readBackup(id)
	if err != nil {
		return err
	}
	for _, en := range entries {
		switch {
		case !en.Existed:
			err = e.RemoveFile(en.Path)
		case en.Link != "":
			err = e.Symlink(en.Link, en.Path)
		default:
			var data []byte
			if data, err = os.ReadFile(e.StateDir("backups", id, en.Stored)); err == nil {
				err = e.WriteFile(en.Path, data, en.Mode)
			}
		}
		if err != nil {
			return fmt.Errorf("restaurar %s: %w", e.Short(en.Path), err)
		}
	}
	return nil
}
