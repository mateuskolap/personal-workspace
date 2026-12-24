package modules

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mateuskolap/personal-workspace/internal/core"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSiteHost(t *testing.T) {
	for in, want := range map[string]string{
		"loja": "loja.test", "Loja.Test": "loja.test", "https://loja.test/": "loja.test",
		"api.loja.test": "api.loja.test", "loja.localhost": "loja.localhost",
		// Nunca um endereço de verdade, nem algo que quebre o /etc/hosts.
		"google.com": "", "test": "test.test", ".test": "", "a b": "", "loja.test\n1.1.1.1 x.test": "", "-a.test": "", "a..test": "", "": "",
	} {
		if got, err := siteHost(in); got != want || (err != nil) != (want == "") {
			t.Errorf("%q: %q %v, queria %q", in, got, err, want)
		}
	}
	if s := siteSlug("/x/Gestor-de-Polos UniCV_"); s != "gestor-de-polos-unicv" {
		t.Errorf("slug: %s", s)
	}
}

func TestSiteDetect(t *testing.T) {
	d := t.TempDir()
	write(t, d+"/laravel/public/index.php", "")
	write(t, d+"/laravel/package.json", `{"scripts":{"dev":"vite"}}`)
	write(t, d+"/simples/index.php", "")
	write(t, d+"/painel/package.json", `{"scripts":{"dev":"vite --open"}}`)
	write(t, d+"/varios/package.json", `{"scripts":{"dev":"vite && outra"}}`)
	write(t, d+"/nada/README", "")
	for name, want := range map[string]site{
		"laravel": {Root: "public", PHP: "?"}, "simples": {PHP: "?"}, "painel": {Dev: true}, "varios": {Dev: true}, "nada": {},
	} {
		want.Dir = filepath.Join(d, name)
		if got, err := siteDetect(want.Dir); err != nil || got != want {
			t.Errorf("%s: %+v %v", name, got, err)
		}
	}
	if _, err := siteDetect(d + "/ausente"); err == nil {
		t.Error("aceitou uma pasta que não existe")
	}
	if a, known := devArgs(d+"/painel", 5301); !known || strings.Join(a, " ") != "--port 5301 --strictPort" {
		t.Errorf("vite: %v %v", a, known)
	}
	if _, known := devArgs(d+"/varios", 5301); known {
		t.Error("não dá para passar a porta a um comando composto")
	}
}

func TestSiteArgs(t *testing.T) {
	e := &core.Env{Home: "/h"}
	o, err := siteArgs(e, []string{"~/a b", "--name=x", "--php", "8.3", "--no-dev", "--port", "81"})
	if err != nil || o.dir != "/h/a b" || o.name != "x" || o.php != "8.3" || o.port != 81 || o.dev == nil || *o.dev {
		t.Errorf("%+v %v", o, err)
	}
	for _, bad := range [][]string{{"--php"}, {"--port", "x"}, {"--nada"}, {"/a", "/b"}, {"--port=99999"}} {
		if _, err := siteArgs(e, bad); err == nil {
			t.Errorf("aceitou %v", bad)
		}
	}
}

func testSites(t *testing.T) (*core.Env, siteConfig) {
	d := t.TempDir()
	write(t, d+"/a b/public/index.php", "")
	write(t, d+"/a b/package.json", `{"scripts":{"dev":"vite"}}`)
	write(t, d+"/painel/package.json", `{"scripts":{"dev":"vite"}}`)
	e := (&core.Env{Home: d}).With(context.Background(), io.Discard, false)
	return e, siteConfig{Sites: []site{
		{Host: "loja.test", Dir: d + "/a b", Root: "public", PHP: "8.3", Dev: true},
		{Host: "painel.test", Dir: d + "/painel", Port: 5300, Dev: true},
		{Host: "api.localhost", Dir: d + "/painel", Port: 8000},
		{Host: "parado.test", Dir: d + "/a b", Root: "public", PHP: "8.1", Off: true},
	}}
}

func TestCaddyfile(t *testing.T) {
	e, c := testSites(t)
	got := caddyfile(e, c)
	for _, want := range []string{
		"default_bind 127.0.0.1", "loja.test {", `/a b/public"`, "/ws-php-8.3/fpm.sock", "respond @oculto 404",
		"reverse_proxy localhost:5300 {\n\t\theader_up Host", "reverse_proxy localhost:8000\n}",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("falta %q em:\n%s", want, got)
		}
	}
	if strings.Contains(got, "parado.test") {
		t.Error("um site desligado continua no ar")
	}
	// Com o Caddy instalado, ele mesmo confere.
	bin := os.Getenv("WS_TEST_CADDY")
	if bin == "" {
		bin, _ = exec.LookPath("caddy")
	}
	if bin == "" {
		return
	}
	file := filepath.Join(e.Home, "Caddyfile")
	write(t, file, got)
	if out, err := exec.Command(bin, "validate", "--config", file, "--adapter", "caddyfile").CombinedOutput(); err != nil {
		t.Errorf("o Caddy recusou: %s", out)
	}
	fmtOut, _ := exec.Command(bin, "fmt", file).Output()
	if string(fmtOut) != got {
		t.Error("fora do formato do caddy fmt")
	}
}

func TestDevService(t *testing.T) {
	_, c := testSites(t)
	php, node := devService(c.Sites[0]), devService(c.Sites[1])
	if !strings.Contains(php, "Environment=WS_PHP=8.3\n") || !strings.Contains(php, "dev.sh\n") || !strings.Contains(php, "/a b\n") {
		t.Errorf("php:\n%s", php)
	}
	if !strings.Contains(node, "dev.sh --port 5300 --strictPort\n") || !strings.Contains(node, "Environment=PORT=5300\n") {
		t.Errorf("node:\n%s", node)
	}
	if s := devService(site{Dir: "/a/50%h"}); !strings.Contains(s, "WorkingDirectory=/a/50%%h\n") {
		t.Errorf("o %% precisa de escape:\n%s", s)
	}
}

func TestSitesConfig(t *testing.T) {
	e, c := testSites(t)
	if err := sitesSave(e, c); err != nil {
		t.Fatal(err)
	}
	got, err := sitesLoad(e)
	if err != nil || len(got.Sites) != 4 || got.Sites[0].Host != "api.localhost" {
		t.Fatalf("%+v %v", got, err)
	}
	if i, err := siteFind(got, "loja"); err != nil || got.Sites[i].Host != "loja.test" {
		t.Errorf("%d %v", i, err)
	}
	if s := sitesUsing(e, "8.3"); len(s) != 1 || s[0] != "loja.test" {
		t.Errorf("sites no 8.3: %v", s)
	}
	if u := (siteConfig{HTTPS: 8443}).url(site{Host: "a.test"}); u != "https://a.test:8443" {
		t.Error(u)
	}
	// Um arquivo estragado nunca pode ser tratado como vazio e regravado.
	write(t, e.ConfigDir("sites.json"), "{")
	if _, err := sitesLoad(e); err == nil {
		t.Error("aceitou um sites.json inválido")
	}
}
