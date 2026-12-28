package modules

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mateuskolap/personal-workspace/internal/core"
)

var dockerPkgs = []string{"docker-ce", "docker-ce-cli", "containerd.io", "docker-buildx-plugin", "docker-compose-plugin"}

func inDockerGroup(e *core.Env) bool {
	out, _ := e.Query("getent", "group", "docker")
	i := strings.LastIndex(out, ":")
	return i >= 0 && contains(strings.Split(out[i+1:], ","), e.User)
}

func docker() *Module {
	return &Module{
		ID: "docker", Group: GroupData, Name: "Docker", Summary: "Docker Engine, Compose e Buildx, sem precisar de sudo",
		Status: func(e *core.Env) Status {
			var s Status
			v, _ := e.Query("docker", "--version")
			v = strings.TrimSuffix(strings.TrimPrefix(v, "Docker version "), ",")
			v, _, _ = strings.Cut(v, ",")
			compose, _ := e.Query("docker", "compose", "version", "--short")
			switch {
			case v != "" && compose != "" && inDockerGroup(e):
				s.State = Installed
			case v != "":
				s.State = Partial
			}
			s.add("Docker", v)
			s.add("Compose", compose)
			s.add("Sem sudo", map[bool]string{true: "sim", false: "não"}[inDockerGroup(e)])
			if v != "" {
				if _, err := e.Query("docker", "info", "--format", "{{.ID}}"); err != nil {
					s.Notes = append(s.Notes, "o Docker não respondeu; se acabou de instalar, saia da sessão e entre de novo")
				}
				if u := e.AptUpdates(dockerPkgs...); len(u) > 0 {
					s.Update = fmt.Sprintf("%d pacotes do Docker", len(u))
				}
			}
			return s
		},
		Actions: []Action{
			installAction(func(e *core.Env) error {
				if e.Has("docker") && !e.AptInstalled("docker-ce") {
					e.Log("! já existe um Docker que não veio de docker.com; mantive o atual")
				} else {
					const uri = "https://download.docker.com/linux/ubuntu"
					if err := e.AptSource(core.AptRepo{Name: "docker", URI: uri, Suite: e.OS.Codename, Components: "stable",
						KeyURL: uri + "/gpg", KeyPath: "/etc/apt/keyrings/docker.asc"}); err != nil {
						return err
					}
					if err := e.Apt(dockerPkgs...); err != nil {
						return err
					}
				}
				if inDockerGroup(e) {
					return nil
				}
				// gpasswd também aceita usuários de domínio; usermod não.
				if err := e.Sudo("gpasswd", "-a", e.User, "docker"); err != nil {
					return err
				}
				e.Log("Saia da sessão e entre de novo para usar o docker sem sudo.")
				return nil
			}),
			updateAction(func(e *core.Env) error { return e.AptUpgrade(dockerPkgs...) }),
			configAction(nil, func(e *core.Env) error {
				if inDockerGroup(e) {
					return nil
				}
				return e.Sudo("gpasswd", "-a", e.User, "docker")
			}),
			removeAction("O Docker para e os contêineres param junto. Imagens e volumes ficam em /var/lib/docker.", func(e *core.Env) error {
				return e.AptRemove(dockerPkgs...)
			}),
		},
	}
}

// ---- Bancos ----

type engine struct {
	id, name, image string
	port            int
	versions        []string
	dataDir         func(version string) string
	env             []string
	args            []string // opções do servidor, depois da imagem
	ping            []string
	access          string
}

var engines = []engine{
	{id: "mysql", name: "MySQL", image: "mysql", port: 3306, versions: []string{"8.0", "8.4", "9"},
		dataDir: func(string) string { return "/var/lib/mysql" },
		env:     []string{"MYSQL_ALLOW_EMPTY_PASSWORD=yes", "MYSQL_ROOT_HOST=%"},
		// Os logs binários só servem para replicação e ocupam muito disco. Os
		// logs geral e de consultas lentas já vêm desligados.
		args: []string{"--disable-log-bin", "--general-log=0", "--slow-query-log=0"},
		ping: []string{"mysqladmin", "ping", "-h127.0.0.1", "--silent"}, access: "root, sem senha"},
	{id: "postgres", name: "PostgreSQL", image: "postgres", port: 5432, versions: []string{"14", "15", "16", "17", "18"},
		dataDir: func(v string) string {
			// A partir do 18, a imagem cria uma subpasta por versão.
			if compareVersions(v, "18") >= 0 {
				return "/var/lib/postgresql"
			}
			return "/var/lib/postgresql/data"
		},
		env:  []string{"POSTGRES_PASSWORD=postgres"},
		ping: []string{"pg_isready", "-h", "127.0.0.1", "-U", "postgres"}, access: "postgres / postgres"},
	{id: "redis", name: "Redis", image: "redis", port: 6379, versions: []string{"7", "8"},
		dataDir: func(string) string { return "/data" },
		ping:    []string{"redis-cli", "ping"}, access: "sem senha"},
}

func findEngine(id string) (engine, error) {
	for _, g := range engines {
		if g.id == id || (id == "postgresql" && g.id == "postgres") {
			return g, nil
		}
	}
	return engine{}, fmt.Errorf("banco desconhecido: %q (use mysql, postgres ou redis)", id)
}

var dbVersionRe = regexp.MustCompile(`^[0-9]+(\.[0-9]+){0,2}$`)

func (g engine) container() string { return "ws-" + g.id }

// volume separa os dados por linha de versão. Versões que não leem os dados
// uma da outra nunca dividem um volume.
func (g engine) volume(version string) string {
	p := strings.Split(version, ".")
	line := p[0]
	if g.id == "mysql" && len(p) > 1 {
		line += "." + p[1]
	}
	return "ws-" + g.id + "-" + line
}

func dbSettings(e *core.Env) map[string]core.Database {
	m := map[string]core.Database{}
	for k, v := range e.Defaults.Databases {
		m[k] = v
	}
	if b, err := os.ReadFile(e.ConfigDir("databases.json")); err == nil {
		_ = json.Unmarshal(b, &m) // inválido: ficam os padrões
	}
	return m
}

func dbSave(e *core.Env, g engine, d core.Database) error {
	m := dbSettings(e)
	m[g.id] = d
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return e.WriteFile(e.ConfigDir("databases.json"), append(b, '\n'), 0o644)
}

// dockerCmd monta a chamada ao Docker. Logo depois da instalação a sessão
// ainda não está no grupo docker; nesse caso, o sg entra nele.
func dockerCmd(e *core.Env, args []string) (string, []string) {
	groups, _ := e.Query("id", "-nG")
	if os.Geteuid() == 0 || contains(strings.Fields(groups), "docker") || !inDockerGroup(e) {
		return "docker", args
	}
	line := "docker"
	for _, a := range args {
		line += " " + core.ShellQuote(a)
	}
	return "sg", []string{"docker", "-c", line}
}

func dockerRun(e *core.Env, args ...string) error {
	name, a := dockerCmd(e, args)
	return e.Run(name, a...)
}

func dockerQuery(e *core.Env, args ...string) (string, error) {
	name, a := dockerCmd(e, args)
	return e.Query(name, a...)
}

type container struct {
	exists, running bool
	image, port     string
}

func dbContainer(e *core.Env, g engine) container {
	out, err := dockerQuery(e, "inspect", "--type", "container", "-f",
		`{{.State.Running}}|{{.Config.Image}}|{{range $p, $b := .HostConfig.PortBindings}}{{range $b}}{{.HostPort}}{{end}}{{end}}`, g.container())
	if p := strings.Split(out, "|"); err == nil && len(p) == 3 {
		return container{true, p[0] == "true", p[1], p[2]}
	}
	return container{}
}

// dbUp deixa o banco ligado na versão e na porta pedidas.
func dbUp(e *core.Env, g engine, want core.Database) error {
	if !dbVersionRe.MatchString(want.Version) {
		return fmt.Errorf("versão inválida: %q", want.Version)
	}
	if want.Port < 1024 || want.Port > 65535 {
		return fmt.Errorf("porta inválida: %d (use de 1024 a 65535)", want.Port)
	}
	image, port := g.image+":"+want.Version, strconv.Itoa(want.Port)
	cur := dbContainer(e, g)
	same := cur.exists && cur.image == image && cur.port == port
	if same && cur.running {
		return dbSave(e, g, want)
	}
	// A porta só interessa se não for este mesmo contêiner que já a usa.
	if !(cur.running && cur.port == port) && !portFree(want.Port) {
		return fmt.Errorf("a porta %d já está em uso por outro programa; escolha outra com: ws db port %s %d", want.Port, g.id, want.Port+1)
	}
	if same {
		if err := dockerRun(e, "start", g.container()); err != nil {
			return err
		}
		return steps(func() error { return dbWait(e, g) }, func() error { return dbSave(e, g, want) })
	}
	// Baixa antes de parar o atual: se a versão não existir, nada muda.
	if err := dockerRun(e, "pull", "--quiet", image); err != nil {
		return err
	}
	if cur.exists {
		if err := dbDrop(e, g); err != nil {
			return err
		}
	}
	args := []string{"run", "-d", "--name", g.container(), "--restart", "unless-stopped", "--label", "ws=1",
		"-p", "127.0.0.1:" + port + ":" + strconv.Itoa(g.port), "-v", g.volume(want.Version) + ":" + g.dataDir(want.Version)}
	for _, v := range g.env {
		args = append(args, "-e", v)
	}
	if err := dockerRun(e, append(append(args, image), g.args...)...); err != nil {
		return err
	}
	return steps(func() error { return dbWait(e, g) }, func() error { return dbSave(e, g, want) })
}

// dbDrop para o banco com calma e apaga só o contêiner. Os dados ficam no
// volume.
func dbDrop(e *core.Env, g engine) error {
	if err := dockerRun(e, "stop", "--time", "60", g.container()); err != nil {
		return err
	}
	return dockerRun(e, "rm", g.container())
}

func dbWait(e *core.Env, g engine) error {
	if e.DryRun {
		return nil
	}
	e.Log("aguardando o %s responder...", g.name)
	for end := time.Now().Add(90 * time.Second); time.Now().Before(end); {
		if _, err := dockerQuery(e, append([]string{"exec", g.container()}, g.ping...)...); err == nil {
			e.Log("✓ %s pronto (%s)", g.name, g.access)
			return nil
		}
		select {
		case <-e.Ctx.Done():
			return e.Ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return fmt.Errorf("o %s não respondeu em 90 segundos; veja: ws db logs %s", g.name, g.id)
}

func portFree(port int) bool {
	l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return false
	}
	return l.Close() == nil
}

func dbVolumes(e *core.Env) []string {
	out, _ := dockerQuery(e, "volume", "ls", "--format", "{{.Name}}")
	var v []string
	for _, n := range strings.Fields(out) {
		for _, g := range engines {
			if strings.HasPrefix(n, "ws-"+g.id+"-") {
				v = append(v, n)
			}
		}
	}
	sort.Strings(v)
	return v
}

// dbArgs separa os bancos pedidos; sem nenhum, valem todos.
func dbArgs(args []string) ([]engine, error) {
	if len(args) == 0 {
		return engines, nil
	}
	var out []engine
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			continue
		}
		g, err := findEngine(a)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, nil
}

func dbPick(filter func(container) bool) func(e *core.Env) ([]Choice, error) {
	return func(e *core.Env) ([]Choice, error) {
		var out []Choice
		for _, g := range engines {
			if filter(dbContainer(e, g)) {
				out = append(out, Choice{Value: g.id, Label: g.name})
			}
		}
		if len(out) == 0 {
			return nil, errors.New("nenhum banco nessa situação")
		}
		return out, nil
	}
}

func databases() *Module {
	up := func(e *core.Env, args []string) error {
		list, err := dbArgs(args)
		if err != nil {
			return err
		}
		var errs []error
		for _, g := range list {
			if err := dbUp(e, g, dbSettings(e)[g.id]); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", g.name, err))
			}
		}
		return errors.Join(errs...)
	}
	exists := func(c container) bool { return c.exists }
	running := func(c container) bool { return c.running }
	return &Module{
		ID: "db", Group: GroupData, Name: "Bancos", Summary: "MySQL, PostgreSQL e Redis em Docker, só nesta máquina", Needs: []string{"docker"},
		Status: func(e *core.Env) Status {
			var s Status
			n := 0
			if !e.Has("docker") {
				s.add("Docker", "não instalado")
				return s
			}
			for _, g := range engines {
				c := dbContainer(e, g)
				switch {
				case c.running:
					n++
					s.add(g.name, fmt.Sprintf("● %s  porta %s  (%s)", strings.TrimPrefix(c.image, g.image+":"), c.port, g.access))
				case c.exists:
					n++
					s.add(g.name, "○ "+strings.TrimPrefix(c.image, g.image+":")+"  desligado")
				default:
					s.add(g.name, "")
				}
			}
			s.State = [...]State{Missing, Partial, Partial, Installed}[n]
			if v := dbVolumes(e); len(v) > 0 {
				s.add("Dados", strings.Join(v, "  "))
			}
			return s
		},
		Actions: []Action{
			{ID: "on", Key: "l", Label: "ligar", Usage: "[banco...]", Choices: dbPick(func(c container) bool { return !c.running }), Run: up},
			{ID: "off", Key: "d", Label: "desligar", Usage: "[banco...]", Choices: dbPick(running), Quick: true, Run: func(e *core.Env, args []string) error {
				list, err := dbArgs(args)
				if err != nil {
					return err
				}
				for _, g := range list {
					if dbContainer(e, g).running {
						if err := dockerRun(e, "stop", "--time", "60", g.container()); err != nil {
							return err
						}
					}
				}
				return nil
			}},
			{ID: "use", Key: "t", Label: "trocar versão", Usage: "<banco> <versão>",
				Choices: func(e *core.Env) ([]Choice, error) {
					cur := dbSettings(e)
					var out []Choice
					for _, g := range engines {
						for _, v := range g.versions {
							label := g.name + " " + v
							if cur[g.id].Version == v {
								label += "  (atual)"
							}
							out = append(out, Choice{Value: g.id + ":" + v, Label: label})
						}
					}
					return out, nil
				},
				Run: func(e *core.Env, args []string) error {
					if len(args) == 1 {
						args = strings.SplitN(args[0], ":", 2)
					}
					if len(args) != 2 {
						return errors.New("informe o banco e a versão, por exemplo: ws db use mysql 8.4")
					}
					g, err := findEngine(args[0])
					if err != nil {
						return err
					}
					want := dbSettings(e)[g.id]
					e.Log("Os dados do %s %s ficam guardados em %s.", g.name, want.Version, g.volume(want.Version))
					want.Version = args[1]
					return dbUp(e, g, want)
				}},
			{ID: "port", Key: "p", Label: "trocar porta", Usage: "<banco> <porta>", Choices: dbPick(func(container) bool { return true }),
				Fields: func(_ *core.Env, args []string) []Field {
					if len(args) > 1 {
						return nil
					}
					return []Field{{Key: "db.port", Label: "Nova porta"}}
				},
				Run: func(e *core.Env, args []string) error {
					if len(args) == 1 && e.Answers["db.port"] != "" {
						args = append(args, e.Answers["db.port"])
					}
					if len(args) != 2 {
						return errors.New("informe o banco e a porta, por exemplo: ws db port redis 6380")
					}
					g, err := findEngine(args[0])
					if err != nil {
						return err
					}
					port, err := strconv.Atoi(args[1])
					if err != nil {
						return fmt.Errorf("porta inválida: %q", args[1])
					}
					want := dbSettings(e)[g.id]
					want.Port = port
					return dbUp(e, g, want)
				}},
			{ID: "logs", Key: "v", Label: "ver logs", Usage: "<banco>", Choices: dbPick(exists), Interactive: true, Run: func(e *core.Env, args []string) error {
				id, err := oneArg(args, "o banco, por exemplo: ws db logs mysql")
				if err != nil {
					return err
				}
				g, err := findEngine(id)
				if err != nil {
					return err
				}
				e.Log("Ctrl+C para sair")
				name, a := dockerCmd(e, []string{"logs", "--tail", "200", "-f", g.container()})
				_ = e.Interactive(name, a...) // sair com Ctrl+C não é um erro
				return nil
			}},
			{ID: Install, Key: "i", Label: "instalar", Usage: "[banco...]", Multi: true,
				Choices: func(e *core.Env) ([]Choice, error) {
					var out []Choice
					for _, g := range engines {
						d := dbSettings(e)[g.id]
						out = append(out, Choice{Value: g.id, Label: fmt.Sprintf("%s %s, porta %d", g.name, d.Version, d.Port), On: true})
					}
					return out, nil
				}, Run: up},
			updateAction(func(e *core.Env) error {
				for _, g := range engines {
					c := dbContainer(e, g)
					if !c.exists {
						continue
					}
					if err := dockerRun(e, "pull", "--quiet", c.image); err != nil {
						return err
					}
					if e.DryRun {
						continue
					}
					was, _ := dockerQuery(e, "inspect", "-f", "{{.Image}}", g.container())
					now, _ := dockerQuery(e, "image", "inspect", "-f", "{{.Id}}", c.image)
					if was == now {
						continue
					}
					// Recria na mesma versão e no mesmo volume, com a correção nova.
					if err := dbDrop(e, g); err != nil {
						return err
					}
					if err := dbUp(e, g, dbSettings(e)[g.id]); err != nil {
						return err
					}
					if !c.running {
						if err := dockerRun(e, "stop", "--time", "60", g.container()); err != nil {
							return err
						}
					}
				}
				return nil
			}),
			{ID: Configure, Key: "c", Label: "configurar", Run: up},
			{ID: Remove, Key: "r", Label: "remover", Usage: "[banco...]", Choices: dbPick(exists),
				Confirm: "O contêiner será apagado. Os dados ficam guardados e voltam se você instalar de novo.",
				Run: func(e *core.Env, args []string) error {
					list, err := dbArgs(args)
					if err != nil {
						return err
					}
					for _, g := range list {
						if dbContainer(e, g).exists {
							if err := dbDrop(e, g); err != nil {
								return err
							}
						}
					}
					return nil
				}},
			{ID: "wipe", Key: "x", Label: "apagar dados", Usage: "<volume>",
				Confirm: "TODOS os dados desse volume serão apagados, sem backup e sem volta.", TypeToConfirm: "apagar",
				Choices: func(e *core.Env) ([]Choice, error) {
					v := dbVolumes(e)
					if len(v) == 0 {
						return nil, errors.New("nenhum dado de banco guardado")
					}
					return choices(v, ""), nil
				},
				Run: func(e *core.Env, args []string) error {
					v, err := oneArg(args, "o volume, por exemplo: ws db wipe ws-mysql-8.4")
					if err != nil {
						return err
					}
					if !contains(dbVolumes(e), v) {
						return fmt.Errorf("%s não é um volume do ws", v)
					}
					for _, g := range engines {
						c := dbContainer(e, g)
						if c.exists && g.volume(strings.TrimPrefix(c.image, g.image+":")) == v {
							return fmt.Errorf("o %s está usando esse volume; rode antes: ws db remove %s", g.name, g.id)
						}
					}
					return dockerRun(e, "volume", "rm", v)
				}},
		},
	}
}
