package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	lip "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

type form struct {
	spec                 Workflow
	context              string
	values               answers
	index, width, height int
	message              string
	submitted            bool
}

func prompt(w Workflow, ctx map[string]any) (answers, error) {
	b, err := json.Marshal(ctx)
	if err != nil {
		return nil, err
	}
	f := newForm(w, string(b))
	if _, err = tea.NewProgram(f).Run(); err != nil {
		return nil, err
	}
	if !f.submitted {
		return nil, nil
	}
	return f.values, nil
}

func newForm(w Workflow, ctx string) *form {
	f := &form{spec: w, context: ctx, values: answers{}}
	for _, field := range w.Fields {
		switch field.Type {
		case "checkbox":
			f.values[field.ID] = false
		case "select":
			f.values[field.ID] = field.Options[0]
		default:
			f.values[field.ID] = ""
		}
	}
	return f
}

func (f *form) Init() tea.Cmd { return nil }

func (f *form) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch v := msg.(type) {
	case tea.WindowSizeMsg:
		f.width = v.Width
		f.height = v.Height
	case tea.PasteMsg:
		f.typeText(v.Content)
	case tea.KeyPressMsg:
		return f, f.key(v.String(), v.Text)
	}
	return f, nil
}

func (f *form) typeText(text string) {
	if f.index >= len(f.spec.Fields) {
		return
	}
	field := f.spec.Fields[f.index]
	if field.Type != "text" && field.Type != "textarea" {
		return
	}
	text = strings.Map(func(r rune) rune {
		if r == '\n' && field.Type == "textarea" || unicode.IsPrint(r) || r == '\u200d' {
			return r
		}
		return ' '
	}, strings.ReplaceAll(text, "\r\n", "\n"))
	prev, _ := f.values[field.ID].(string)
	if len(prev)+len(text) <= 65536 {
		f.values[field.ID] = prev + text
	} else {
		f.message = "Maximum field length reached"
	}
}

func (f *form) key(k, text string) tea.Cmd {
	n := len(f.spec.Fields)
	f.message = ""
	switch k {
	case "esc", "ctrl+c":
		return tea.Quit
	case "shift+tab", "up":
		f.index = (f.index + n) % (n + 1)
		return nil
	case "tab", "down":
		f.index = (f.index + 1) % (n + 1)
		return nil
	case "enter":
		if f.index < n {
			f.index++
			return nil
		}
		if err := f.spec.check(f.values); err != nil {
			f.message = err.Error()
			return nil
		}
		f.submitted = true
		return tea.Quit
	}
	if f.index == n {
		return nil
	}
	field := f.spec.Fields[f.index]
	value := f.values[field.ID]
	switch field.Type {
	case "select":
		delta := 0
		switch k {
		case "left":
			delta = -1
		case "right", "space", " ":
			delta = 1
		}
		current, _ := value.(string)
		i := slices.Index(field.Options, current)
		f.values[field.ID] = field.Options[(i+len(field.Options)+delta)%len(field.Options)]
	case "checkbox":
		if k == "space" || k == " " || k == "left" || k == "right" {
			b, _ := value.(bool)
			f.values[field.ID] = !b
		}
	default:
		switch k {
		case "backspace":
			s, _ := value.(string)
			r := []rune(s)
			f.values[field.ID] = string(r[:max(0, len(r)-1)])
		case "ctrl+u":
			f.values[field.ID] = ""
		case "ctrl+j", "alt+enter":
			if field.Type == "textarea" {
				f.typeText("\n")
			}
		default:
			f.typeText(text)
		}
	}
	return nil
}

func (f *form) View() tea.View {
	v := tea.NewView(f.render())
	v.AltScreen = true
	return v
}

func (f *form) render() string {
	if f.width < 30 || f.height < 10 {
		return "Enlarge to 30 × 10"
	}
	w := f.width - 4
	accent := lip.NewStyle().Foreground(lip.Color("#B8ACFF")).Bold(true)
	muted := lip.NewStyle().Foreground(lip.Color("#9EACC6"))
	header := []string{accent.Render(f.spec.Title), muted.Render(f.spec.Agent + " / " + f.spec.Name)}
	if f.spec.Description != "" {
		header = append(header, strings.Split(ansi.Hardwrap(f.spec.Description, w, true), "\n")...)
	}
	if f.context != "{}" {
		header = append(header, muted.Render(f.context))
	}
	header = header[:min(len(header), f.height-6)]
	var rows []string
	focus := 0
	for i, field := range f.spec.Fields {
		label := field.Label
		if field.Required {
			label += " *"
		}
		value := fmt.Sprint(f.values[field.ID])
		switch field.Type {
		case "checkbox":
			if value == "true" {
				value = "☑ Yes"
			} else {
				value = "☐ No"
			}
		case "select":
			value = "‹ " + value + " ›"
		default:
			if i == f.index {
				value += "▏"
			}
		}
		if i == f.index {
			label = accent.Render("› " + label)
		} else {
			label = muted.Render("  " + label)
		}
		rows = append(rows, label)
		for _, s := range strings.Split(ansi.Hardwrap(value, w-3, true), "\n") {
			rows = append(rows, "  "+s)
		}
		if i == f.index {
			focus = len(rows) - 1
		}
		rows = append(rows, "")
	}
	submit := f.spec.Submit
	if submit == "" {
		submit = "Submit"
	}
	button := "[ " + submit + " ]"
	if f.index == len(f.spec.Fields) {
		button = accent.Reverse(true).Render(button)
		focus = len(rows)
	}
	rows = append(rows, button)
	height := f.height - len(header) - 3
	start := max(0, min(focus-height+1, len(rows)-height))
	lines := slices.Concat(header, []string{""})
	lines = append(lines, rows[start:min(start+height, len(rows))]...)
	lines = append(lines, accent.Render(f.message), muted.Render("Esc cancel · Tab next · ← → choose · Space toggle · Ctrl+J newline · Enter continue"))
	for i, line := range lines {
		lines[i] = "  " + ansi.Truncate(line, w, "…")
	}
	return strings.Join(lines, "\n")
}
