package core

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func testEnv(t *testing.T) (*Env, *bytes.Buffer) {
	t.Helper()
	out := &bytes.Buffer{}
	e := &Env{Home: t.TempDir(), Repo: t.TempDir()}
	return e.With(context.Background(), out, false), out
}

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestDryRunChangesNothing(t *testing.T) {
	e, out := testEnv(t)
	d := e.With(e.Ctx, out, true)
	write(t, e.Path("~/a"), "antes")
	for _, err := range []error{
		d.WriteFile("~/a", []byte("depois"), 0o644), d.WriteFile("~/novo", nil, 0o644),
		d.RemoveFile("~/a"), d.Symlink("/x", "~/link"), d.Run("touch", e.Path("~/tocado")), d.Sudo("false"),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if read(t, e.Path("~/a")) != "antes" {
		t.Error("o dry-run alterou o arquivo")
	}
	if entries, _ := os.ReadDir(e.Home); len(entries) != 1 {
		t.Errorf("o dry-run criou arquivos: %v", entries)
	}
	if d.Changes() != 6 || !d.UsedSudo() {
		t.Errorf("changes=%d sudo=%v", d.Changes(), d.UsedSudo())
	}
}

func TestWriteFileIsIdempotentAndRestorable(t *testing.T) {
	e, _ := testEnv(t)
	write(t, e.Path("~/a"), "antes")
	for range 2 {
		if err := e.WriteFile("~/a", []byte("depois"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if e.Changes() != 1 {
		t.Errorf("a segunda escrita igual contou como mudança: %d", e.Changes())
	}
	if err := e.WriteFile("~/dir/novo", []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := e.Backups()
	if len(b) != 1 || !reflect.DeepEqual(b[0].Files, []string{"~/a", "~/dir/novo"}) {
		t.Fatalf("backups: %+v", b)
	}
	r := e.With(e.Ctx, &bytes.Buffer{}, false)
	if err := r.Restore(b[0].ID); err != nil {
		t.Fatal(err)
	}
	if read(t, e.Path("~/a")) != "antes" || Exists(e.Path("~/dir/novo")) {
		t.Error("o restore não voltou ao estado anterior")
	}
	// Restaurar também pode ser desfeito.
	u := e.With(e.Ctx, &bytes.Buffer{}, false)
	if err := u.Restore(e.Backups()[0].ID); err != nil {
		t.Fatal(err)
	}
	if read(t, e.Path("~/a")) != "depois" || read(t, e.Path("~/dir/novo")) != "x" {
		t.Error("não deu para desfazer o restore")
	}
}

func TestRestoreRejectsPaths(t *testing.T) {
	e, _ := testEnv(t)
	for _, id := range []string{"", "../x", "a/b"} {
		if e.Restore(id) == nil {
			t.Errorf("aceitou %q", id)
		}
	}
}

func TestWriteFileKeepsSymlinkAndMode(t *testing.T) {
	e, _ := testEnv(t)
	write(t, e.Path("~/real"), "a")
	os.Chmod(e.Path("~/real"), 0o600)
	os.Symlink(e.Path("~/real"), e.Path("~/link"))
	if err := e.WriteFile("~/link", []byte("b"), 0o644); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Lstat(e.Path("~/link")); st.Mode()&os.ModeSymlink == 0 {
		t.Error("o link virou arquivo")
	}
	if st, _ := os.Stat(e.Path("~/real")); st.Mode().Perm() != 0o600 || read(t, e.Path("~/real")) != "b" {
		t.Error("conteúdo ou permissão errados")
	}
}

func TestRemoveDirStaysInHome(t *testing.T) {
	e, _ := testEnv(t)
	for _, p := range []string{"~/", "~/../x", "/etc", e.Home} {
		if e.RemoveDir(p) == nil {
			t.Errorf("aceitou apagar %s", p)
		}
	}
}

func TestBlock(t *testing.T) {
	orig := "export A=1\nalias x=y"
	one := setBlock(orig, "linha")
	if want := "export A=1\nalias x=y\n\n# >>> ws >>>\nlinha\n# <<< ws <<<\n"; one != want {
		t.Fatalf("%q", one)
	}
	if setBlock(one, "linha") != one {
		t.Error("não é idempotente")
	}
	after := setBlock(one+"depois\n", "nova")
	if !strings.Contains(after, "nova\n# <<< ws <<<\ndepois\n") || strings.Contains(after, "linha\n#") {
		t.Errorf("%q", after)
	}
	if got := setBlock(one, ""); got != orig+"\n" {
		t.Errorf("remover: %q", got)
	}
}

func TestFindSecrets(t *testing.T) {
	bad := []string{
		"export GITHUB_TOKEN=ghp_" + strings.Repeat("a", 36),
		`"apiKey": "abcdef123456"`,
		"-----BEGIN OPENSSH PRIVATE KEY-----",
		"DATABASE_URL=mysql://root:segredo@localhost/db",
		"alias x='ssh -i ~/k.pem user@host'",
		"alias y='ssh root@10.0.0.1'",
		"AKIA" + strings.Repeat("A", 16),
	}
	for _, s := range bad {
		if len(FindSecrets([]byte(s))) == 0 {
			t.Errorf("não detectou: %s", s)
		}
	}
	good := []string{
		`"editor.fontFamily": "Operator Mono Lig",`, "alias ll='ls -alF'", "github.vscode-github-actions",
		"eval \"$(ssh-agent)\"", `"command": "rtk hook claude"`, "https://example.com/a:b",
	}
	for _, s := range good {
		if f := FindSecrets([]byte(s)); len(f) > 0 {
			t.Errorf("falso positivo em %s: %v", s, f)
		}
	}
}

func TestConfigStates(t *testing.T) {
	e, _ := testEnv(t)
	c := ConfigFile{Name: "x", Repo: "config/x", Local: "~/x"}
	state := func(want DiffState) {
		t.Helper()
		d, err := c.Diff(e)
		if err != nil || d.State != want {
			t.Fatalf("estado %v (%v), queria %v", d.State, err, want)
		}
	}
	state(Absent)
	write(t, c.RepoPath(e), "casa={{HOME}}")
	state(LocalMissing)
	if err := e.ApplyConfigs([]ConfigFile{c}); err != nil {
		t.Fatal(err)
	}
	if got := read(t, e.Path("~/x")); got != "casa="+e.Home {
		t.Errorf("aplicou %q", got)
	}
	state(Same)

	write(t, e.Path("~/x"), "minha")
	state(LocalChanged)
	if err := e.ApplyConfigs([]ConfigFile{c}); err != nil || read(t, e.Path("~/x")) != "minha" {
		t.Error("a instalação passou por cima de uma mudança local")
	}
	if err := e.SaveConfig(c); err != nil || read(t, c.RepoPath(e)) != "minha" {
		t.Error("não salvou no repositório")
	}
	state(Same)

	write(t, c.RepoPath(e), "nova do repositório")
	state(RepoChanged)
	write(t, e.Path("~/x"), "outra")
	state(BothChanged)
	if err := e.ApplyConfig(c); err != nil || read(t, e.Path("~/x")) != "nova do repositório" {
		t.Error("não aplicou")
	}

	write(t, e.Path("~/x"), "token=abcdefgh1234")
	if err := e.SaveConfig(c); err == nil || strings.Contains(err.Error(), "abcdefgh1234") {
		t.Errorf("devia recusar sem mostrar o segredo: %v", err)
	}
}

func TestAptParsing(t *testing.T) {
	out := "php8.4-cli:\n  Installed: 1\n  Candidate: 2\n  Version table:\ngit:\n  Installed: 3\n  Candidate: 3\nnovo:\n  Installed: (none)\n  Candidate: 1\n"
	if got := parsePolicy(out); !reflect.DeepEqual(got, []string{"php8.4-cli"}) {
		t.Errorf("%v", got)
	}
	dir := t.TempDir()
	write(t, dir+"/a.sources", "Types: deb\nURIs: https://exemplo.com/repo/\n")
	write(t, dir+"/b.list", "# deb https://comentado.com/x stable main\n")
	write(t, dir+"/c.sources", "Enabled: no\nURIs: https://desligado.com/\n")
	for uri, want := range map[string]bool{"https://exemplo.com/repo": true, "https://comentado.com/x": false, "https://desligado.com": false} {
		if sourceConfigured(dir, uri) != want {
			t.Errorf("%s: queria %v", uri, want)
		}
	}
}

func TestDearmor(t *testing.T) {
	got, err := dearmor([]byte("-----BEGIN PGP PUBLIC KEY BLOCK-----\nVersion: x\n\naGVs\nbG8=\n=abcd\n-----END PGP PUBLIC KEY BLOCK-----\n"))
	if err != nil || string(got) != "hello" {
		t.Errorf("%q %v", got, err)
	}
	if got, _ := dearmor([]byte{0x99, 1}); len(got) != 2 {
		t.Error("alterou uma chave binária")
	}
}

func TestShellQuote(t *testing.T) {
	for in, want := range map[string]string{"abc": "abc", "": "''", "a b": "'a b'", "it's": `'it'\''s'`, "$(x)": "'$(x)'"} {
		if got := ShellQuote(in); got != want {
			t.Errorf("%q: %s", in, got)
		}
	}
}
