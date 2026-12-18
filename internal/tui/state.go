package tui

import (
	"context"
	"strconv"

	tea "github.com/charmbracelet/bubbletea"

	"anime-tracker/internal/db"
)

// Settings keys under which the TUI remembers its view between launches.
// They live in the same table as the remote config but aren't listed in
// settings.Keys, so they don't show up in `config show` or the settings
// overlay.
const (
	uiSortKey   = "ui.sort"
	uiFilterKey = "ui.filter"
	uiSeriesKey = "ui.series"
)

// restoreUIState reads the last session's sort, filter and selected series.
// A missing or unreadable value just means "use the default".
func restoreUIState(m Model) Model {
	if m.store == nil {
		return m
	}
	ctx := context.Background()
	if v, ok, _ := m.store.GetSetting(ctx, uiSortKey); ok {
		if sm, err := db.ParseSortMode(v); err == nil {
			m.sortMode = sm
		}
	}
	if v, ok, _ := m.store.GetSetting(ctx, uiFilterKey); ok {
		if f, err := db.ParseSeriesFilter(v); err == nil {
			m.filter = f
		}
	}
	if v, ok, _ := m.store.GetSetting(ctx, uiSeriesKey); ok {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil {
			m.restoreSeriesID = id
		}
	}
	return m
}

func saveUIStateCmd(store *db.Store, key, value string) tea.Cmd {
	if store == nil {
		return nil
	}
	return func() tea.Msg {
		_ = store.SetSetting(context.Background(), key, value) // best-effort: losing it just means defaults next time
		return nil
	}
}

// Update wraps update so that, whatever a message did, a changed sort mode,
// filter or selected series is persisted — one place instead of a save call
// on every key path that can move the selection.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := m.update(msg)
	nm, ok := next.(Model)
	if !ok {
		return next, cmd
	}
	cmds := []tea.Cmd{cmd}
	if nm.sortMode != m.sortMode {
		cmds = append(cmds, saveUIStateCmd(nm.store, uiSortKey, nm.sortMode.String()))
	}
	if nm.filter != m.filter {
		cmds = append(cmds, saveUIStateCmd(nm.store, uiFilterKey, nm.filter.String()))
	}
	if s, ok := nm.selectedSeries(); ok {
		if old, had := m.selectedSeries(); !had || old.ID != s.ID {
			cmds = append(cmds, saveUIStateCmd(nm.store, uiSeriesKey, strconv.FormatInt(s.ID, 10)))
		}
	}
	return nm, tea.Batch(cmds...)
}
