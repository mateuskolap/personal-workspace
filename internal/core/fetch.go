package core

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const cacheTTL = 6 * time.Hour

var cacheMu sync.Mutex

type cacheEntry struct {
	Value json.RawMessage `json:"value"`
	At    time.Time       `json:"at"`
}

// Get baixa uma URL pequena para a memória.
func (e *Env) Get(url string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(e.Ctx, 15*time.Second)
	defer cancel()
	res, err := httpGet(ctx, url)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	return io.ReadAll(io.LimitReader(res.Body, 32<<20))
}

func httpGet(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("%s respondeu %s", url, res.Status)
	}
	return res, nil
}

// Cached guarda por algumas horas o resultado de uma consulta à rede. Sem
// rede, devolve o último valor conhecido.
func Cached[T any](e *Env, key string, fetch func() (T, error)) (T, error) {
	var zero T
	path := e.CacheDir("latest.json")
	cacheMu.Lock()
	entry, found := readCache(path)[key]
	cacheMu.Unlock()
	var old T
	found = found && json.Unmarshal(entry.Value, &old) == nil
	if found && !e.Fresh && time.Since(entry.At) < cacheTTL {
		return old, nil
	}
	v, err := fetch()
	if err != nil {
		if found {
			return old, nil
		}
		return zero, err
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return zero, err
	}
	cacheMu.Lock()
	defer cacheMu.Unlock()
	all := readCache(path)
	all[key] = cacheEntry{Value: raw, At: time.Now()}
	if b, err := json.Marshal(all); err == nil {
		_ = atomicWrite(path, b, 0o644) // perder o cache não é um erro
	}
	return v, nil
}

func readCache(path string) map[string]cacheEntry {
	m := map[string]cacheEntry{}
	if b, err := os.ReadFile(path); err == nil {
		if json.Unmarshal(b, &m) != nil {
			return map[string]cacheEntry{}
		}
	}
	return m
}

// Release é a versão mais nova de um projeto no GitHub.
type Release struct {
	Tag    string  `json:"tag_name"`
	Assets []Asset `json:"assets"`
}

// Asset é um arquivo de uma Release.
type Asset struct {
	Name   string `json:"name"`
	URL    string `json:"browser_download_url"`
	Digest string `json:"digest"`
}

// Version é a tag sem o "v".
func (r Release) Version() string { return strings.TrimPrefix(r.Tag, "v") }

// Find procura um arquivo pelo começo e pelo fim do nome.
func (r Release) Find(prefix, suffix string) (Asset, error) {
	for _, a := range r.Assets {
		if strings.HasPrefix(a.Name, prefix) && strings.HasSuffix(a.Name, suffix) {
			return a, nil
		}
	}
	return Asset{}, fmt.Errorf("a versão %s não tem o arquivo %s*%s", r.Tag, prefix, suffix)
}

// GitHubLatest consulta a última versão publicada.
func (e *Env) GitHubLatest(repo string) (Release, error) {
	return Cached(e, "github:"+repo, func() (Release, error) {
		var r Release
		b, err := e.Get("https://api.github.com/repos/" + repo + "/releases/latest")
		if err != nil {
			return r, err
		}
		if err := json.Unmarshal(b, &r); err != nil {
			return r, err
		}
		if r.Tag == "" {
			return r, fmt.Errorf("%s não tem versões publicadas", repo)
		}
		return r, nil
	})
}

// DownloadAsset baixa um arquivo do GitHub e confere a assinatura SHA-256.
func (e *Env) DownloadAsset(a Asset) (string, error) {
	sum, ok := strings.CutPrefix(a.Digest, "sha256:")
	if !ok {
		return "", fmt.Errorf("%s não tem SHA-256 publicado", a.Name)
	}
	return e.Download(a.URL, sum)
}

// Download baixa um arquivo para a pasta temporária e devolve o caminho. Com
// sha256 vazio, só o HTTPS garante a origem.
func (e *Env) Download(url, sum string) (string, error) {
	name := filepath.Base(url)
	e.change("↓ baixar %s", url)
	if e.DryRun {
		return "/tmp/ws/" + name, nil
	}
	dir, err := e.TempDir()
	if err != nil {
		return "", err
	}
	res, err := httpGet(e.Ctx, url)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	path := filepath.Join(dir, name)
	f, err := os.Create(path)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), res.Body)
	if err = errors.Join(err, f.Close()); err != nil {
		return "", fmt.Errorf("baixar %s: %w", url, err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); sum != "" && got != sum {
		os.Remove(path)
		return "", fmt.Errorf("%s: SHA-256 não confere (esperado %s, veio %s)", name, sum, got)
	}
	return path, nil
}

// RunScript baixa um instalador oficial e o executa.
func (e *Env) RunScript(url, shell string, vars []string, args ...string) error {
	path, err := e.Download(url, "")
	if err != nil {
		return err
	}
	return e.RunEnv(vars, shell, append([]string{path}, args...)...)
}

// ExtractFile tira um único arquivo de um .tar.gz.
func ExtractFile(archive, name string) ([]byte, error) {
	f, err := os.Open(archive)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("%s não está em %s", name, filepath.Base(archive))
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag == tar.TypeReg && filepath.Base(h.Name) == name {
			return io.ReadAll(io.LimitReader(tr, 512<<20))
		}
	}
}

// InstallBinary baixa um .tar.gz do GitHub e põe o programa em ~/.local/bin.
func (e *Env) InstallBinary(a Asset, name string) error {
	return e.InstallBinaryAt(a, name, e.Path("~/.local/bin/"+name))
}

// InstallBinaryAt é como InstallBinary, em outro lugar.
func (e *Env) InstallBinaryAt(a Asset, name, dest string) error {
	path, err := e.DownloadAsset(a)
	if err != nil {
		return err
	}
	if e.DryRun {
		e.change("✎ instalar %s", e.Short(dest))
		return nil
	}
	data, err := ExtractFile(path, name)
	if err != nil {
		return err
	}
	e.change("✎ instalar %s", e.Short(dest))
	return atomicWrite(dest, data, 0o755) // binário: baixar de novo substitui o backup
}

// Arch devolve o nome da arquitetura usado pela maioria dos projetos.
func Arch() string {
	if runtime.GOARCH == "arm64" {
		return "aarch64"
	}
	return "x86_64"
}
