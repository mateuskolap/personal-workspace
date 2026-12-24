// Package tui é a interface do ws no terminal, com teclado e mouse.
package tui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"

	"github.com/mateuskolap/personal-workspace/internal/core"
	"github.com/mateuskolap/personal-workspace/internal/modules"
)

// Itens fixos do menu, antes dos módulos.
const (
	pageHome = iota
	pageSync
	pageDoctor
	firstModule
)

// mode diz o que ocupa o painel da direita.
type mode int

const (
	modePage    mode = iota // a página do item selecionado
	modeChoices             // lista de opções de uma ação
	modeFields              // perguntas antes da execução
	modeConfirm             // resumo ou aviso, esperando confirmação
	modeRun                 // execução em andamento ou terminada
)

type (
	statusMsg struct {
		id     string
		status modules.Status
	}
	doctorMsg  []modules.Finding
	pendingMsg struct {
		items []modules.SyncItem
		files []string
		err   error
	}
	choicesMsg struct {
		choices []modules.Choice
		err     error
	}
	planMsg struct {
		text    string
		changes int
		sudo    bool
		err     error
	}
	logMsg    string
	stepMsg   string
	doneMsg   struct{ results []modules.Result }
	sudoMsg   struct{ err error }
	outputMsg struct{ err error }
)

// job é o que vai ser executado: uma ação de um módulo ou várias de uma vez.
type job struct {
	title  string
	mods   []*modules.Module
	action *modules.Action // ação de um só módulo
	batch  string          // ou a mesma ação em vários
	args   []string
	custom func(e *core.Env) error // sincronização e commit
	fields []modules.Field
}

type zone struct {
	x1, x2, y int
	do        func() tea.Cmd
}

type model struct {
	ctx    context.Context
	e      *core.Env
	all    []*modules.Module // na ordem de instalação
	groups []modules.Group
	menu   []*modules.Module // na ordem do menu, por categoria
	send   func(tea.Msg)

	w, h     int
	cursor   int
	mode     mode
	statuses map[string]modules.Status
	loading  map[string]bool
	marked   map[string]bool
	flash    string

	findings []modules.Finding
	doctorOn bool

	items      []modules.SyncItem
	files      []string
	syncErr    error
	syncCursor int
	syncOn     bool

	job       job
	choices   []modules.Choice
	initial   map[string]bool
	choice    int
	filter    string
	filtering bool
	inputs    []textinput.Model
	focus     int
	plan      planMsg
	planning  bool
	typed     textinput.Model
	running   bool
	step      string
	log       strings.Builder
	results   []modules.Result
	cancel    context.CancelFunc

	view  viewport.Model
	spin  spinner.Model
	zones []zone
}

// Run abre a interface.
func Run(ctx context.Context, e *core.Env) error {
	m := newModel(ctx, e, modules.All())
	p := tea.NewProgram(m, tea.WithContext(ctx))
	m.send = p.Send
	_, err := p.Run()
	if m.cancel != nil {
		m.cancel()
	}
	return err
}

func newModel(ctx context.Context, e *core.Env, all []*modules.Module) *model {
	groups := modules.Groups(all)
	var menu []*modules.Module
	for _, g := range groups {
		menu = append(menu, g.Modules...)
	}
	return &model{
		ctx: ctx, e: e, all: all, groups: groups, menu: menu, send: func(tea.Msg) {},
		statuses: map[string]modules.Status{}, loading: map[string]bool{}, marked: map[string]bool{},
		view: viewport.New(), spin: spinner.New(spinner.WithSpinner(spinner.MiniDot)),
	}
}

func (m *model) Init() tea.Cmd { return tea.Batch(m.spin.Tick, m.refresh()) }

// refresh recalcula a situação dos módulos pedidos, ou de todos.
func (m *model) refresh(ids ...string) tea.Cmd {
	var cmds []tea.Cmd
	e := m.e
	for _, mod := range m.all {
		if len(ids) > 0 && !has(ids, mod.ID) {
			continue
		}
		m.loading[mod.ID] = true
		cmds = append(cmds, func() tea.Msg { return statusMsg{mod.ID, mod.Check(e)} })
	}
	return tea.Batch(cmds...)
}

func (m *model) loadPage() tea.Cmd {
	e := m.e
	switch m.cursor {
	case pageDoctor:
		m.doctorOn = true
		return func() tea.Msg { return doctorMsg(modules.Doctor(e)) }
	case pageSync:
		m.syncOn = true
		return func() tea.Msg {
			items, err := modules.Pending(e, m.all)
			return pendingMsg{items, e.GitPending(), err}
		}
	}
	return nil
}

func (m *model) state(mod *modules.Module) modules.State { return m.statuses[mod.ID].State }

// needsInstall diz se a ação só faz sentido com o módulo instalado. Dados de
// banco continuam existindo depois que o contêiner é removido.
func (m *model) needsInstall(mod *modules.Module, a *modules.Action) bool {
	_, known := m.statuses[mod.ID]
	return known && m.state(mod) == modules.Missing && a.ID != modules.Install && a.TypeToConfirm == ""
}

func (m *model) module() *modules.Module {
	if m.cursor < firstModule {
		return nil
	}
	return m.menu[m.cursor-firstModule]
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		m.resize()
	case tea.KeyPressMsg:
		return m, m.key(msg)
	case tea.PasteMsg:
		return m, m.typing(msg)
	case tea.MouseClickMsg:
		if msg.Button == tea.MouseLeft {
			for _, z := range m.zones {
				if msg.Y == z.y && msg.X >= z.x1 && msg.X < z.x2 {
					return m, z.do()
				}
			}
		}
	case tea.MouseWheelMsg:
		return m, m.wheel(msg)
	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd
	case statusMsg:
		m.statuses[msg.id] = msg.status
		delete(m.loading, msg.id)
	case doctorMsg:
		m.findings, m.doctorOn = msg, false
	case pendingMsg:
		m.items, m.files, m.syncErr, m.syncOn = msg.items, msg.files, msg.err, false
		m.syncCursor = max(0, min(m.syncCursor, len(m.items)-1))
		m.showDiff()
	case choicesMsg:
		return m, m.gotChoices(msg)
	case planMsg:
		m.plan, m.planning = msg, false
		m.view.SetContent(m.planText())
		m.view.GotoTop()
	case sudoMsg:
		if msg.err != nil {
			m.mode, m.flash = modePage, "O sudo não aceitou a senha; nada foi feito."
			return m, nil
		}
		return m, m.execute()
	case outputMsg:
		m.mode = modePage
		if msg.err != nil {
			m.flash = "O comando terminou com erro: " + msg.err.Error()
		}
		return m, tea.Batch(m.refresh(), m.loadPage())
	case stepMsg:
		m.step = string(msg)
	case logMsg:
		m.log.WriteString(string(msg))
		m.setLog()
	case doneMsg:
		m.running, m.results, m.cancel = false, msg.results, nil
		m.resize()
		m.setLog()
		return m, m.refresh()
	}
	return m, nil
}

// ---- teclado e mouse ----

func (m *model) key(msg tea.KeyPressMsg) tea.Cmd {
	k := msg.String()
	if k == "ctrl+c" {
		if m.running {
			return m.stop()
		}
		return tea.Quit
	}
	switch m.mode {
	case modeChoices:
		return m.choicesKey(msg, k)
	case modeFields:
		return m.fieldsKey(msg, k)
	case modeConfirm:
		return m.confirmKey(msg, k)
	case modeRun:
		return m.runKey(msg, k)
	}
	m.flash = ""
	switch k {
	case "q", "esc":
		return tea.Quit
	case "up", "k":
		return m.goTo(m.cursor - 1)
	case "down", "j":
		return m.goTo(m.cursor + 1)
	case "home", "g":
		return m.goTo(0)
	case "f5":
		fresh := *m.e // cópia: as verificações em andamento usam a anterior
		fresh.Fresh = true
		m.e = &fresh
		return tea.Batch(m.refresh(), m.loadPage())
	case "pgup", "pgdown", "ctrl+u", "ctrl+d":
		return m.scroll(msg)
	}
	switch m.cursor {
	case pageHome:
		return m.homeKey(k)
	case pageSync:
		return m.syncKey(k)
	case pageDoctor:
		return nil
	}
	mod := m.module()
	if k == "space" {
		m.toggleMark(mod.ID)
		return nil
	}
	for i := range mod.Actions {
		if mod.Actions[i].Key == k {
			return m.begin(mod, &mod.Actions[i])
		}
	}
	return nil
}

func (m *model) goTo(i int) tea.Cmd {
	if i < 0 || i >= firstModule+len(m.menu) || i == m.cursor {
		return nil
	}
	m.cursor = i
	return m.loadPage()
}

func (m *model) toggleMark(id string) {
	if m.marked[id] {
		delete(m.marked, id)
	} else {
		m.marked[id] = true
	}
}

func (m *model) homeKey(k string) tea.Cmd {
	switch k {
	case "a":
		for _, mod := range m.all {
			if s, ok := m.statuses[mod.ID]; ok && s.State != modules.Installed && !mod.Optional {
				m.marked[mod.ID] = true
			}
		}
	case "n":
		m.marked = map[string]bool{}
	case "enter", "i":
		var ids []string
		for _, mod := range m.all {
			if m.marked[mod.ID] {
				ids = append(ids, mod.ID)
			}
		}
		if len(ids) == 0 {
			m.flash = "Marque os módulos com espaço, ou tecle a para marcar o que falta."
			return nil
		}
		mods, err := modules.Order(m.all, ids, m.state)
		if err != nil {
			m.flash = err.Error()
			return nil
		}
		return m.batch(modules.Install, "Instalar", mods)
	case "u":
		var mods []*modules.Module
		for _, mod := range m.all {
			if m.statuses[mod.ID].Update != "" {
				mods = append(mods, mod)
			}
		}
		if len(mods) == 0 {
			m.flash = "Nada para atualizar."
			return nil
		}
		return m.batch(modules.Update, "Atualizar", mods)
	}
	return nil
}

func (m *model) syncKey(k string) tea.Cmd {
	switch k {
	case "tab", "right", "l":
		if len(m.items) > 0 {
			m.syncCursor = (m.syncCursor + 1) % len(m.items)
			m.showDiff()
		}
	case "shift+tab", "left", "h":
		if len(m.items) > 0 {
			m.syncCursor = (m.syncCursor + len(m.items) - 1) % len(m.items)
			m.showDiff()
		}
	case "s", "a":
		if len(m.items) == 0 {
			return nil
		}
		it := m.items[m.syncCursor]
		title, do := "Salvar no repositório: ", (*core.Env).SaveConfig
		if k == "a" {
			title, do = "Aplicar nesta máquina: ", (*core.Env).ApplyConfig
		}
		m.job = job{title: title + it.Module.Name + ", " + it.File.Name, custom: func(e *core.Env) error { return do(e, it.File) }}
		return m.prepare()
	case "c", "p":
		if len(m.files) == 0 {
			m.flash = "Não há configuração nova para gravar. Salve alguma com s."
			return nil
		}
		push := k == "p"
		title := "Gravar no Git"
		if push {
			title = "Gravar no Git e enviar para o GitHub"
		}
		m.job = job{title: title,
			fields: []modules.Field{{Key: "commit", Label: "Mensagem", Default: modules.CommitMessage(m.files)}},
			custom: func(e *core.Env) error { return modules.Commit(e, e.Answers["commit"], push) }}
		return m.askFields()
	}
	return nil
}

func (m *model) scroll(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	m.view, cmd = m.view.Update(msg)
	return cmd
}

func (m *model) wheel(msg tea.MouseWheelMsg) tea.Cmd {
	d := 1
	if msg.Button == tea.MouseWheelUp {
		d = -1
	}
	switch {
	case m.mode == modeChoices:
		m.moveChoice(d)
	case m.mode == modePage && (msg.X < sidebarWidth || m.cursor != pageSync):
		return m.goTo(m.cursor + d)
	default:
		return m.scroll(msg)
	}
	return nil
}

// ---- preparar uma ação: opções, perguntas, resumo, execução ----

func (m *model) begin(mod *modules.Module, a *modules.Action) tea.Cmd {
	if m.needsInstall(mod, a) {
		m.flash = "Instale primeiro, com i."
		return nil
	}
	m.job = job{title: mod.Name + ": " + a.Label, mods: []*modules.Module{mod}, action: a}
	if a.ID == modules.Install {
		// Inclui o que o módulo precisa e ainda não está instalado.
		if mods, err := modules.Order(m.all, []string{mod.ID}, m.state); err == nil {
			m.job.mods = mods
		}
	}
	if a.Choices == nil {
		return m.askFields()
	}
	m.mode, m.choices, m.choice, m.filter, m.filtering = modeChoices, nil, 0, "", false
	e := m.e
	return func() tea.Msg {
		c, err := a.Choices(e)
		return choicesMsg{c, err}
	}
}

func (m *model) batch(action, title string, mods []*modules.Module) tea.Cmd {
	names := make([]string, len(mods))
	for i, mod := range mods {
		names[i] = mod.Name
	}
	m.job = job{title: title + ": " + strings.Join(names, ", "), mods: mods, batch: action}
	return m.askFields()
}

func (m *model) gotChoices(msg choicesMsg) tea.Cmd {
	if m.mode != modeChoices {
		return nil
	}
	if msg.err != nil {
		m.mode, m.flash = modePage, msg.err.Error()
		return nil
	}
	m.choices, m.initial = msg.choices, map[string]bool{}
	for i, c := range m.choices {
		m.initial[c.Value] = c.On
		if strings.Contains(c.Label, "(atual)") {
			m.choice = i
		}
	}
	return nil
}

// visible devolve os índices das opções que passam pelo filtro.
func (m *model) visible() []int {
	var out []int
	for i, c := range m.choices {
		if m.filter == "" || strings.Contains(strings.ToLower(c.Label), strings.ToLower(m.filter)) {
			out = append(out, i)
		}
	}
	return out
}

func (m *model) moveChoice(d int) {
	v := m.visible()
	if len(v) == 0 {
		return
	}
	pos := 0
	for i, x := range v {
		if x == m.choice {
			pos = i
		}
	}
	m.choice = v[max(0, min(len(v)-1, pos+d))]
}

func (m *model) choicesKey(msg tea.KeyPressMsg, k string) tea.Cmd {
	if m.filtering {
		switch k {
		case "enter", "down", "up":
			m.filtering = false
			return nil
		case "esc":
			m.filter, m.filtering = "", false
		case "backspace":
			if r := []rune(m.filter); len(r) > 0 {
				m.filter = string(r[:len(r)-1])
			}
		default:
			m.filter += msg.Text
		}
		if v := m.visible(); len(v) > 0 && !hasInt(v, m.choice) {
			m.choice = v[0]
		}
		return nil
	}
	switch k {
	case "esc", "q":
		m.mode = modePage
	case "/":
		m.filtering = true
	case "up", "k":
		m.moveChoice(-1)
	case "down", "j":
		m.moveChoice(1)
	case "pgup":
		m.moveChoice(-10)
	case "pgdown":
		m.moveChoice(10)
	case "space":
		if m.job.action.Multi && m.choice < len(m.choices) {
			m.choices[m.choice].On = !m.choices[m.choice].On
		}
	case "enter":
		return m.choose()
	}
	return nil
}

// choose monta os argumentos. Na lista de marcar, vale a diferença: o que foi
// marcado entra, o que foi desmarcado vai com "-". Instalar um módulo que não
// está completo repete também o que já estava marcado.
func (m *model) choose() tea.Cmd {
	if len(m.choices) == 0 || len(m.visible()) == 0 {
		return nil
	}
	a := m.job.action
	m.job.args = nil
	if !a.Multi {
		m.job.args = []string{m.choices[m.choice].Value}
		return m.askFields()
	}
	state := m.state(m.job.mods[len(m.job.mods)-1])
	repeat := a.ID == modules.Install && state != modules.Installed
	for _, c := range m.choices {
		was := m.initial[c.Value]
		switch {
		case c.On && (!was || repeat):
			m.job.args = append(m.job.args, c.Value)
		case !c.On && was && state != modules.Missing:
			m.job.args = append(m.job.args, "-"+c.Value)
		}
	}
	if len(m.job.args) == 0 {
		m.mode, m.flash = modePage, "Nada mudou."
		return nil
	}
	return m.askFields()
}

func (m *model) askFields() tea.Cmd {
	fields := m.job.fields
	switch {
	case m.job.batch != "":
		for _, mod := range m.job.mods {
			if a := mod.Action(m.job.batch); a != nil && a.Fields != nil {
				fields = append(fields, a.Fields(m.e, nil)...)
			}
		}
	case m.job.action != nil && !m.job.action.Interactive: // as interativas perguntam no terminal
		for _, mod := range m.job.mods {
			a := m.job.action
			if mod != m.job.mods[len(m.job.mods)-1] {
				a = mod.Action(a.ID) // dependência
			}
			if a != nil && a.Fields != nil {
				fields = append(fields, a.Fields(m.e, m.job.args)...)
			}
		}
	}
	m.job.fields = fields
	if len(fields) == 0 {
		return m.prepare()
	}
	m.mode, m.inputs, m.focus = modeFields, nil, 0
	for _, f := range fields {
		in := textinput.New()
		in.Prompt = ""
		in.SetValue(f.Default)
		in.SetWidth(max(20, m.w-sidebarWidth-8))
		m.inputs = append(m.inputs, in)
	}
	return m.inputs[0].Focus()
}

func (m *model) fieldsKey(msg tea.KeyPressMsg, k string) tea.Cmd {
	move := func(d int) tea.Cmd {
		m.inputs[m.focus].Blur()
		m.focus = (m.focus + d + len(m.inputs)) % len(m.inputs)
		return m.inputs[m.focus].Focus()
	}
	switch k {
	case "esc":
		m.mode = modePage
		return nil
	case "tab", "down":
		return move(1)
	case "shift+tab", "up":
		return move(-1)
	case "enter":
		if m.focus < len(m.inputs)-1 {
			return move(1)
		}
		return m.prepare()
	}
	return m.typing(msg)
}

func (m *model) typing(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	switch {
	case m.mode == modeFields:
		m.inputs[m.focus], cmd = m.inputs[m.focus].Update(msg)
	case m.mode == modeConfirm && m.typeWord() != "":
		m.typed, cmd = m.typed.Update(msg)
	}
	return cmd
}

func (m *model) typeWord() string {
	if m.job.action == nil {
		return ""
	}
	return m.job.action.TypeToConfirm
}

func (m *model) answers() map[string]string {
	a := map[string]string{}
	for i, f := range m.job.fields {
		if i < len(m.inputs) {
			a[f.Key] = strings.TrimSpace(m.inputs[i].Value())
		}
	}
	return a
}

// prepare simula a execução e mostra o resumo. Ações rápidas vão direto.
func (m *model) prepare() tea.Cmd {
	a := m.job.action
	if a != nil && a.Interactive {
		args := append([]string{m.job.mods[len(m.job.mods)-1].ID, a.ID}, m.job.args...)
		return m.external(args)
	}
	if a != nil && a.Quick {
		return m.execute()
	}
	m.mode, m.planning, m.plan = modeConfirm, true, planMsg{}
	m.resize()
	m.view.SetContent("")
	var focus tea.Cmd
	if m.typeWord() != "" {
		m.typed = textinput.New()
		m.typed.Prompt = ""
		focus = m.typed.Focus()
	}
	j, answers, base := m.job, m.answers(), m.e
	return tea.Batch(focus, func() tea.Msg {
		var out strings.Builder
		e := base.With(m.ctx, &out, true)
		e.NoPrompt = true
		e.Answers = answers
		defer e.Close()
		var err error
		for _, r := range j.run(e, nil) {
			if r.Err != nil {
				err = r.Err
			}
		}
		return planMsg{strings.TrimSpace(out.String()), e.Changes(), e.UsedSudo(), err}
	})
}

// run executa o trabalho em um Env, de verdade ou em simulação.
func (j job) run(e *core.Env, started func(*modules.Module)) []modules.Result {
	if j.custom != nil {
		err := j.custom(e)
		if err != nil {
			e.Log("✗ %s", modules.OneLine(err))
		}
		return []modules.Result{{Err: err, Changes: e.Changes()}}
	}
	if j.batch != "" {
		return modules.RunMany(e, j.mods, j.batch, started)
	}
	target := j.mods[len(j.mods)-1]
	results := modules.RunMany(e, j.mods[:len(j.mods)-1], modules.Install, started)
	for _, r := range results {
		if r.Err != nil {
			return append(results, modules.Result{Module: target, Err: fmt.Errorf("depende de %s, que falhou", r.Module.Name)})
		}
	}
	if started != nil {
		started(target)
	}
	e.Log("\n── %s", j.title)
	before := e.Changes()
	err := j.action.Run(e, j.args)
	if err != nil {
		e.Log("✗ %s", modules.OneLine(err))
	}
	return append(results, modules.Result{Module: target, Err: err, Changes: e.Changes() - before})
}

func (m *model) confirmKey(msg tea.KeyPressMsg, k string) tea.Cmd {
	switch k {
	case "esc":
		m.mode = modePage
		return nil
	case "enter":
		return m.accept()
	case "pgup", "pgdown", "up", "down":
		return m.scroll(msg)
	}
	if m.typeWord() != "" {
		return m.typing(msg)
	}
	if k == "q" || k == "n" {
		m.mode = modePage
	}
	return nil
}

// canRun diz se o resumo permite continuar. Em vários módulos, a falha de um
// não impede os outros.
func (m *model) canRun() bool {
	return m.plan.changes > 0 && (m.plan.err == nil || m.job.batch != "")
}

func (m *model) accept() tea.Cmd {
	if m.planning {
		return nil
	}
	if !m.canRun() {
		m.mode = modePage
		return nil
	}
	if w := m.typeWord(); w != "" && m.typed.Value() != w {
		m.flash = fmt.Sprintf("Digite %q para confirmar.", w)
		return nil
	}
	m.flash = ""
	if m.plan.sudo && os.Geteuid() != 0 && exec.Command("sudo", "-n", "-v").Run() != nil {
		// O próprio sudo pede a senha; o ws nunca a vê.
		return tea.ExecProcess(exec.Command("sudo", "-v"), func(err error) tea.Msg { return sudoMsg{err} })
	}
	return m.execute()
}

func (m *model) execute() tea.Cmd {
	ctx, cancel := context.WithCancel(m.ctx)
	m.mode, m.running, m.cancel, m.step, m.results = modeRun, true, cancel, m.job.title, nil
	m.log.Reset()
	m.resize()
	m.setLog()
	j, answers, base := m.job, m.answers(), m.e
	sudo := m.plan.sudo && (j.action == nil || !j.action.Quick)
	return func() tea.Msg {
		defer cancel()
		w := &logWriter{send: m.send}
		file, err := base.LogFile()
		if err != nil {
			return doneMsg{[]modules.Result{{Err: err}}}
		}
		defer file.Close()
		w.file = file
		e := base.With(ctx, w, false)
		e.NoPrompt, e.Answers = true, answers
		defer e.Close()
		defer keepSudo(ctx, sudo)()
		return doneMsg{j.run(e, func(mod *modules.Module) { m.send(stepMsg(mod.Name)) })}
	}
}

func (m *model) stop() tea.Cmd {
	if m.cancel != nil {
		m.cancel()
		m.step = "Cancelando depois da etapa atual"
	}
	return nil
}

func (m *model) runKey(msg tea.KeyPressMsg, k string) tea.Cmd {
	if m.running {
		if k == "esc" {
			return m.stop()
		}
		return m.scroll(msg)
	}
	switch k {
	case "esc", "enter", "q":
		return m.closeRun()
	case "r":
		return m.retry()
	}
	return m.scroll(msg)
}

func (m *model) closeRun() tea.Cmd {
	m.mode, m.marked = modePage, map[string]bool{}
	m.resize()
	return m.loadPage()
}

func (m *model) failed() []*modules.Module {
	var out []*modules.Module
	for _, r := range m.results {
		if r.Err != nil && r.Module != nil {
			out = append(out, r.Module)
		}
	}
	return out
}

// retry repete só o que falhou.
func (m *model) retry() tea.Cmd {
	bad := m.failed()
	if len(bad) == 0 {
		return nil
	}
	if m.job.batch != "" {
		m.job.mods = bad
	}
	return m.prepare()
}

// external roda o próprio ws no terminal inteiro, para logins e logs.
func (m *model) external(args []string) tea.Cmd {
	self, err := os.Executable()
	if err != nil {
		m.flash = err.Error()
		return nil
	}
	script := `clear; "$@"; code=$?; printf '\nEnter para voltar ao ws '; read -r _; exit $code`
	return tea.ExecProcess(exec.Command("sh", append([]string{"-c", script, "ws", self}, args...)...),
		func(err error) tea.Msg { return outputMsg{err} })
}

func has(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func hasInt(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
