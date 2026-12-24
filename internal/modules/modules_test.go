package modules

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mateuskolap/personal-workspace/internal/core"
)

func TestModulesAreConsistent(t *testing.T) {
	all := All()
	seen := map[string]int{}
	for i, m := range all {
		if _, dup := seen[m.ID]; dup {
			t.Errorf("módulo repetido: %s", m.ID)
		}
		seen[m.ID] = i
		for _, n := range m.Needs {
			if _, ok := seen[n]; !ok && Find(all, n) != nil && indexOf(all, n) > i {
				// A ordem de instalação é a da lista.
				t.Errorf("%s precisa de %s, que vem depois", m.ID, n)
			}
			if Find(all, n) == nil {
				t.Errorf("%s depende de %s, que não existe", m.ID, n)
			}
		}
		for _, id := range []string{Install, Update, Configure, Remove} {
			if m.Action(id) == nil {
				t.Errorf("%s não tem a ação %s", m.ID, id)
			}
		}
		if m.Action(Remove).Confirm == "" {
			t.Errorf("%s remove sem avisar", m.ID)
		}
		keys := map[string]string{}
		for _, a := range m.Actions {
			// Teclas da navegação não podem virar ação.
			if keys[a.Key] != "" || strings.Contains("jkgq", a.Key) {
				t.Errorf("%s: tecla %s em conflito (%s)", m.ID, a.Key, a.ID)
			}
			keys[a.Key] = a.ID
		}
	}
}

func indexOf(all []*Module, id string) int {
	for i, m := range all {
		if m.ID == id {
			return i
		}
	}
	return -1
}

func TestOrder(t *testing.T) {
	state := func(m *Module) State {
		if m.ID == "git" {
			return Installed
		}
		return Missing
	}
	got, err := Order(All(), []string{"laravel", "db"}, state)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, m := range got {
		ids = append(ids, m.ID)
	}
	if s := strings.Join(ids, " "); s != "php node laravel docker db" {
		t.Errorf("ordem: %s", s)
	}
	if _, err := Order(All(), []string{"nada"}, state); err == nil {
		t.Error("aceitou um módulo desconhecido")
	}
}

func TestRepoConfigsAreClean(t *testing.T) {
	repo, _ := filepath.Abs("../..")
	for _, m := range All() {
		for _, c := range m.Configs {
			data, err := os.ReadFile(filepath.Join(repo, c.Repo))
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			if s := core.FindSecrets(data); len(s) > 0 {
				t.Errorf("%s: %v", c.Repo, s)
			}
			if bytes.Contains(data, []byte("/home/")) {
				t.Errorf("%s tem um caminho desta máquina", c.Repo)
			}
			if c.Canon != nil {
				if got, err := c.Canon(data); err != nil || !bytes.Equal(got, data) {
					t.Errorf("%s não está na forma canônica (%v)", c.Repo, err)
				}
			}
		}
	}
}

func TestClaudeKeepsMachineHooks(t *testing.T) {
	local := []byte(`{"model":"a","n":12345678901234567890,"hooks":{
		"PreToolUse":[{"matcher":"Bash","hooks":[{"command":"rtk hook claude"},{"command":"limux --json hooks claude x"}]}],
		"SessionStart":[{"hooks":[{"command":"bash /x/herdr-agent-state.sh"}]}]}}`)
	repo, err := claudeCanon(local)
	if err != nil {
		t.Fatal(err)
	}
	if s := string(repo); strings.Contains(s, "limux") || strings.Contains(s, "herdr") || !strings.Contains(s, "rtk hook claude") || !strings.Contains(s, "12345678901234567890") {
		t.Errorf("canônico: %s", s)
	}
	changed := bytes.Replace(repo, []byte(`"a"`), []byte(`"b"`), 1)
	merged, err := claudeMerge(changed, local)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"b"`, "limux", "herdr", "rtk hook claude"} {
		if !strings.Contains(string(merged), want) {
			t.Errorf("perdeu %s ao aplicar", want)
		}
	}
	if again, _ := claudeCanon(merged); !bytes.Equal(again, changed) {
		t.Error("depois de aplicar, deveria estar igual ao repositório")
	}
	if _, err := claudeMerge(repo, []byte("{")); err == nil {
		t.Error("passou por cima de um arquivo inválido")
	}
}

func TestDatabaseVolumes(t *testing.T) {
	my, _ := findEngine("mysql")
	pg, _ := findEngine("postgresql")
	for _, c := range [][2]string{
		{my.volume("8.0"), "ws-mysql-8.0"}, {my.volume("8.4.3"), "ws-mysql-8.4"}, {my.volume("9"), "ws-mysql-9"},
		{pg.volume("18.1"), "ws-postgres-18"}, {pg.dataDir("17"), "/var/lib/postgresql/data"}, {pg.dataDir("18"), "/var/lib/postgresql"},
	} {
		if c[0] != c[1] {
			t.Errorf("%s, queria %s", c[0], c[1])
		}
	}
}

func TestVersions(t *testing.T) {
	if compareVersions("8.10", "8.9") <= 0 || compareVersions("1.0", "1.0.0") != 0 {
		t.Error("comparação errada")
	}
	v := []string{"22.1.0", "24.2.0", "24.16.0"}
	for want, got := range map[string]string{"24.16.0": matching(v, "24"), "22.1.0": matching(v, "v22"), "": matching(v, "2")} {
		if want != got {
			t.Errorf("queria %q, veio %q", want, got)
		}
	}
	for _, bad := range []string{"8", "8.4; rm -rf", "", "../8.4"} {
		if phpVersionRe.MatchString(bad) {
			t.Errorf("aceitou %q", bad)
		}
	}
}

// O atalho do PHP é testado com o sh de verdade e um PHP falso.
func TestPHPShim(t *testing.T) {
	dir, home := t.TempDir(), t.TempDir()
	fake := filepath.Join(dir, "bin")
	shim := filepath.Join(dir, "php")
	os.MkdirAll(fake, 0o755)
	for _, v := range []string{"8.3", "8.4"} {
		os.WriteFile(filepath.Join(fake, "php"+v), []byte("#!/bin/sh\necho "+v+" \"${PHPRC:-sem}\" \"$@\"\n"), 0o755)
	}
	os.WriteFile(shim, bytes.ReplaceAll(phpShim, []byte("/usr/bin/"), []byte(fake+"/")), 0o755)
	project := filepath.Join(dir, "a b", "projeto", "sub")
	os.MkdirAll(project, 0o755)
	os.WriteFile(filepath.Join(dir, "a b", "projeto", ".php-version"), []byte("8.3.12"), 0o644)

	run := func(cwd string, env ...string) (string, error) {
		cmd := exec.Command(shim, "-v", "x y")
		cmd.Dir = cwd
		cmd.Env = append([]string{"HOME=" + home, "PATH=/usr/bin:/bin"}, env...)
		b, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(b)), err
	}
	if out, err := run(dir); err == nil || !strings.Contains(out, "ws php use") {
		t.Errorf("sem versão: %q %v", out, err)
	}
	os.MkdirAll(filepath.Join(home, ".config/ws"), 0o755)
	os.WriteFile(filepath.Join(home, ".config/ws/php-version"), []byte("8.4\n"), 0o644)
	for _, c := range []struct {
		dir, want string
		env       []string
	}{
		{dir, "8.4 sem -v x y", nil},
		{project, "8.3 sem -v x y", nil},
		{project, "8.4 sem -v x y", []string{"WS_PHP=8.4"}},
		{dir, "8.4 sem -v x y", []string{"PHPRC=/h/.local/share/yerd/php-cli.ini"}},
		{dir, "8.4 /meu.ini -v x y", []string{"PHPRC=/meu.ini"}},
	} {
		if out, err := run(c.dir, c.env...); err != nil || out != c.want {
			t.Errorf("%s %v: %q %v", c.dir, c.env, out, err)
		}
	}
	if out, err := run(dir, "WS_PHP=7.4"); err == nil || !strings.Contains(out, "ws php install 7.4") {
		t.Errorf("versão ausente: %q %v", out, err)
	}
}

func TestShellPathOrder(t *testing.T) {
	home := t.TempDir()
	for _, d := range []string{".local/share/ws/shims", ".local/bin", "yerd"} {
		os.MkdirAll(filepath.Join(home, d), 0o755)
	}
	env := filepath.Join(home, "env.sh")
	os.WriteFile(env, envSh, 0o644)
	cmd := exec.Command("sh", "-c", `. "$1"; . "$1"; echo "$PATH"`, "sh", env)
	cmd.Env = []string{"HOME=" + home, "PATH=" + home + "/yerd:" + home + "/.local/bin:/usr/bin:/bin"}
	out, err := cmd.Output()
	want := home + "/.local/share/ws/shims:" + home + "/.local/bin:"
	if err != nil || !strings.HasPrefix(string(out), want) || strings.Count(string(out), "/.local/bin") != 1 || !strings.HasSuffix(strings.TrimSpace(string(out)), home+"/yerd:/usr/bin:/bin") {
		t.Errorf("%s (%v)", out, err)
	}
}

func TestRunManyContinuesAfterFailure(t *testing.T) {
	ran := []string{}
	mod := func(id string, needs []string, err error) *Module {
		return &Module{ID: id, Name: id, Needs: needs, Actions: []Action{{ID: Install, Run: func(*core.Env, []string) error {
			ran = append(ran, id)
			return err
		}}}}
	}
	e := (&core.Env{Home: t.TempDir()}).With(context.Background(), &bytes.Buffer{}, false)
	res := RunMany(e, []*Module{mod("a", nil, os.ErrPermission), mod("b", []string{"a"}, nil), mod("c", nil, nil)}, Install, nil)
	if strings.Join(ran, "") != "ac" || res[0].Err == nil || res[1].Err == nil || res[2].Err != nil {
		t.Errorf("rodou %v, resultado %+v", ran, res)
	}
}

func TestDefaults(t *testing.T) {
	b, err := os.ReadFile("../../config/defaults.json")
	if err != nil {
		t.Fatal(err)
	}
	var d core.Defaults
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		t.Fatal(err)
	}
	if !contains(d.PHP.Versions, d.PHP.Default) || !contains(d.Node.Versions, d.Node.Default) || !contains(d.Python.Versions, d.Python.Default) {
		t.Error("a versão padrão não está na lista de versões")
	}
	for _, g := range engines {
		if d.Databases[g.id].Port == 0 {
			t.Errorf("%s sem versão e porta", g.id)
		}
	}
}

func TestGroups(t *testing.T) {
	all, seen := All(), map[string]bool{}
	for _, g := range Groups(all) {
		if g.Name == groupOther {
			t.Errorf("módulos sem categoria: %d", len(g.Modules))
		}
		for _, m := range g.Modules {
			if seen[m.ID] {
				t.Errorf("%s aparece duas vezes", m.ID)
			}
			seen[m.ID] = true
		}
	}
	if len(seen) != len(all) {
		t.Errorf("o menu tem %d módulos, queria %d", len(seen), len(all))
	}
}
