package tui

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/mateuskolap/personal-workspace/internal/core"
	"github.com/mateuskolap/personal-workspace/internal/modules"
)

const (
	sidebarWidth = 28
	minWidth     = 70
	minHeight    = 16
)

// Cores do Aura Dracula Spirit.
var (
	purple = lipgloss.NewStyle().Foreground(lipgloss.Color("#a277ff"))
	green  = lipgloss.NewStyle().Foreground(lipgloss.Color("#61ffca"))
	orange = lipgloss.NewStyle().Foreground(lipgloss.Color("#ffca85"))
	red    = lipgloss.NewStyle().Foreground(lipgloss.Color("#ff6767"))
	dim    = lipgloss.NewStyle().Foreground(lipgloss.Color("#8a8494"))
	bold   = lipgloss.NewStyle().Bold(true)
	title  = purple.Bold(true)
	active = lipgloss.NewStyle().Background(lipgloss.Color("#3d375e")).Foreground(lipgloss.Color("#edecee")).Bold(true)
)

// page monta o painel da direita linha a linha e registra o que é clicável.
type page struct {
	m     *model
	lines []string
	width int
}

func (p *page) add(format string, a ...any) {
	p.lines = append(p.lines, ansi.Truncate(fmt.Sprintf(format, a...), p.width, "…"))
}

func (p *page) wrap(style lipgloss.Style, s string) {
	for _, l := range strings.Split(ansi.Wrap(s, p.width, " "), "\n") {
		p.lines = append(p.lines, style.Render(l))
	}
}

func (p *page) click(do func() tea.Cmd) {
	p.m.zones = append(p.m.zones, zone{sidebarWidth + 2, p.m.w, len(p.lines) + 1, do})
}

// buttons escreve ações em linha, quebrando quando não cabem.
func (p *page) buttons(list []button) {
	line, x := "", 0
	flush := func() {
		if line != "" {
			p.lines = append(p.lines, ansi.Truncate(line, p.width, ""))
		}
		line, x = "", 0
	}
	for _, b := range list {
		text := "[" + b.key + "] " + b.label
		w := lipgloss.Width(text)
		if x > 0 && x+w > p.width {
			flush()
		}
		p.m.zones = append(p.m.zones, zone{sidebarWidth + 2 + x, sidebarWidth + 2 + x + w, len(p.lines) + 1, b.do})
		line += purple.Render("["+b.key+"]") + " " + b.label + "   "
		x += w + 3
	}
	flush()
}

type button struct {
	key, label string
	do         func() tea.Cmd
}

func (m *model) press(k string) func() tea.Cmd {
	return func() tea.Cmd {
		switch k {
		case "enter":
			return m.key(tea.KeyPressMsg{Code: tea.KeyEnter})
		case "esc":
			return m.key(tea.KeyPressMsg{Code: tea.KeyEscape})
		case "tab":
			return m.key(tea.KeyPressMsg{Code: tea.KeyTab})
		case "espaço":
			return m.key(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
		}
		r := []rune(k)[0]
		return m.key(tea.KeyPressMsg{Code: r, Text: k})
	}
}

func (m *model) View() tea.View {
	v := tea.NewView("")
	v.AltScreen, v.MouseMode, v.WindowTitle = true, tea.MouseModeCellMotion, "ws"
	m.zones = nil
	if m.w == 0 {
		return v
	}
	if m.w < minWidth || m.h < minHeight {
		v.SetContent(fmt.Sprintf("A janela é pequena demais (%dx%d).\nO ws precisa de pelo menos %dx%d.\nq para sair.", m.w, m.h, minWidth, minHeight))
		return v
	}
	side := m.sidebar()
	p := &page{m: m, width: m.w - sidebarWidth - 3}
	switch m.mode {
	case modeChoices:
		m.choicesPage(p)
	case modeFields:
		m.fieldsPage(p)
	case modeConfirm:
		m.confirmPage(p)
	case modeRun:
		m.runPage(p)
	default:
		m.mainPage(p)
	}
	if m.flash != "" {
		p.lines = append(p.lines, "")
		p.wrap(orange, m.flash)
	}
	var b strings.Builder
	for y := 0; y < m.h-1; y++ {
		l, r := "", ""
		if y < len(side) {
			l = side[y]
		}
		if y > 0 && y-1 < len(p.lines) {
			r = p.lines[y-1]
		}
		b.WriteString(pad(l, sidebarWidth) + dim.Render("│") + " " + r + "\n")
	}
	b.WriteString(dim.Render(ansi.Truncate(" "+m.hint(), m.w, "…")))
	v.SetContent(b.String())
	return v
}

func pad(s string, w int) string {
	s = ansi.Truncate(s, w, "…")
	return s + strings.Repeat(" ", max(0, w-lipgloss.Width(s)))
}

func (m *model) hint() string {
	switch m.mode {
	case modeChoices:
		if m.job.action.Multi {
			return "↑↓ mover   espaço marcar   / filtrar   enter continuar   esc voltar"
		}
		return "↑↓ mover   / filtrar   enter escolher   esc voltar"
	case modeFields:
		return "tab próximo campo   enter continuar   esc voltar"
	case modeConfirm:
		return "enter confirmar   ↑↓ rolar   esc voltar"
	case modeRun:
		if m.running {
			return "pgup/pgdn rolar   esc cancelar"
		}
		return "↑↓ rolar   enter fechar"
	}
	if m.cursor >= firstModule {
		return "↑↓ navegar   espaço marcar para instalar   f5 atualizar a tela   q sair"
	}
	return "↑↓ navegar   f5 atualizar a tela   q sair"
}

// sidebar desenha o menu, com rolagem se a janela for baixa.
func (m *model) sidebar() []string {
	type row struct {
		text   string
		target int
	}
	rows := []row{{title.Render(" ws"), -1}}
	item := func(i int, mark, name string) {
		text := " " + mark + " " + name
		if i == m.cursor {
			text = active.Render(pad(ansi.Strip(" "+mark+" "+name), sidebarWidth))
		}
		rows = append(rows, row{text, i})
	}
	item(pageHome, " ", "Início")
	item(pageSync, " ", "Sincronizar")
	item(pageDoctor, " ", "Diagnóstico")
	height, selected := m.h-1, 0
	// As linhas em branco entre as categorias só entram se o menu couber inteiro.
	airy := len(rows)+len(m.menu)+2*len(m.groups) <= height
	i := firstModule
	for _, g := range m.groups {
		if airy {
			rows = append(rows, row{"", -1})
		}
		rows = append(rows, row{purple.Render(" " + g.Name), -1})
		for _, mod := range g.Modules {
			name := mod.Name
			if n := m.statuses[mod.ID].Changes; n > 0 {
				name += fmt.Sprintf(" (%d)", n)
			}
			if m.marked[mod.ID] {
				name += " ✓"
			}
			item(i, " "+m.mark(mod.ID), name)
			i++
		}
	}
	for i, r := range rows {
		if r.target == m.cursor {
			selected = i
		}
	}
	top := max(0, min(selected-height+2, len(rows)-height))
	var out []string
	for y, r := range rows[top:min(len(rows), top+height)] {
		out = append(out, r.text)
		if r.target >= 0 {
			m.zones = append(m.zones, zone{0, sidebarWidth, y, func() tea.Cmd {
				if m.mode == modeRun && m.running {
					return nil
				}
				m.mode, m.flash = modePage, ""
				m.resize()
				if m.cursor == r.target {
					return m.loadPage()
				}
				return m.goTo(r.target)
			}})
		}
	}
	return out
}

func (m *model) mark(id string) string {
	s, ok := m.statuses[id]
	switch {
	case !ok:
		return dim.Render(m.spin.View())
	case s.State == modules.Missing:
		return dim.Render("○")
	case s.Update != "":
		return orange.Render("↑")
	case s.State == modules.Partial:
		return orange.Render("◐")
	}
	return green.Render("●")
}

func (m *model) mainPage(p *page) {
	switch m.cursor {
	case pageHome:
		m.homePage(p)
	case pageSync:
		m.syncPage(p)
	case pageDoctor:
		m.doctorPage(p)
	default:
		m.modulePage(p)
	}
}

func (m *model) homePage(p *page) {
	p.add("%s", title.Render("Seu ambiente de trabalho"))
	p.add("%s", dim.Render(m.e.OS.Name))
	p.add("")
	var missing, updates, changed []*modules.Module
	ready := 0
	for _, mod := range m.menu {
		s, ok := m.statuses[mod.ID]
		if !ok {
			continue
		}
		if s.State == modules.Installed {
			ready++
		} else if !mod.Optional || m.marked[mod.ID] {
			missing = append(missing, mod)
		}
		if s.Update != "" {
			updates = append(updates, mod)
		}
		if s.Changes > 0 {
			changed = append(changed, mod)
		}
	}
	state := fmt.Sprintf("%d de %d módulos instalados", ready, len(m.all))
	if len(m.loading) > 0 {
		state += "  " + m.spin.View() + " verificando"
	}
	p.add("%s", state)
	// Em janela baixa, cada lista mostra só o começo.
	room := max(2, (m.h-16)/3)
	list := func(name string, mods []*modules.Module, text func(*modules.Module) string) {
		if len(mods) == 0 {
			return
		}
		p.add("")
		p.add("%s", bold.Render(name))
		for i, mod := range mods {
			if i == room && len(mods) > room+1 {
				p.add("%s", dim.Render(fmt.Sprintf("  e mais %d", len(mods)-i)))
				break
			}
			p.click(func() tea.Cmd { return m.goTo(m.indexOf(mod.ID)) })
			p.add("  %s", text(mod))
		}
	}
	list("Falta instalar", missing, func(mod *modules.Module) string {
		box := "[ ]"
		if m.marked[mod.ID] {
			box = green.Render("[✓]")
		}
		return box + " " + mod.Name + dim.Render("  "+m.statuses[mod.ID].State.String())
	})
	list("Há versão nova", updates, func(mod *modules.Module) string {
		return orange.Render("↑ ") + mod.Name + dim.Render("  "+m.statuses[mod.ID].Update)
	})
	list("Configurações diferentes do repositório", changed, func(mod *modules.Module) string {
		return mod.Name + dim.Render(fmt.Sprintf("  %d", m.statuses[mod.ID].Changes))
	})
	if len(m.loading) == 0 && len(missing)+len(updates)+len(changed) == 0 {
		p.add("")
		p.add("%s", green.Render("Tudo em dia."))
	}
	p.add("")
	p.buttons([]button{
		{"a", "marcar o que falta", m.press("a")}, {"n", "desmarcar", m.press("n")},
		{"i", fmt.Sprintf("instalar marcados (%d)", len(m.marked)), m.press("i")}, {"u", "atualizar tudo", m.press("u")},
	})
}

func (m *model) indexOf(id string) int {
	for i, mod := range m.menu {
		if mod.ID == id {
			return firstModule + i
		}
	}
	return 0
}

func (m *model) modulePage(p *page) {
	mod := m.module()
	s, ok := m.statuses[mod.ID]
	state := dim.Render(m.spin.View() + " verificando")
	if ok {
		state = map[modules.State]lipgloss.Style{modules.Installed: green, modules.Partial: orange, modules.Missing: dim}[s.State].
			Render("● " + s.State.String())
		if m.loading[mod.ID] {
			state += " " + dim.Render(m.spin.View())
		}
	}
	name := title.Render(mod.Name)
	p.add("%s%s%s", name, strings.Repeat(" ", max(2, p.width-lipgloss.Width(name)-lipgloss.Width(state))), state)
	p.wrap(dim, mod.Summary)
	p.add("")
	for _, r := range s.Rows {
		lines := strings.Split(ansi.Wrap(r.Value, max(10, p.width-19), " "), "\n")
		p.add("%s %s", pad(r.Label, 18), lines[0])
		for _, l := range lines[1:] {
			p.add("%s %s", pad("", 18), l)
		}
	}
	if s.Update != "" {
		p.add("%s %s", pad("Novidade", 18), orange.Render(s.Update))
	}
	if len(s.Notes) > 0 {
		p.add("")
		for _, n := range s.Notes {
			p.wrap(orange, "! "+n)
		}
	}
	p.add("")
	var list []button
	for i := range mod.Actions {
		a := &mod.Actions[i]
		if m.needsInstall(mod, a) {
			continue
		}
		list = append(list, button{a.Key, a.Label, m.press(a.Key)})
	}
	p.buttons(list)
}

func (m *model) doctorPage(p *page) {
	p.add("%s", title.Render("Diagnóstico"))
	p.add("")
	if m.doctorOn {
		p.add("%s verificando", m.spin.View())
		return
	}
	for _, ok := range []bool{false, true} {
		for _, f := range m.findings {
			switch {
			case f.OK != ok:
			case f.OK:
				p.wrap(green, "✓ "+f.Text)
			default:
				p.wrap(red, "✗ "+f.Text)
				p.wrap(dim, "  "+f.Fix)
			}
		}
	}
}

func (m *model) syncPage(p *page) {
	p.add("%s", title.Render("Sincronizar configurações"))
	if m.syncOn {
		p.add("%s comparando", m.spin.View())
		return
	}
	if m.syncErr != nil {
		p.wrap(red, m.syncErr.Error())
	}
	if len(m.items) == 0 {
		p.add("%s", green.Render("Esta máquina e o repositório estão iguais."))
	}
	for i, it := range m.items {
		p.click(func() tea.Cmd { m.syncCursor = i; m.showDiff(); return nil })
		line := it.Module.Name + ", " + it.File.Name + ": " + it.State.String()
		if i == m.syncCursor {
			p.add("%s", active.Render("> "+line))
		} else {
			p.add("  %s", line)
		}
	}
	p.add("")
	if len(m.files) > 0 {
		p.add("%s", orange.Render(modules.Count(len(m.files), "arquivo salvo espera ser gravado no Git", "arquivos salvos esperam ser gravados no Git")))
	}
	var list []button
	if len(m.items) > 0 {
		list = append(list, button{"tab", "próxima", m.press("tab")}, button{"s", "salvar no repositório", m.press("s")},
			button{"a", "aplicar nesta máquina", m.press("a")})
	}
	if len(m.files) > 0 {
		list = append(list, button{"c", "gravar no Git", m.press("c")}, button{"p", "gravar e enviar", m.press("p")})
	}
	p.buttons(list)
	if len(m.items) > 0 {
		p.add("")
		m.placeView(p, 1)
	}
}

func (m *model) showDiff() {
	if m.syncCursor >= len(m.items) {
		return
	}
	d := m.items[m.syncCursor].Diff
	text := m.e.UnifiedDiff(d)
	if d.State == core.LocalMissing {
		text = string(d.Repo)
	} else if d.State == core.RepoMissing {
		text = string(d.Local)
	}
	lines := strings.Split(strings.ReplaceAll(text, "\t", "    "), "\n")
	for i, l := range lines {
		switch {
		case strings.HasPrefix(l, "@@"):
			lines[i] = purple.Render(l)
		case strings.HasPrefix(l, "+"):
			lines[i] = green.Render(l)
		case strings.HasPrefix(l, "-"):
			lines[i] = red.Render(l)
		}
	}
	m.view.SetContent(strings.Join(lines, "\n"))
	m.view.GotoTop()
}

// placeView encaixa a área com rolagem no espaço que sobrou, deixando
// reserve linhas livres embaixo.
func (m *model) placeView(p *page, reserve int) {
	m.view.SetWidth(p.width)
	m.view.SetHeight(max(1, m.h-2-len(p.lines)-reserve))
	p.lines = append(p.lines, strings.Split(m.view.View(), "\n")...)
}

func (m *model) choicesPage(p *page) {
	p.add("%s", title.Render(m.job.title))
	if m.filter != "" || m.filtering {
		cursor := ""
		if m.filtering {
			cursor = "▏"
		}
		p.add("filtro: %s%s", m.filter, cursor)
	} else {
		p.add("")
	}
	if m.choices == nil {
		p.add("%s carregando", m.spin.View())
		return
	}
	v := m.visible()
	if len(v) == 0 {
		p.add("%s", dim.Render("Nada encontrado."))
	}
	pos := 0
	for i, x := range v {
		if x == m.choice {
			pos = i
		}
	}
	height := max(3, m.h-7)
	top := max(0, min(pos-height/2, len(v)-height))
	for _, i := range v[top:min(len(v), top+height)] {
		c := m.choices[i]
		label := c.Label
		if m.job.action.Multi {
			label = map[bool]string{true: "[✓] ", false: "[ ] "}[c.On] + label
		}
		p.click(func() tea.Cmd {
			m.choice = i
			if m.job.action.Multi {
				m.choices[i].On = !m.choices[i].On
				return nil
			}
			return m.choose()
		})
		if i == m.choice {
			p.add("%s", active.Render("> "+label))
		} else {
			p.add("  %s", label)
		}
	}
	p.add("")
	p.buttons([]button{{"enter", "continuar", m.press("enter")}, {"esc", "voltar", m.press("esc")}})
}

func (m *model) fieldsPage(p *page) {
	p.add("%s", title.Render(m.job.title))
	p.add("")
	for i, f := range m.job.fields {
		label := dim.Render(f.Label)
		if i == m.focus {
			label = bold.Render(f.Label)
		}
		p.add("%s", label)
		p.add("> %s", m.inputs[i].View())
		p.add("")
	}
	p.buttons([]button{{"enter", "continuar", m.press("enter")}, {"esc", "voltar", m.press("esc")}})
}

func (m *model) planText() string {
	if m.plan.err == nil && m.plan.changes == 0 {
		return green.Render("Já está tudo pronto, nada a fazer.")
	}
	return paint(ansi.Wrap(m.plan.text, max(20, m.w-sidebarWidth-3), " "))
}

func (m *model) confirmPage(p *page) {
	p.add("%s", title.Render(m.job.title))
	if a := m.job.action; a != nil && a.Confirm != "" {
		p.wrap(red.Bold(true), a.Confirm)
	}
	p.add("")
	if m.planning {
		p.add("%s montando o resumo", m.spin.View())
		return
	}
	if m.canRun() {
		p.add("%s", bold.Render("O que será feito"))
		if m.plan.err != nil {
			p.wrap(orange, "! Um dos módulos vai falhar, como mostra o resumo. Os outros continuam.")
		}
	}
	if m.plan.sudo {
		p.add("%s", dim.Render("Algumas etapas usam sudo. Quem pede a senha é o próprio sistema."))
	}
	word := m.typeWord()
	reserve := 3
	if word != "" {
		reserve += 2
	}
	m.placeView(p, reserve)
	p.add("")
	if word != "" && m.canRun() {
		p.add("Digite %s para confirmar: %s", bold.Render(word), m.typed.View())
		p.add("")
	}
	if !m.canRun() {
		p.buttons([]button{{"enter", "voltar", m.press("enter")}})
		return
	}
	p.buttons([]button{{"enter", "confirmar", m.press("enter")}, {"esc", "voltar", m.press("esc")}})
}

func (m *model) setLog() {
	follow := m.view.AtBottom()
	m.view.SetContent(paint(ansi.Wrap(m.log.String(), max(20, m.w-sidebarWidth-3), " ")))
	if follow || !m.running {
		m.view.GotoBottom()
	}
}

func (m *model) runPage(p *page) {
	if m.running {
		p.add("%s %s", m.spin.View(), title.Render(m.step))
		p.add("")
		m.placeView(p, 1)
		return
	}
	bad := 0
	for _, r := range m.results {
		if r.Err != nil {
			bad++
		}
	}
	if bad == 0 {
		p.add("%s", green.Bold(true).Render("✓ Concluído"))
	} else {
		p.add("%s", red.Bold(true).Render("✗ Terminou com falhas"))
	}
	if len(m.results) > 1 || bad > 0 {
		for _, r := range m.results {
			name := m.job.title
			if r.Module != nil {
				name = r.Module.Name
			}
			switch {
			case r.Err != nil:
				p.wrap(red, "  ✗ "+name+": "+modules.OneLine(r.Err))
			case r.Changes == 0:
				p.add("  %s %s", dim.Render("·"), dim.Render(name+", sem mudanças"))
			default:
				p.add("  %s %s", green.Render("✓"), name)
			}
		}
	}
	p.add("%s", dim.Render("Registro em "+m.e.Short(m.e.StateDir("logs"))))
	p.add("")
	m.placeView(p, 3)
	p.add("")
	list := []button{{"enter", "fechar", m.press("enter")}}
	if len(m.failed()) > 0 {
		list = append(list, button{"r", "tentar de novo o que falhou", m.press("r")})
	}
	p.buttons(list)
}

func (m *model) resize() {
	m.view.SetWidth(max(1, m.w-sidebarWidth-3))
	m.view.SetHeight(max(1, m.h-8))
}

// paint destaca os comandos e as falhas do registro.
func paint(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		switch {
		case strings.HasPrefix(l, "$ "), strings.HasPrefix(l, "↓ "), strings.HasPrefix(l, "✎ "):
			lines[i] = purple.Render(l)
		case strings.HasPrefix(l, "✗ "):
			lines[i] = red.Render(l)
		case strings.HasPrefix(l, "── "):
			lines[i] = bold.Render(l)
		case strings.HasPrefix(l, "! "):
			lines[i] = orange.Render(l)
		}
	}
	return strings.Join(lines, "\n")
}

// logWriter grava o registro em arquivo e manda para a tela em blocos, para um
// comando que escreve muito não travar a interface.
type logWriter struct {
	mu    sync.Mutex
	file  io.Writer
	send  func(tea.Msg)
	buf   strings.Builder
	timer bool
}

var control = regexp.MustCompile("[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]")

func (w *logWriter) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file != nil {
		if _, err := w.file.Write(b); err != nil {
			return 0, err
		}
	}
	w.buf.Write(b)
	if !w.timer {
		w.timer = true
		time.AfterFunc(60*time.Millisecond, w.flush)
	}
	return len(b), nil
}

func (w *logWriter) flush() {
	w.mu.Lock()
	text := w.buf.String()
	w.buf.Reset()
	w.timer = false
	w.mu.Unlock()
	w.send(logMsg(clean(text)))
}

// clean tira cores e barras de progresso, que não fazem sentido no painel.
func clean(s string) string {
	s = strings.ReplaceAll(ansi.Strip(s), "\r\n", "\n")
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if j := strings.LastIndex(strings.TrimRight(l, "\r"), "\r"); j >= 0 {
			l = l[j+1:]
		}
		lines[i] = control.ReplaceAllString(strings.ReplaceAll(strings.TrimRight(l, "\r"), "\t", "    "), "")
	}
	return strings.Join(lines, "\n")
}

// keepSudo renova a autorização do sudo enquanto a execução durar.
func keepSudo(ctx context.Context, on bool) func() {
	ctx, cancel := context.WithCancel(ctx)
	if on {
		go func() {
			t := time.NewTicker(time.Minute)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					_ = exec.CommandContext(ctx, "sudo", "-n", "-v").Run() // se falhar, a etapa seguinte avisa
				}
			}
		}()
	}
	return cancel
}
