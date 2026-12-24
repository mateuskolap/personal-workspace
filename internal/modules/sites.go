package modules

import (
	"crypto/tls"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mateuskolap/personal-workspace/internal/core"
)

// O Caddy recebe as visitas em https://projeto.test e as entrega ao PHP-FPM da
// versão do site ou à porta de um servidor de desenvolvimento. Tudo roda como
// serviço do próprio usuário e só aceita conexões desta máquina.

//go:embed assets/dev.sh
var devSh []byte

const (
	caddyUnit = "ws-caddy.service"
	caNick    = "ws-local"
	caSystem  = "/usr/local/share/ca-certificates/ws-local.crt"
	otherDir  = "?" // opção "outra pasta" da lista
)

var siteHostRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+(test|localhost)$`)

type site struct {
	Host string `json:"host"`
	Dir  string `json:"dir"`
	Root string `json:"root,omitempty"` // pasta pública, dentro de Dir
	PHP  string `json:"php,omitempty"`
	Port int    `json:"port,omitempty"` // sem PHP: para onde as visitas vão
	Dev  bool   `json:"dev,omitempty"`  // roda o npm run dev junto
	Off  bool   `json:"off,omitempty"`
}

type siteConfig struct {
	HTTP  int    `json:"http,omitempty"`
	HTTPS int    `json:"https,omitempty"`
	Sites []site `json:"sites"`
}

func (c siteConfig) ports() (int, int) {
	h, s := c.HTTP, c.HTTPS
	if h == 0 {
		h = 80
	}
	if s == 0 {
		s = 443
	}
	return h, s
}

func (c siteConfig) url(s site) string {
	if _, p := c.ports(); p != 443 {
		return fmt.Sprintf("https://%s:%d", s.Host, p)
	}
	return "https://" + s.Host
}

func sitesLoad(e *core.Env) (siteConfig, error) {
	var c siteConfig
	b, err := os.ReadFile(e.ConfigDir("sites.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("%s inválido: %w", e.Short(e.ConfigDir("sites.json")), err)
	}
	return c, nil
}

func sitesSave(e *core.Env, c siteConfig) error {
	sort.Slice(c.Sites, func(i, j int) bool { return c.Sites[i].Host < c.Sites[j].Host })
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return e.WriteFile(e.ConfigDir("sites.json"), append(b, '\n'), 0o644)
}

// siteHost completa "projeto" para "projeto.test". Só aceita finais reservados
// para testes, para nunca passar por cima de um site de verdade.
func siteHost(name string) (string, error) {
	h := strings.ToLower(strings.TrimSpace(name))
	h = strings.TrimSuffix(strings.TrimPrefix(h, "https://"), "/")
	if !strings.Contains(h, ".") {
		h += ".test"
	}
	if len(h) > 200 || !siteHostRe.MatchString(h) {
		return "", fmt.Errorf("endereço inválido: %q (use algo como projeto.test ou projeto.localhost)", name)
	}
	return h, nil
}

var notSlugRe = regexp.MustCompile(`[^a-z0-9]+`)

func siteSlug(dir string) string {
	return strings.Trim(notSlugRe.ReplaceAllString(strings.ToLower(filepath.Base(dir)), "-"), "-")
}

// siteFind procura um site pelo endereço ou, sem ele, pela pasta atual.
func siteFind(c siteConfig, name string) (int, error) {
	if name == "" {
		wd, _ := os.Getwd()
		for i, s := range c.Sites {
			if wd == s.Dir || strings.HasPrefix(wd, s.Dir+"/") {
				return i, nil
			}
		}
		return -1, errors.New("esta pasta não é um site; informe o endereço, por exemplo: projeto.test")
	}
	h, err := siteHost(name)
	if err != nil {
		return -1, err
	}
	for i, s := range c.Sites {
		if s.Host == h {
			return i, nil
		}
	}
	return -1, fmt.Errorf("não há um site %s (veja ws sites)", h)
}

// ---- descobrir o tipo do projeto ----

func devScript(dir string) string {
	var p struct {
		Scripts map[string]string `json:"scripts"`
	}
	b, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil || json.Unmarshal(b, &p) != nil {
		return ""
	}
	return p.Scripts["dev"]
}

// devArgs fixa a porta dos servidores conhecidos. Os outros recebem só a
// variável PORT e não são "conhecidos".
func devArgs(dir string, port int) (args []string, known bool) {
	f := strings.Fields(devScript(dir))
	if len(f) == 0 || strings.ContainsAny(strings.Join(f, " "), "&|;") {
		return nil, false
	}
	switch f[0] {
	case "vite":
		return []string{"--port", strconv.Itoa(port), "--strictPort"}, true
	case "astro", "next", "nuxt", "nuxi":
		return []string{"--port", strconv.Itoa(port)}, true
	}
	return nil, false
}

// siteDetect diz como servir uma pasta. Sem PHP, o site é o próprio npm run dev.
func siteDetect(dir string) (site, error) {
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return site{}, fmt.Errorf("a pasta %s não existe", dir)
	}
	if strings.ContainsAny(dir, "\"\\{}\n") {
		return site{}, fmt.Errorf("a pasta %s tem caracteres que o Caddy não aceita", dir)
	}
	s := site{Dir: dir}
	switch {
	case core.Exists(filepath.Join(dir, "public", "index.php")):
		s.Root, s.PHP = "public", "?"
	case core.Exists(filepath.Join(dir, "index.php")):
		s.PHP = "?"
	case devScript(dir) != "":
		s.Dev = true
	}
	return s, nil
}

// sitePHPVersion é a versão que o projeto pede no .php-version ou a ativa.
func sitePHPVersion(e *core.Env, dir string) string {
	if v := readTrim(filepath.Join(dir, ".php-version")); v != "" {
		p := strings.Split(strings.TrimPrefix(v, "php-"), ".")
		if len(p) >= 2 {
			return p[0] + "." + p[1]
		}
	}
	return phpActive(e)
}

// siteProjects procura em ~/Dev pastas que ainda não são sites.
func siteProjects(e *core.Env, c siteConfig) []string {
	used := map[string]bool{}
	for _, s := range c.Sites {
		used[s.Dir] = true
	}
	var out []string
	for _, p := range []string{"*", "*/*"} {
		dirs, _ := filepath.Glob(filepath.Join(e.Path("~/Dev"), p))
		for _, d := range dirs {
			base := filepath.Base(d)
			if used[d] || base == "vendor" || base == "node_modules" || strings.HasPrefix(base, ".") {
				continue
			}
			if s, err := siteDetect(d); err == nil && (s.PHP != "" || s.Dev) {
				out = append(out, d)
			}
		}
	}
	sort.Strings(out)
	return out
}

// siteOptions são os argumentos de "ws sites add".
type siteOptions struct {
	dir, name, php string
	port           int
	dev            *bool
}

func siteArgs(e *core.Env, args []string) (siteOptions, error) {
	var o siteOptions
	yes, no := true, false
	for i := 0; i < len(args); i++ {
		key, val, inline := strings.Cut(args[i], "=")
		switch key {
		case "--dev":
			o.dev = &yes
			continue
		case "--no-dev":
			o.dev = &no
			continue
		case "--name", "--php", "--port":
			if !inline {
				if i++; i >= len(args) {
					return o, fmt.Errorf("falta o valor de %s", key)
				}
				val = args[i]
			}
		default:
			if strings.HasPrefix(key, "-") || o.dir != "" {
				return o, fmt.Errorf("argumento desconhecido: %s", args[i])
			}
			o.dir = args[i]
			continue
		}
		switch key {
		case "--name":
			o.name = val
		case "--php":
			o.php = val
		case "--port":
			p, err := strconv.Atoi(val)
			if err != nil || p < 1 || p > 65535 {
				return o, fmt.Errorf("porta inválida: %q", val)
			}
			o.port = p
		}
	}
	if o.dir == otherDir {
		return o, nil
	}
	return o, o.setDir(e, o.dir)
}

func (o *siteOptions) setDir(e *core.Env, dir string) error {
	abs, err := filepath.Abs(e.Path(dir)) // vazio: a pasta atual
	o.dir = abs
	return err
}

func siteFields(e *core.Env, args []string) []Field {
	o, err := siteArgs(e, args)
	if err != nil {
		return nil // Run explica o erro
	}
	var f []Field
	name, version, php, dev := "", "", true, true
	if o.dir == otherDir {
		f = append(f, Field{Key: "sites.dir", Label: "Pasta do projeto", Default: "~/Dev/"})
	} else {
		s, err := siteDetect(o.dir)
		if err != nil {
			return nil
		}
		name, version = siteSlug(o.dir)+".test", sitePHPVersion(e, o.dir)
		php = s.PHP != "" && o.port == 0
		dev = devScript(o.dir) != "" && !s.Dev
	}
	if o.name == "" {
		f = append(f, Field{Key: "sites.name", Label: "Endereço (vazio usa o nome da pasta)", Default: name})
	}
	if php && o.php == "" {
		f = append(f, Field{Key: "sites.php", Label: "Versão do PHP (vazio usa a ativa)", Default: version})
	}
	if dev && o.dev == nil {
		f = append(f, Field{Key: "sites.dev", Label: "Rodar o npm run dev junto? (s/n)", Default: "s"})
	}
	return f
}

func siteAdd(e *core.Env, args []string) error {
	if !core.Exists(caddyPath(e)) {
		return errors.New("instale primeiro: ws sites install")
	}
	c, err := sitesLoad(e)
	if err != nil {
		return err
	}
	o, err := siteArgs(e, args)
	if err != nil {
		return err
	}
	if o.dir == otherDir {
		if e.Answers["sites.dir"] == "" {
			return errors.New("informe a pasta do projeto")
		}
		if err := o.setDir(e, e.Answers["sites.dir"]); err != nil {
			return err
		}
	}
	s, err := siteDetect(o.dir)
	if err != nil {
		return err
	}
	pick := func(vals ...string) string {
		for _, v := range vals {
			if v != "" {
				return v
			}
		}
		return ""
	}
	if s.Host, err = siteHost(pick(o.name, e.Answers["sites.name"], siteSlug(o.dir))); err != nil {
		return err
	}
	for i, x := range c.Sites {
		if x.Host == s.Host && x.Dir != s.Dir {
			return fmt.Errorf("%s já é o endereço de %s; escolha outro com --name", x.Host, e.Short(x.Dir))
		}
		if x.Host == s.Host { // adicionar de novo troca as opções
			c.Sites = append(c.Sites[:i:i], c.Sites[i+1:]...)
			break
		}
	}
	switch {
	case o.dev != nil:
		s.Dev = *o.dev
	case s.PHP != "" && devScript(s.Dir) != "":
		s.Dev = strings.HasPrefix(strings.ToLower(e.Answers["sites.dev"]), "s")
	}
	if s.Dev && devScript(s.Dir) == "" {
		return fmt.Errorf(`o package.json de %s não tem o script "dev"`, e.Short(s.Dir))
	}
	switch _, known := devArgs(s.Dir, 0); {
	case o.port != 0:
		s.Port, s.PHP, s.Root = o.port, "", ""
	case s.PHP != "":
		s.PHP = pick(o.php, e.Answers["sites.php"], sitePHPVersion(e, s.Dir))
	case !s.Dev && o.dev == nil:
		return fmt.Errorf("não sei servir %s: não achei index.php nem npm run dev; se ele já responde em uma porta, use --port", e.Short(s.Dir))
	case !known || !s.Dev:
		return errors.New("diga em que porta o projeto responde, por exemplo: --port 3000")
	default:
		s.Port = siteFreePort(c)
	}
	c.Sites = append(c.Sites, s)
	if err := sitesApply(e, c); err != nil {
		return err
	}
	e.Log("✓ %s", c.url(s))
	if u := envValue(filepath.Join(s.Dir, ".env"), "APP_URL"); u != "" && u != c.url(s) {
		e.Log("! O APP_URL do .env é %s; troque para %s se os links saírem errados.", u, c.url(s))
	}
	return nil
}

func envValue(path, key string) string {
	b, _ := os.ReadFile(path)
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), key+"="); ok {
			return strings.Trim(v, `"' `)
		}
	}
	return ""
}

func siteFreePort(c siteConfig) int {
	used := map[int]bool{}
	for _, s := range c.Sites {
		used[s.Port] = true
	}
	p := 5300
	for used[p] || portAnswers(p) {
		p++
	}
	return p
}

// portAnswers funciona também com portas abaixo de 1024, que um usuário comum
// não consegue abrir para testar.
func portAnswers(port int) bool {
	conn, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), 500*time.Millisecond)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// ---- arquivos gerados ----

func caddyPath(e *core.Env) string { return e.DataDir("bin", "caddy") }
func caddyRoot(e *core.Env) string {
	return e.DataDir("caddy", "pki", "authorities", "local", "root.crt")
}
func unitPath(e *core.Env, unit string) string { return e.Path("~/.config/systemd/user/" + unit) }
func fpmUnit(version string) string            { return "ws-php@" + version + ".service" }
func fpmConf(e *core.Env, version string) string {
	return e.ConfigDir("php-fpm", version+".conf")
}
func devUnit(s site) string { return "ws-dev-" + s.Host + ".service" }

func runtimeDir(name string) string { return fmt.Sprintf("/run/user/%d/%s", os.Getuid(), name) }
func fpmSocket(version string) string {
	return runtimeDir("ws-php-" + version + "/fpm.sock")
}

func caddyfile(e *core.Env, c siteConfig) string {
	var b strings.Builder
	p := func(f string, a ...any) { fmt.Fprintf(&b, f+"\n", a...) }
	h, s := c.ports()
	p("# Gerado pelo ws a partir de sites.json. Ele reescreve este arquivo.")
	p("{\n\tadmin unix/%s\n\tstorage file_system \"%s\"", runtimeDir("ws-caddy/admin.sock"), e.DataDir("caddy"))
	p("\thttp_port %d\n\thttps_port %d", h, s)
	p("\tdefault_bind 127.0.0.1\n\tlocal_certs\n\tskip_install_trust")
	p("\tpki {\n\t\tca local {\n\t\t\tname \"ws (%s)\"\n\t\t}\n\t}", caNick)
	p("\tservers {\n\t\tprotocols h1 h2\n\t}\n}")
	for _, x := range c.Sites {
		if x.Off {
			continue
		}
		p("\n%s {", x.Host)
		if x.PHP == "" {
			if _, known := devArgs(x.Dir, x.Port); known && x.Dev {
				// Vite e parecidos recusam endereços que não conhecem.
				p("\treverse_proxy localhost:%d {\n\t\theader_up Host {upstream_hostport}\n\t}\n}", x.Port)
			} else {
				p("\treverse_proxy localhost:%d\n}", x.Port)
			}
			continue
		}
		p("\troot * \"%s\"", filepath.Join(x.Dir, x.Root))
		p("\tencode zstd gzip")
		p("\t@oculto {\n\t\tpath */.*\n\t\tnot path /.well-known/*\n\t}\n\trespond @oculto 404")
		p("\tphp_fastcgi unix/%s", fpmSocket(x.PHP))
		p("\tfile_server\n}")
	}
	return b.String()
}

const caddyService = `# Gerado pelo ws.
[Unit]
Description=ws: sites locais com HTTPS (Caddy)

[Service]
Type=notify
RuntimeDirectory=ws-caddy
ExecStart=%h/.local/share/ws/bin/caddy run --config %h/.config/ws/Caddyfile --adapter caddyfile
ExecReload=%h/.local/share/ws/bin/caddy reload --config %h/.config/ws/Caddyfile --adapter caddyfile --force
Restart=on-failure
RestartSec=2
TimeoutStopSec=5

[Install]
WantedBy=default.target
`

const fpmService = `# Gerado pelo ws.
[Unit]
Description=ws: PHP-FPM %i

[Service]
Type=notify
RuntimeDirectory=ws-php-%i
Environment=WS_PHP=%i
ExecStart=/usr/sbin/php-fpm%i --nodaemonize --fpm-config %h/.config/ws/php-fpm/%i.conf
ExecReload=/bin/kill -USR2 $MAINPID
Restart=on-failure
RestartSec=2

[Install]
WantedBy=default.target
`

func fpmPool(version string) string {
	return `; Gerado pelo ws. Ele reescreve este arquivo.
[global]
error_log = syslog
syslog.ident = ws-php` + version + `

[ws]
listen = ` + fpmSocket(version) + `
listen.mode = 0600
pm = ondemand
pm.max_children = 20
pm.process_idle_timeout = 60s
clear_env = no
catch_workers_output = yes
php_value[memory_limit] = 512M
php_value[max_execution_time] = 60
php_value[upload_max_filesize] = 100M
php_value[post_max_size] = 100M
php_value[error_reporting] = 32767
php_value[display_errors] = 1
`
}

func devService(s site) string {
	esc := func(v string) string { return strings.ReplaceAll(v, "%", "%%") }
	env, args := "", ""
	if s.PHP != "" {
		env = "Environment=WS_PHP=" + s.PHP + "\n"
	}
	if s.Port != 0 {
		env += "Environment=PORT=" + strconv.Itoa(s.Port) + "\n"
		if a, known := devArgs(s.Dir, s.Port); known {
			args = " " + strings.Join(a, " ")
		}
	}
	return `# Gerado pelo ws.
[Unit]
Description=ws: npm run dev de ` + s.Host + `
StartLimitIntervalSec=60
StartLimitBurst=4

[Service]
WorkingDirectory=` + esc(s.Dir) + "\n" + env + `ExecStart=/bin/bash %h/.local/share/ws/dev.sh` + args + `
Restart=on-failure
RestartSec=3
SuccessExitStatus=130 143
TimeoutStopSec=10

[Install]
WantedBy=default.target
`
}

// ---- aplicar ----

func userctl(e *core.Env, args ...string) error {
	return e.Run("systemctl", append([]string{"--user"}, args...)...)
}

func unitIs(e *core.Env, what, unit string) bool {
	_, err := e.Query("systemctl", "--user", "--quiet", "is-"+what, unit)
	return err == nil
}

// unitUp deixa um serviço ligado agora e nos próximos logins.
func unitUp(e *core.Env, unit string, changed bool) error {
	if !unitIs(e, "enabled", unit) {
		if err := userctl(e, "enable", unit); err != nil {
			return err
		}
	}
	if changed || !unitIs(e, "active", unit) {
		// Um serviço que falhou várias vezes só volta depois de reset-failed.
		if unitIs(e, "failed", unit) {
			if err := userctl(e, "reset-failed", unit); err != nil {
				return err
			}
		}
		return userctl(e, "restart", unit)
	}
	return nil
}

// changes diz se f alterou (ou alteraria) alguma coisa.
func changes(e *core.Env, f func() error) (bool, error) {
	before := e.Changes()
	err := f()
	return e.Changes() != before, err
}

// siteFPM instala o PHP-FPM de uma versão. O serviço do sistema roda como
// www-data, que não lê a pasta do usuário, então o ws usa o seu próprio.
func siteFPM(e *core.Env, version string) error {
	if !phpVersionRe.MatchString(version) {
		return fmt.Errorf("versão do PHP inválida: %q (use algo como 8.4)", version)
	}
	if have := phpInstalled(e); !contains(have, version) {
		return fmt.Errorf("o PHP %s não está instalado (há %s); rode: ws php install %s", version, strings.Join(have, ", "), version)
	}
	pkg := "php" + version + "-fpm"
	if e.AptInstalled(pkg) {
		return nil
	}
	if err := e.Apt(pkg); err != nil {
		return err
	}
	return e.Sudo("systemctl", "disable", "--now", pkg)
}

func sitesPortsFree(e *core.Env, c siteConfig) error {
	if unitIs(e, "active", caddyUnit) {
		return nil
	}
	h, s := c.ports()
	for _, p := range []int{h, s} {
		if !portAnswers(p) {
			continue
		}
		if core.Exists(e.Path("~/.config/yerd/yerd.toml")) && unitIs(e, "active", "yerd.service") {
			return fmt.Errorf("a porta %d está com o Yerd; troque http e https na seção [ports] de ~/.config/yerd/yerd.toml "+
				"(por exemplo, 8080 e 8443), rode systemctl --user restart yerd e tente de novo", p)
		}
		return fmt.Errorf("a porta %d já está em uso por outro programa; veja qual com: sudo ss -ltnp 'sport = :%d'", p, p)
	}
	return nil
}

// sitesApply deixa os serviços iguais à configuração e a grava.
func sitesApply(e *core.Env, c siteConfig) error {
	if err := sitesPortsFree(e, c); err != nil {
		return err
	}
	php := map[string]bool{}
	var hosts strings.Builder
	for _, s := range c.Sites {
		if !strings.HasSuffix(s.Host, ".localhost") { // estes já apontam para cá
			hosts.WriteString("127.0.0.1 " + s.Host + "\n")
		}
		if s.PHP != "" && !s.Off {
			php[s.PHP] = true
		}
	}
	var versions []string
	for v := range php {
		versions = append(versions, v)
	}
	for _, v := range sortVersions(versions) {
		if err := siteFPM(e, v); err != nil {
			return err
		}
	}
	if err := e.WriteSystemBlock("/etc/hosts", hosts.String()); err != nil {
		return err
	}
	if err := sitesSave(e, c); err != nil {
		return err
	}

	// Primeiro os arquivos, depois um único daemon-reload, depois os serviços.
	write := func(path, text string) (bool, error) {
		return changes(e, func() error { return e.WriteFile(path, []byte(text), 0o644) })
	}
	caddyNew, err := write(unitPath(e, caddyUnit), caddyService)
	if err != nil {
		return err
	}
	fpmNew, err := write(unitPath(e, "ws-php@.service"), fpmService)
	if err != nil {
		return err
	}
	unitsNew := caddyNew || fpmNew
	restart := map[string]bool{}
	for _, v := range versions {
		n, err := write(fpmConf(e, v), fpmPool(v))
		if err != nil {
			return err
		}
		restart[fpmUnit(v)] = n || fpmNew
	}
	if err := e.WriteFile(e.DataDir("dev.sh"), devSh, 0o755); err != nil {
		return err
	}
	var devs []string
	for _, s := range c.Sites {
		if !s.Dev || s.Off {
			continue
		}
		n, err := write(unitPath(e, devUnit(s)), devService(s))
		if err != nil {
			return err
		}
		devs = append(devs, devUnit(s))
		restart[devUnit(s)] = n
		unitsNew = unitsNew || n
	}
	gone, err := sitesDrop(e, versions, devs)
	if err != nil {
		return err
	}
	if unitsNew || gone {
		if err := userctl(e, "daemon-reload"); err != nil {
			return err
		}
	}
	for _, v := range versions {
		if err := unitUp(e, fpmUnit(v), restart[fpmUnit(v)]); err != nil {
			return fmt.Errorf("%w; veja: journalctl --user -u %s", err, fpmUnit(v))
		}
	}
	configNew, err := write(e.ConfigDir("Caddyfile"), caddyfile(e, c))
	if err != nil {
		return err
	}
	if configNew && !caddyNew && unitIs(e, "active", caddyUnit) {
		err = userctl(e, "reload", caddyUnit)
	} else {
		err = unitUp(e, caddyUnit, caddyNew)
	}
	if err != nil {
		return fmt.Errorf("%w; veja: journalctl --user -u %s", err, caddyUnit)
	}
	if (configNew || caddyNew) && !e.DryRun {
		if err := sitesWait(e, c); err != nil {
			return err
		}
	}
	for _, d := range devs {
		started, err := changes(e, func() error { return unitUp(e, d, restart[d]) })
		if err != nil {
			return err
		}
		if started && !e.DryRun {
			if err := devWait(e, d); err != nil {
				return err
			}
		}
	}
	return nil
}

// sitesDrop desliga o que não é mais usado.
func sitesDrop(e *core.Env, versions, devs []string) (bool, error) {
	return changes(e, func() error {
		confs, _ := filepath.Glob(fpmConf(e, "*"))
		for _, f := range confs {
			v := strings.TrimSuffix(filepath.Base(f), ".conf")
			if contains(versions, v) {
				continue
			}
			if err := userctl(e, "disable", "--now", fpmUnit(v)); err != nil {
				return err
			}
			if err := e.RemoveFile(f); err != nil {
				return err
			}
		}
		units, _ := filepath.Glob(unitPath(e, "ws-dev-*.service"))
		for _, f := range units {
			if contains(devs, filepath.Base(f)) {
				continue
			}
			if err := userctl(e, "disable", "--now", filepath.Base(f)); err != nil {
				return err
			}
			if err := e.RemoveFile(f); err != nil {
				return err
			}
		}
		return nil
	})
}

// sitesWait espera os certificados: o Caddy os emite depois de já ter aceitado
// a configuração, e até lá recusa a conexão.
func sitesWait(e *core.Env, c siteConfig) error {
	_, port := c.ports()
	for _, s := range c.Sites {
		if s.Off {
			continue
		}
		for end := time.Now().Add(15 * time.Second); ; {
			d := tls.Dialer{NetDialer: &net.Dialer{Timeout: 2 * time.Second},
				// Só interessa se o endereço já responde; o certificado ainda pode não ser aceito.
				Config: &tls.Config{ServerName: s.Host, InsecureSkipVerify: true}}
			conn, err := d.DialContext(e.Ctx, "tcp", "127.0.0.1:"+strconv.Itoa(port))
			if err == nil {
				conn.Close()
				break
			}
			if e.Ctx.Err() != nil {
				return e.Ctx.Err()
			}
			if time.Now().After(end) {
				return fmt.Errorf("%s não respondeu (%w); veja: journalctl --user -u %s", s.Host, err, caddyUnit)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	return nil
}

// devWait avisa logo se o npm run dev não parar em pé.
func devWait(e *core.Env, unit string) error {
	for range 6 {
		select {
		case <-e.Ctx.Done():
			return e.Ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
		if !unitIs(e, "active", unit) {
			out, _ := e.Query("journalctl", "--user", "-u", unit, "-n", "12", "--no-pager", "-o", "cat")
			e.Log("%s", out)
			return errors.New("o npm run dev parou logo depois de começar; o motivo está no registro acima (falta um npm install?)")
		}
	}
	return nil
}

// sitesRestartPHP faz o PHP dos sites ver uma mudança de extensão ou versão.
func sitesRestartPHP(e *core.Env, versions ...string) error {
	for _, v := range versions {
		if core.Exists(fpmConf(e, v)) && unitIs(e, "active", fpmUnit(v)) {
			if err := userctl(e, "restart", fpmUnit(v)); err != nil {
				return err
			}
		}
	}
	return nil
}

// sitesUsing lista os sites que dependem de uma versão do PHP.
func sitesUsing(e *core.Env, version string) []string {
	c, _ := sitesLoad(e)
	var out []string
	for _, s := range c.Sites {
		if s.PHP == version {
			out = append(out, s.Host)
		}
	}
	return out
}

// ---- Caddy e certificado ----

func caddyVersion(e *core.Env) string {
	out, _ := e.Query(caddyPath(e), "version")
	v, _, _ := strings.Cut(strings.TrimPrefix(out, "v"), " ")
	return v
}

func caddyInstall(e *core.Env) error {
	r, err := e.GitHubLatest("caddyserver/caddy")
	if err != nil {
		return err
	}
	if caddyVersion(e) == r.Version() {
		return nil
	}
	a, err := r.Find("caddy_", "_linux_"+runtime.GOARCH+".tar.gz")
	if err != nil {
		return err
	}
	return e.InstallBinaryAt(a, "caddy", caddyPath(e))
}

// caddyPorts deixa o Caddy abrir as portas 80 e 443 sem rodar como root. A
// permissão some a cada troca do programa.
func caddyPorts(e *core.Env, c siteConfig) error {
	if h, s := c.ports(); h >= 1024 && s >= 1024 {
		return nil
	}
	if out, _ := e.Query("/usr/sbin/getcap", caddyPath(e)); strings.Contains(out, "cap_net_bind_service") {
		return nil
	}
	return e.Sudo("setcap", "cap_net_bind_service=+ep", caddyPath(e))
}

// nssStores são os cofres de certificados do Chrome, do Brave e do Firefox,
// que não usam o do sistema.
func nssStores(e *core.Env) []string {
	out := []string{e.Path("~/.pki/nssdb")}
	for _, p := range []string{"~/.mozilla/firefox/*/cert9.db", "~/.config/mozilla/firefox/*/cert9.db", "~/snap/firefox/common/.mozilla/firefox/*/cert9.db"} {
		files, _ := filepath.Glob(e.Path(p))
		for _, f := range files {
			out = append(out, filepath.Dir(f))
		}
	}
	return out
}

func nssCert(e *core.Env, dir string) string {
	if !core.Exists(filepath.Join(dir, "cert9.db")) {
		return ""
	}
	out, _ := e.Query("certutil", "-L", "-d", "sql:"+dir, "-n", caNick, "-a")
	return strings.TrimSpace(strings.ReplaceAll(out, "\r", ""))
}

func caTrusted(e *core.Env) bool {
	root := readTrim(caddyRoot(e))
	return root != "" && root == readTrim(caSystem)
}

// caTrust faz o sistema e os navegadores confiarem nos certificados do ws. A
// chave é criada nesta máquina e nunca sai dela.
func caTrust(e *core.Env) error {
	root := caddyRoot(e)
	for i := 0; !e.DryRun && !core.Exists(root); i++ {
		if i == 50 {
			return errors.New("o Caddy não criou o certificado; veja: journalctl --user -u " + caddyUnit)
		}
		time.Sleep(200 * time.Millisecond)
	}
	want := readTrim(root)
	if want == "" || !caTrusted(e) {
		if err := e.Sudo("install", "-D", "-m", "644", root, caSystem); err != nil {
			return err
		}
		if err := e.Sudo("update-ca-certificates"); err != nil {
			return err
		}
	}
	for _, d := range nssStores(e) {
		have := nssCert(e, d)
		if have != "" && have == want {
			continue
		}
		if !core.Exists(filepath.Join(d, "cert9.db")) {
			if err := e.Run("mkdir", "-p", "-m", "700", d); err != nil {
				return err
			}
			if err := e.Run("certutil", "-N", "--empty-password", "-d", "sql:"+d); err != nil {
				return err
			}
		}
		if have != "" {
			if err := e.Run("certutil", "-D", "-d", "sql:"+d, "-n", caNick); err != nil {
				return err
			}
		}
		if err := e.Run("certutil", "-A", "-d", "sql:"+d, "-n", caNick, "-t", "C,,", "-i", root); err != nil {
			return err
		}
		e.Log("Se o navegador estiver aberto, feche-o e abra de novo para ele aceitar o certificado.")
	}
	return nil
}

func sitesSetup(e *core.Env) error {
	c, err := sitesLoad(e)
	if err != nil {
		return err
	}
	return steps(
		func() error { return sitesPortsFree(e, c) },
		func() error { return e.Apt("libcap2-bin", "libnss3-tools", "ca-certificates") },
		func() error {
			if caddyVersion(e) != "" {
				return nil
			}
			return caddyInstall(e)
		},
		func() error { return caddyPorts(e, c) },
		func() error { return ensureShell(e) },
		func() error { return sitesApply(e, c) },
		func() error { return caTrust(e) },
	)
}

func sitesRemoveAll(e *core.Env) error {
	return steps(
		func() error { _, err := sitesDrop(e, nil, nil); return err },
		func() error {
			if !core.Exists(unitPath(e, caddyUnit)) {
				return nil
			}
			return userctl(e, "disable", "--now", caddyUnit)
		},
		func() error { return e.RemoveFile(unitPath(e, caddyUnit)) },
		func() error { return e.RemoveFile(unitPath(e, "ws-php@.service")) },
		func() error { return userctl(e, "daemon-reload") },
		func() error { return e.WriteSystemBlock("/etc/hosts", "") },
		func() error {
			for _, d := range nssStores(e) {
				if nssCert(e, d) != "" {
					if err := e.Run("certutil", "-D", "-d", "sql:"+d, "-n", caNick); err != nil {
						return err
					}
				}
			}
			if !core.Exists(caSystem) {
				return nil
			}
			if err := e.Sudo("rm", "-f", caSystem); err != nil {
				return err
			}
			return e.Sudo("update-ca-certificates", "--fresh")
		},
		func() error { return e.RemoveDir(e.DataDir("caddy")) },
		func() error { return e.RemoveFile(e.ConfigDir("Caddyfile")) },
		func() error { return e.RemoveFile(e.DataDir("dev.sh")) },
		func() error {
			if !core.Exists(caddyPath(e)) {
				return nil
			}
			return e.Run("rm", "-f", caddyPath(e))
		},
	)
}

// ---- módulo ----

func siteChoices(filter func(site) bool, label func(*core.Env, site) string) func(e *core.Env) ([]Choice, error) {
	return func(e *core.Env) ([]Choice, error) {
		c, err := sitesLoad(e)
		if err != nil {
			return nil, err
		}
		var out []Choice
		for _, s := range c.Sites {
			if filter == nil || filter(s) {
				l := s.Host
				if label != nil {
					l += "  " + label(e, s)
				}
				out = append(out, Choice{Value: s.Host, Label: l})
			}
		}
		if len(out) == 0 {
			return nil, errors.New("nenhum site nessa situação")
		}
		return out, nil
	}
}

// siteEdit muda um site e aplica. O primeiro argumento é o endereço; sem ele,
// vale o site da pasta atual.
func siteEdit(e *core.Env, args []string, edit func(s *site) error) error {
	name := ""
	if len(args) > 0 {
		name = args[0]
	}
	c, err := sitesLoad(e)
	if err != nil {
		return err
	}
	i, err := siteFind(c, name)
	if err != nil {
		return err
	}
	if err := edit(&c.Sites[i]); err != nil {
		return err
	}
	return sitesApply(e, c)
}

func onOff(b bool) string { return map[bool]string{true: "ligado", false: "desligado"}[b] }

func sitesStatus(e *core.Env) Status {
	var s Status
	v := caddyVersion(e)
	if v == "" {
		return s
	}
	up, trusted := unitIs(e, "active", caddyUnit), caTrusted(e)
	s.State = Partial
	if up && trusted {
		s.State = Installed
	}
	s.add("Caddy", v+"  "+onOff(up))
	s.add("Certificado", map[bool]string{true: "aceito pelo sistema", false: "ainda não é aceito; rode ws sites config"}[trusted])
	c, err := sitesLoad(e)
	if err != nil {
		s.Notes = append(s.Notes, err.Error())
	}
	for _, x := range c.Sites {
		text := "○ "
		if !x.Off {
			text = "● "
		}
		if x.PHP != "" {
			text += "PHP " + x.PHP
		} else {
			text += "porta " + strconv.Itoa(x.Port)
		}
		if x.Dev && !x.Off {
			if unitIs(e, "active", devUnit(x)) {
				text += "  + npm run dev"
			} else {
				s.Notes = append(s.Notes, fmt.Sprintf("o npm run dev de %s parou; veja: ws sites logs %s", x.Host, x.Host))
			}
		}
		s.add(c.url(x), text+"  "+e.Short(x.Dir))
	}
	if len(c.Sites) == 0 {
		s.add("Sites", "nenhum; adicione com: ws sites add <pasta>")
	}
	if r, err := e.GitHubLatest("caddyserver/caddy"); err == nil && compareVersions(r.Version(), v) > 0 {
		s.Update = "Caddy " + r.Version()
	}
	return s
}

func sites() *Module {
	return &Module{
		ID: "sites", Group: GroupWeb, Name: "Sites", Summary: "Projetos em https://nome.test, com o npm run dev junto se você quiser",
		Needs: []string{"php", "node"}, Status: sitesStatus,
		Actions: []Action{
			{ID: "add", Key: "a", Label: "adicionar", Usage: "[pasta] [--name x] [--php 8.4] [--dev|--no-dev] [--port n]",
				Choices: func(e *core.Env) ([]Choice, error) {
					c, err := sitesLoad(e)
					if err != nil {
						return nil, err
					}
					var out []Choice
					for _, d := range siteProjects(e, c) {
						out = append(out, Choice{Value: d, Label: e.Short(d)})
					}
					return append(out, Choice{Value: otherDir, Label: "outra pasta..."}), nil
				},
				Fields: siteFields, Run: siteAdd},
			{ID: "open", Key: "o", Label: "abrir", Usage: "[site]", Quick: true,
				Choices: siteChoices(func(s site) bool { return !s.Off }, nil),
				Run: func(e *core.Env, args []string) error {
					c, err := sitesLoad(e)
					if err != nil {
						return err
					}
					i, err := siteFind(c, strings.Join(args, " "))
					if err != nil {
						return err
					}
					// Pelo systemd, para o navegador não ficar preso ao ws.
					return e.Run("systemd-run", "--user", "--quiet", "--collect", "xdg-open", c.url(c.Sites[i]))
				}},
			{ID: "dev", Key: "n", Label: "npm run dev", Usage: "[site] [on|off]", Quick: true,
				Choices: siteChoices(func(s site) bool { return !s.Off && devScript(s.Dir) != "" },
					func(_ *core.Env, s site) string { return "(" + onOff(s.Dev) + ")" }),
				Run: func(e *core.Env, args []string) error {
					want := ""
					if n := len(args); n > 0 && (args[n-1] == "on" || args[n-1] == "off") {
						want, args = args[n-1], args[:n-1]
					}
					return siteEdit(e, args, func(s *site) error {
						if devScript(s.Dir) == "" {
							return fmt.Errorf(`o package.json de %s não tem o script "dev"`, e.Short(s.Dir))
						}
						s.Dev = want == "on" || (want == "" && !s.Dev)
						e.Log("npm run dev %s em %s", onOff(s.Dev), s.Host)
						return nil
					})
				}},
			{ID: "php", Key: "p", Label: "trocar PHP", Usage: "[site] <versão>",
				Choices: func(e *core.Env) ([]Choice, error) {
					c, err := sitesLoad(e)
					if err != nil {
						return nil, err
					}
					var out []Choice
					for _, s := range c.Sites {
						if s.PHP == "" {
							continue
						}
						for _, v := range phpInstalled(e) {
							label := s.Host + "  PHP " + v
							if v == s.PHP {
								label += "  (atual)"
							}
							out = append(out, Choice{Value: s.Host + ":" + v, Label: label})
						}
					}
					if len(out) == 0 {
						return nil, errors.New("nenhum site em PHP")
					}
					return out, nil
				},
				Run: func(e *core.Env, args []string) error {
					if len(args) == 1 && strings.Contains(args[0], ":") {
						args = strings.SplitN(args[0], ":", 2)
					}
					if len(args) == 0 {
						return errors.New("informe a versão, por exemplo: ws sites php projeto.test 8.4")
					}
					v := args[len(args)-1]
					return siteEdit(e, args[:len(args)-1], func(s *site) error {
						if s.PHP == "" {
							return fmt.Errorf("%s não usa PHP", s.Host)
						}
						s.PHP = v
						return nil
					})
				}},
			{ID: "on", Key: "l", Label: "ligar", Usage: "[site]", Quick: true,
				Choices: siteChoices(func(s site) bool { return s.Off }, nil),
				Run: func(e *core.Env, args []string) error {
					return siteEdit(e, args, func(s *site) error { s.Off = false; return nil })
				}},
			{ID: "off", Key: "d", Label: "desligar", Usage: "[site]", Quick: true,
				Choices: siteChoices(func(s site) bool { return !s.Off }, nil),
				Run: func(e *core.Env, args []string) error {
					return siteEdit(e, args, func(s *site) error { s.Off = true; return nil })
				}},
			{ID: "logs", Key: "v", Label: "ver logs", Usage: "[site]", Interactive: true, Choices: siteChoices(nil, nil),
				Run: func(e *core.Env, args []string) error {
					c, err := sitesLoad(e)
					if err != nil {
						return err
					}
					i, err := siteFind(c, strings.Join(args, " "))
					if err != nil {
						return err
					}
					s := c.Sites[i]
					a := []string{"--user", "-n", "200", "-f", "-o", "short", "-u", caddyUnit}
					if s.PHP != "" {
						a = append(a, "-u", fpmUnit(s.PHP))
					}
					if s.Dev {
						a = append(a, "-u", devUnit(s))
					}
					e.Log("Ctrl+C para sair")
					_ = e.Interactive("journalctl", a...) // sair com Ctrl+C não é um erro
					return nil
				}},
			installAction(sitesSetup),
			updateAction(func(e *core.Env) error {
				c, err := sitesLoad(e)
				if err != nil {
					return err
				}
				updated, err := changes(e, func() error { return caddyInstall(e) })
				if err != nil || !updated {
					return err
				}
				if err := caddyPorts(e, c); err != nil {
					return err
				}
				return userctl(e, "restart", caddyUnit)
			}),
			{ID: Configure, Key: "c", Label: "configurar", Run: func(e *core.Env, _ []string) error { return sitesSetup(e) }},
			{ID: Remove, Key: "r", Label: "remover", Usage: "[site]",
				Confirm: "O endereço deixa de funcionar. Os arquivos do projeto ficam como estão.",
				Choices: func(e *core.Env) ([]Choice, error) {
					c, _ := siteChoices(nil, nil)(e)
					return append(c, Choice{Value: "tudo", Label: "todos os endereços, o Caddy e o certificado"}), nil
				},
				Run: func(e *core.Env, args []string) error {
					if len(args) == 0 || args[0] == "tudo" {
						return sitesRemoveAll(e)
					}
					c, err := sitesLoad(e)
					if err != nil {
						return err
					}
					i, err := siteFind(c, args[0])
					if err != nil {
						return err
					}
					c.Sites = append(c.Sites[:i:i], c.Sites[i+1:]...)
					return sitesApply(e, c)
				}},
		},
	}
}
