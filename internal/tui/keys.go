package tui

import "github.com/charmbracelet/bubbles/key"

// keyMap holds every global and contextual key binding, and implements
// bubbles/help.KeyMap so the footer can render context-sensitive help.
type keyMap struct {
	Tab      key.Binding
	Pause    key.Binding
	Quit     key.Binding
	Help     key.Binding
	Filter   key.Binding
	Enter    key.Binding
	Back     key.Binding
	Cancel   key.Binding
	Retry    key.Binding
	New      key.Binding
	Follow   key.Binding
	Confirm  key.Binding
	DeclineC key.Binding
}

var keys = keyMap{
	Tab:    key.NewBinding(key.WithKeys("tab"), key.WithHelp("tab", "switch tab")),
	Pause:  key.NewBinding(key.WithKeys("p"), key.WithHelp("p", "pause/resume")),
	Quit:   key.NewBinding(key.WithKeys("q", "ctrl+c"), key.WithHelp("q", "quit")),
	Help:   key.NewBinding(key.WithKeys("?"), key.WithHelp("?", "help")),
	Filter: key.NewBinding(key.WithKeys("f"), key.WithHelp("f", "filter")),
	Enter:  key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "open")),
	Back:   key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "back")),
	Cancel: key.NewBinding(key.WithKeys("c"), key.WithHelp("c", "cancel job")),
	Retry:  key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "retry job")),
	New:    key.NewBinding(key.WithKeys("n"), key.WithHelp("n", "new job")),
	Follow: key.NewBinding(key.WithKeys("F"), key.WithHelp("F", "toggle follow")),
}

func (k keyMap) ShortHelp() []key.Binding {
	return []key.Binding{keys.Tab, keys.Filter, keys.Enter, keys.New, keys.Pause, keys.Help, keys.Quit}
}

func (k keyMap) FullHelp() [][]key.Binding {
	return [][]key.Binding{
		{keys.Tab, keys.Filter, keys.Enter, keys.Back},
		{keys.New, keys.Cancel, keys.Retry, keys.Follow},
		{keys.Pause, keys.Help, keys.Quit},
	}
}
