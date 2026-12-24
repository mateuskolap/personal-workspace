// Package modules descreve tudo o que o ws sabe instalar e gerenciar.
package modules

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/mateuskolap/personal-workspace/internal/core"
)

// State resume a situação de um módulo.
type State int

const (
	Missing State = iota
	Partial
	Installed
)

func (s State) String() string { return [...]string{"não instalado", "incompleto", "instalado"}[s] }

// Row é uma linha do painel do módulo.
type Row struct{ Label, Value string }

// Status é o que o painel mostra.
type Status struct {
	State   State
	Rows    []Row
	Update  string   // o que há de novo, se houver
	Notes   []string // avisos
	Changes int      // configurações diferentes do repositório
}

func (s *Status) add(label, value string) {
	if value == "" {
		value = "—"
	}
	s.Rows = append(s.Rows, Row{label, value})
}

// Choice é uma opção de uma ação.
type Choice struct {
	Value, Label string
	On           bool
}

// Field é uma pergunta feita antes da execução.
type Field struct{ Key, Label, Default string }

// Action é algo que se pode fazer com um módulo.
type Action struct {
	ID, Key, Label string
	Usage          string // argumentos, para a ajuda
	Choices        func(e *core.Env) ([]Choice, error)
	// Multi permite marcar várias opções. As que já estavam marcadas e foram
	// desmarcadas chegam a Run com um "-" na frente.
	Multi bool
	// Fields pergunta o que falta saber, dados os argumentos.
	Fields func(e *core.Env, args []string) []Field
	// Quick executa sem mostrar o resumo antes.
	Quick bool
	// Interactive precisa do terminal inteiro (login, logs).
	Interactive bool
	// Confirm é o aviso de uma ação destrutiva. Com TypeToConfirm, é preciso
	// digitar a palavra.
	Confirm       string
	TypeToConfirm string
	Run           func(e *core.Env, args []string) error
}

// Categorias do menu.
const (
	GroupLanguages = "Linguagens"
	GroupWeb       = "Web"
	GroupData      = "Contêineres e bancos"
	GroupCode      = "Código"
	GroupTerminal  = "Linha de comando"
	groupOther     = "Outros" // módulo sem categoria
)

// Module é um item do menu.
type Module struct {
	ID, Name, Summary string
	Group             string   // categoria no menu
	Optional          bool     // não conta como "falta instalar"
	Needs             []string // módulos que precisam vir antes
	Configs           []core.ConfigFile
	Status            func(e *core.Env) Status
	Actions           []Action
}

// Ações que todo módulo tem.
const (
	Install   = "install"
	Update    = "update"
	Configure = "config"
	Remove    = "remove"
)

// Action procura uma ação pelo nome.
func (m *Module) Action(id string) *Action {
	for i := range m.Actions {
		if m.Actions[i].ID == id {
			return &m.Actions[i]
		}
	}
	return nil
}

// Check calcula o status, com as diferenças de configuração.
func (m *Module) Check(e *core.Env) Status {
	s := m.Status(e)
	if s.State == Missing {
		return s
	}
	for _, c := range m.Configs {
		d, err := c.Diff(e)
		if err != nil {
			s.Notes = append(s.Notes, err.Error())
			continue
		}
		if d.State != core.Same && d.State != core.Absent {
			s.Changes++
			s.Notes = append(s.Notes, c.Name+": "+d.State.String())
		}
	}
	return s
}

// All devolve os módulos na ordem de instalação.
func All() []*Module {
	return []*Module{
		terminal(), git(), php(), node(), laravel(), sites(), python(), golang(), rust(),
		docker(), databases(), vscode(), claude(), limux(), dbeaver(), postman(), font(), tools(),
	}
}

// Group é uma categoria do menu com os seus módulos.
type Group struct {
	Name    string
	Modules []*Module
}

// Groups separa os módulos por categoria, na ordem do menu. Dentro de cada
// uma, vale a ordem de instalação.
func Groups(all []*Module) []Group {
	var out []Group
	for _, name := range []string{GroupLanguages, GroupWeb, GroupData, GroupCode, GroupTerminal, groupOther} {
		g := Group{Name: name}
		for _, m := range all {
			if m.Group == name || (m.Group == "" && name == groupOther) {
				g.Modules = append(g.Modules, m)
			}
		}
		if len(g.Modules) > 0 {
			out = append(out, g)
		}
	}
	return out
}

// Find procura um módulo pelo nome curto.
func Find(all []*Module, id string) *Module {
	for _, m := range all {
		if m.ID == id {
			return m
		}
	}
	return nil
}

// Order põe os módulos pedidos na ordem certa e inclui as dependências que
// ainda não estão instaladas, segundo state.
func Order(all []*Module, ids []string, state func(m *Module) State) ([]*Module, error) {
	want := map[string]bool{}
	var add func(id string, asked bool) error
	add = func(id string, asked bool) error {
		m := Find(all, id)
		if m == nil {
			return fmt.Errorf("módulo desconhecido: %s", id)
		}
		if want[id] || (!asked && state(m) == Installed) {
			return nil
		}
		want[id] = true
		for _, n := range m.Needs {
			if err := add(n, false); err != nil {
				return err
			}
		}
		return nil
	}
	for _, id := range ids {
		if err := add(id, true); err != nil {
			return nil, err
		}
	}
	var out []*Module
	for _, m := range all {
		if want[m.ID] {
			out = append(out, m)
		}
	}
	return out, nil
}

// Result é o fim da execução de um módulo.
type Result struct {
	Module  *Module
	Err     error
	Changes int
}

// RunMany executa a mesma ação em vários módulos. Uma falha não impede os
// outros, só os que dependem do que falhou.
func RunMany(e *core.Env, mods []*Module, action string, started func(m *Module)) []Result {
	failed := map[string]bool{}
	var results []Result
	for _, m := range mods {
		if started != nil {
			started(m)
		}
		before := e.Changes()
		e.Log("\n── %s", m.Name)
		err := e.Ctx.Err()
		for _, n := range m.Needs {
			if err == nil && failed[n] {
				err = fmt.Errorf("depende de %s, que falhou", n)
			}
		}
		if a := m.Action(action); err == nil && a != nil {
			err = a.Run(e, nil)
		}
		if err != nil {
			failed[m.ID] = true
			e.Log("✗ %s", OneLine(err))
		} else if e.Changes() == before {
			e.Log("  nada a fazer")
		}
		results = append(results, Result{m, err, e.Changes() - before})
	}
	return results
}

// configAction é a ação "configurar" dos módulos que só têm arquivos.
func configAction(files []core.ConfigFile, extra ...func(e *core.Env) error) Action {
	return Action{ID: Configure, Key: "c", Label: "configurar", Run: func(e *core.Env, _ []string) error {
		for _, c := range files {
			if err := e.ApplyConfig(c); err != nil {
				return fmt.Errorf("%s: %w", c.Name, err)
			}
		}
		for _, f := range extra {
			if err := f(e); err != nil {
				return err
			}
		}
		return nil
	}}
}

func installAction(run func(e *core.Env) error) Action {
	return Action{ID: Install, Key: "i", Label: "instalar", Run: func(e *core.Env, _ []string) error { return run(e) }}
}

func updateAction(run func(e *core.Env) error) Action {
	return Action{ID: Update, Key: "u", Label: "atualizar", Run: func(e *core.Env, _ []string) error { return run(e) }}
}

func removeAction(warning string, run func(e *core.Env) error) Action {
	return Action{ID: Remove, Key: "r", Label: "remover", Confirm: warning,
		Run: func(e *core.Env, _ []string) error { return run(e) }}
}

func steps(fs ...func() error) error {
	for _, f := range fs {
		if err := f(); err != nil {
			return err
		}
	}
	return nil
}

func oneArg(args []string, what string) (string, error) {
	if len(args) != 1 || args[0] == "" {
		return "", errors.New("informe " + what)
	}
	return args[0], nil
}

func choices(values []string, current string) []Choice {
	var out []Choice
	for _, v := range values {
		label := v
		if v == current {
			label += "  (atual)"
		}
		out = append(out, Choice{Value: v, Label: label})
	}
	return out
}

// compareVersions ordena "8.10" depois de "8.9".
func compareVersions(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) || i < len(bs); i++ {
		var x, y int
		if i < len(as) {
			x, _ = strconv.Atoi(as[i])
		}
		if i < len(bs) {
			y, _ = strconv.Atoi(bs[i])
		}
		if x != y {
			return x - y
		}
	}
	return 0
}

func sortVersions(v []string) []string {
	sort.Slice(v, func(i, j int) bool { return compareVersions(v[i], v[j]) < 0 })
	return v
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func readTrim(path string) string {
	b, _ := os.ReadFile(path)
	return strings.TrimSpace(string(b))
}

// Count escreve uma quantidade, como "1 mudança" ou "3 mudanças".
func Count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// OneLine junta em uma linha os erros que vêm em várias.
func OneLine(err error) string { return strings.ReplaceAll(err.Error(), "\n", "; ") }

func firstLine(s string) string { l, _, _ := strings.Cut(s, "\n"); return l }
