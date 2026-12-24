package tui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/mateuskolap/personal-workspace/internal/agents"
	"github.com/mateuskolap/personal-workspace/internal/core"
)

// aiStep é uma pergunta do assistente.
type aiStep int

const (
	aiProject  aiStep = iota // qual projeto
	aiWhere                  // worktree nova, existente ou a própria pasta
	aiBranches               // branch que já existe
	aiName                   // nome da branch nova
	aiAgent                  // qual agente
	aiWork                   // criando
	aiError
)

type aiItem struct {
	label, note string
	pick        func() tea.Cmd
}

// aiDone é o fim do trabalho.
type aiDone struct {
	log      string
	worktree agents.Worktree
	err      error
}

// aiModel é o assistente que prepara uma tarefa para um agente.
type aiModel struct {
	e     *core.Env
	w, h  int
	step  aiStep
	trail []aiStep // para voltar com esc

	items  []aiItem
	cursor int
	filter string
	flash  string

	project  agents.Project
	worktree agents.Worktree // a escolhida, quando já existe
	branch   string          // a que vai ganhar uma worktree
	bases    []string
	base     int
	input    textinput.Model
	exists   bool // a branch digitada já existe
	agent    agents.Agent
	setup    bool // instalar as dependências

	spin spinner.Model
	log  string
	err  error
	done bool
}

// Assistant pergunta o projeto, a worktree e o agente, e abre tudo no Limux.
// Fora do Limux, o agente abre neste mesmo terminal. O resultado diz se algo
// foi aberto.
func Assistant(ctx context.Context, e *core.Env, dir string) (bool, error) {
	m := newAssistant(e)
	if p, ok := agents.ProjectAt(e, dir); ok {
		m.pickProject(p)
	}
	if _, err := tea.NewProgram(m, tea.WithContext(ctx)).Run(); err != nil {
		return false, err
	}
	if m.err != nil {
		return false, m.err
	}
	if !m.done {
		return false, nil
	}
	if e.DryRun {
		fmt.Println(m.log)
		return true, nil
	}
	if agents.InLimux() {
		return true, nil
	}
	if s := agents.Setup(e, m.worktree.Dir); s != "" && m.setup {
		fmt.Printf("Faltam as dependências. Em outro terminal, em %s: %s\n", e.Short(m.worktree.Dir), s)
	}
	bin, args := os.Getenv("SHELL"), []string(nil)
	if bin == "" {
		bin = "bash"
	}
	if f := strings.Fields(m.agent.Command()); len(f) > 0 {
		bin, args = f[0], f[1:]
	}
	path, err := exec.LookPath(bin)
	if err != nil {
		return true, err
	}
	if err := os.Chdir(m.worktree.Dir); err != nil {
		return true, err
	}
	// Toma o lugar do ws, para o Ctrl+C ser só do agente.
	return true, syscall.Exec(path, append([]string{bin}, args...), os.Environ())
}

func newAssistant(e *core.Env) *aiModel {
	m := &aiModel{e: e, setup: true, spin: spinner.New(spinner.WithSpinner(spinner.MiniDot))}
	m.show(aiProject)
	return m
}

func (m *aiModel) Init() tea.Cmd { return m.spin.Tick }

// next vai para outra pergunta, lembrando desta.
func (m *aiModel) next(s aiStep) tea.Cmd {
	m.trail = append(m.trail, m.step)
	return m.show(s)
}

func (m *aiModel) back() tea.Cmd {
	if len(m.trail) == 0 {
		return tea.Quit
	}
	s := m.trail[len(m.trail)-1]
	m.trail = m.trail[:len(m.trail)-1]
	return m.show(s)
}

func (m *aiModel) show(s aiStep) tea.Cmd {
	m.step, m.items, m.cursor, m.filter, m.flash = s, nil, 0, "", ""
	switch s {
	case aiProject:
		for _, p := range agents.Projects(m.e) {
			m.items = append(m.items, aiItem{p.Name, m.e.Short(p.Dir), func() tea.Cmd { return m.pickProject(p) }})
		}
	case aiWhere:
		m.whereItems()
	case aiBranches:
		for _, b := range m.project.Branches(m.e) {
			m.items = append(m.items, aiItem{b, "", func() tea.Cmd { m.branch = b; return m.next(aiAgent) }})
		}
	case aiName:
		m.exists = false
		m.input = textinput.New()
		m.input.Prompt = ""
		m.input.SetValue("feat/")
		m.input.CursorEnd()
		return m.input.Focus()
	case aiAgent:
		last := agents.Last(m.e)
		for _, a := range agents.Installed() {
			it := aiItem{a.Name, a.Command(), func() tea.Cmd { return m.pickAgent(a) }}
			if a.Bin == last {
				m.items = append([]aiItem{it}, m.items...)
			} else {
				m.items = append(m.items, it)
			}
		}
		m.items = append(m.items, aiItem{"Só o terminal", "sem agente", func() tea.Cmd { return m.pickAgent(agents.Agent{}) }})
	}
	return nil
}

func (m *aiModel) pickProject(p agents.Project) tea.Cmd {
	m.project, m.bases, m.base = p, p.Bases(m.e), 0
	return m.next(aiWhere)
}

func (m *aiModel) whereItems() {
	m.branch, m.worktree = "", agents.Worktree{}
	list, err := m.project.Worktrees(m.e)
	if err != nil {
		m.flash = err.Error()
		return
	}
	if len(m.bases) > 0 {
		m.items = append(m.items,
			aiItem{"Nova worktree", "uma branch nova, em uma pasta separada", func() tea.Cmd { return m.next(aiName) }},
			aiItem{"Worktree de uma branch que já existe", "", func() tea.Cmd { return m.next(aiBranches) }})
	}
	open := map[string]string{}
	if agents.InLimux() {
		open = agents.OpenDirs(m.e)
	}
	for _, w := range list {
		it := aiItem{"Continuar em " + w.Branch, m.e.Short(w.Dir), func() tea.Cmd { m.worktree = w; return m.next(aiAgent) }}
		if w.Branch == "" {
			it.label = "Continuar em " + m.e.Short(w.Dir)
		}
		if w.Main {
			it.label = "Direto na pasta do projeto"
			it.note = "branch " + w.Branch
		}
		if ref, ok := open[w.Dir]; ok {
			it.note = "já aberta"
			it.pick = func() tea.Cmd {
				return m.work(func(e *core.Env) (agents.Worktree, error) { return w, agents.Select(e, ref) })
			}
		}
		m.items = append(m.items, it)
	}
}

// dir é a pasta em que se vai trabalhar, ou a do projeto, se ela ainda não existe.
func (m *aiModel) dir() string {
	if m.worktree.Dir != "" {
		return m.worktree.Dir
	}
	return m.project.Dir
}

func (m *aiModel) pickAgent(a agents.Agent) tea.Cmd {
	m.agent = a
	// Cópias: a tela continua lendo o modelo enquanto isto roda.
	p, w, branch, setup, base := m.project, m.worktree, m.branch, m.setup, ""
	if len(m.bases) > 0 {
		base = m.bases[m.base]
	}
	return m.work(func(e *core.Env) (agents.Worktree, error) {
		if a.Bin != "" && !e.DryRun {
			agents.Remember(e, a.Bin)
		}
		if branch != "" {
			var err error
			if w, err = p.Create(e, branch, base); err != nil {
				return w, err
			}
		}
		if e.DryRun || !agents.InLimux() {
			return w, nil
		}
		cmd := ""
		if setup {
			cmd = agents.Setup(e, w.Dir)
		}
		return w, agents.Open(e, p, w, a.Command(), cmd)
	})
}

// work executa sem travar a tela.
func (m *aiModel) work(do func(e *core.Env) (agents.Worktree, error)) tea.Cmd {
	m.next(aiWork)
	base := m.e
	return func() tea.Msg {
		var out strings.Builder
		e := base.With(base.Ctx, &out, base.DryRun)
		defer e.Close()
		w, err := do(e)
		return aiDone{strings.TrimSpace(out.String()), w, err}
	}
}

func (m *aiModel) visible() []aiItem {
	var out []aiItem
	for _, it := range m.items {
		if strings.Contains(strings.ToLower(it.label), strings.ToLower(m.filter)) {
			out = append(out, it)
		}
	}
	return out
}

func (m *aiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd
	case aiDone:
		m.log = clean(msg.log)
		if msg.err == nil {
			m.worktree, m.done = msg.worktree, true
			return m, tea.Quit
		}
		m.step, m.err = aiError, msg.err
	case tea.PasteMsg:
		if m.step == aiName {
			return m, m.edit(msg)
		}
	case tea.MouseClickMsg:
		if top, list := m.window(); msg.Button == tea.MouseLeft && msg.Y >= aiListTop && msg.Y < aiListTop+len(list) {
			m.cursor = top + msg.Y - aiListTop
			return m, list[msg.Y-aiListTop].pick()
		}
	case tea.MouseWheelMsg:
		if msg.Button == tea.MouseWheelUp {
			m.move(-1)
		} else {
			m.move(1)
		}
	case tea.KeyPressMsg:
		return m, m.key(msg)
	}
	return m, nil
}

func (m *aiModel) move(d int) { m.cursor = max(0, min(len(m.visible())-1, m.cursor+d)) }

func (m *aiModel) key(msg tea.KeyPressMsg) tea.Cmd {
	k := msg.String()
	if k == "ctrl+c" {
		m.err = nil
		return tea.Quit
	}
	switch m.step {
	case aiWork:
		return nil
	case aiError:
		if k == "esc" || k == "enter" {
			// Recomeça do projeto: a worktree pode já ter sido criada.
			m.err, m.trail = nil, []aiStep{aiProject}
			return m.show(aiWhere)
		}
		return nil
	case aiName:
		return m.nameKey(msg, k)
	}
	switch k {
	case "esc":
		if m.filter != "" {
			m.filter, m.cursor = "", 0
			return nil
		}
		return m.back()
	case "up", "ctrl+p":
		m.move(-1)
	case "down", "ctrl+n":
		m.move(1)
	case "pgup":
		m.move(-10)
	case "pgdown":
		m.move(10)
	case "tab":
		if m.step == aiAgent {
			m.setup = !m.setup
		}
	case "enter":
		if v := m.visible(); m.cursor < len(v) {
			return v[m.cursor].pick()
		}
	case "backspace":
		if r := []rune(m.filter); len(r) > 0 {
			m.filter, m.cursor = string(r[:len(r)-1]), 0
		}
	default:
		if msg.Text != "" {
			m.filter, m.cursor = m.filter+msg.Text, 0
		}
	}
	return nil
}

func (m *aiModel) nameKey(msg tea.KeyPressMsg, k string) tea.Cmd {
	m.flash = ""
	switch k {
	case "esc":
		return m.back()
	case "tab":
		if len(m.bases) > 0 {
			m.base = (m.base + 1) % len(m.bases)
		}
		return nil
	case "enter":
		m.branch = agents.BranchName(m.input.Value())
		if m.branch == "" {
			m.flash = "Escreva o nome da tarefa, por exemplo: feat/validar telefone"
			return nil
		}
		return m.next(aiAgent)
	}
	return m.edit(msg)
}

func (m *aiModel) edit(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	b := agents.BranchName(m.input.Value())
	m.exists = b != "" && m.project.Exists(m.e, b)
	return cmd
}

// aiListTop é a linha em que as listas começam.
const aiListTop = 4

// window é a parte da lista que cabe na tela.
func (m *aiModel) window() (int, []aiItem) {
	v := m.visible()
	height := max(3, m.h-aiListTop-5)
	top := max(0, min(m.cursor-height/2, len(v)-height))
	return top, v[top:min(len(v), top+height)]
}

func (m *aiModel) View() tea.View {
	v := tea.NewView("")
	v.AltScreen, v.MouseMode, v.WindowTitle = true, tea.MouseModeCellMotion, "Nova tarefa"
	if m.w == 0 {
		return v
	}
	width := max(10, m.w-2)
	var lines []string
	add := func(s string) { lines = append(lines, " "+ansi.Truncate(s, width, "…")) }
	wrap := func(style lipgloss.Style, s string) {
		for _, l := range strings.Split(ansi.Wrap(s, width, " "), "\n") {
			add(style.Render(l))
		}
	}

	head := title.Render("Nova tarefa")
	if m.step != aiProject && m.project.Name != "" {
		head += dim.Render(" › ") + m.project.Name
		switch {
		case m.branch != "" && m.step != aiName:
			head += dim.Render(" › ") + m.branch
		case m.worktree.Branch != "":
			head += dim.Render(" › ") + m.worktree.Branch
		}
	}
	add(head)
	add("")

	hint := "↑↓ escolher   digite: filtrar   enter: seguir   esc: voltar"
	switch m.step {
	case aiWork:
		add(m.spin.View() + " preparando")
		hint = ""
	case aiError:
		add(red.Bold(true).Render("Não deu certo"))
		add("")
		wrap(red, m.err.Error())
		if m.log != "" {
			add("")
			wrap(dim, m.log)
		}
		hint = "enter voltar"
	case aiName:
		add(bold.Render("O que você vai fazer?"))
		add("")
		add("> " + m.input.View())
		add("")
		if b := agents.BranchName(m.input.Value()); b != "" {
			add(dim.Render("branch  ") + b)
			add(dim.Render("pasta   ") + m.e.Short(m.project.WorktreeDir(m.e, b)))
			if m.exists {
				add(orange.Render("essa branch já existe: a worktree vai continuar nela"))
			} else {
				add(dim.Render("a partir de  ") + m.bases[m.base])
			}
		}
		hint = "enter: seguir   esc: voltar"
		if len(m.bases) > 1 {
			hint = "tab: mudar o ponto de partida   enter: seguir   esc: voltar"
		}
	default:
		add(bold.Render(map[aiStep]string{aiProject: "Qual projeto?", aiWhere: "Onde trabalhar?",
			aiBranches: "Qual branch?", aiAgent: "Qual agente?"}[m.step]))
		if m.filter != "" {
			add("filtro: " + m.filter + "▏")
		} else {
			add("")
		}
		top, list := m.window()
		for i, it := range list {
			if top+i == m.cursor {
				line := "> " + it.label
				if it.note != "" {
					line += "  " + it.note
				}
				add(active.Render(line))
			} else {
				add("  " + it.label + dim.Render("  "+it.note))
			}
		}
		switch {
		case len(list) > 0:
		case m.filter != "":
			add(dim.Render("Nada encontrado."))
		case m.step == aiProject:
			add(dim.Render("Nenhum repositório Git em ~/Dev."))
		default:
			add(dim.Render("Nada por aqui."))
		}
		if m.step == aiAgent {
			if s := agents.Setup(m.e, m.dir()); s != "" || m.branch != "" {
				m.setupLine(add)
				hint = "↑↓ escolher   tab: dependências   enter: abrir   esc: voltar"
			}
		}
		if m.step == aiProject {
			hint = "↑↓ escolher   digite: filtrar   enter: seguir   esc: sair"
		}
	}
	if m.flash != "" {
		add("")
		wrap(orange, m.flash)
	}
	if len(lines) > m.h-1 {
		lines = lines[:max(0, m.h-1)]
	}
	for len(lines) < m.h-1 {
		lines = append(lines, "")
	}
	add(dim.Render(hint))
	v.SetContent(strings.Join(lines, "\n"))
	return v
}

func (m *aiModel) setupLine(add func(string)) {
	box := "[ ]"
	if m.setup {
		box = green.Render("[✓]")
	}
	add("")
	add(box + " instalar as dependências que faltarem, em um painel ao lado")
}
