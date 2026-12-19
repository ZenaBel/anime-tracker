package tui

import (
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"anime-tracker/internal/settings"
)

// wheelStep is how many rows one mouse-wheel notch moves the selection.
const wheelStep = 3

// doubleClickWindow is the longest gap between two clicks on the same row
// that still counts as a double-click.
const doubleClickWindow = 400 * time.Millisecond

// clickTarget names the list a click landed in, so a double-click is only
// recognised on the very same row of the same list.
type clickTarget int

const (
	targetNone clickTarget = iota
	targetSeries
	targetEpisodes
	targetSettings
	targetRSSFeeds
	targetRSSArticles
)

// lastClick remembers the previous left click for double-click detection.
type lastClick struct {
	at     time.Time
	target clickTarget
	idx    int
}

// registerClick records a click on row idx of target and reports whether it
// completes a double-click. A double-click resets the memory, so a third
// quick click starts over instead of counting as another double.
func (m Model) registerClick(target clickTarget, idx int) (Model, bool) {
	now := time.Now()
	prev := m.click
	if prev.target == target && prev.idx == idx && now.Sub(prev.at) <= doubleClickWindow {
		m.click = lastClick{}
		return m, true
	}
	m.click = lastClick{at: now, target: target, idx: idx}
	return m, false
}

// listRowAt maps a screen row y to the list index drawn there. top is the
// line the list's block starts on (title and blank line included); the
// optional "↑ N more" indicator shifts the rows down one line, exactly as
// the views draw them (see visibleWindow).
func (m Model) listRowAt(y, top, total, selected int) (int, bool) {
	start, end := visibleWindow(total, selected, m.visibleRows())
	first := top + 2 // pane title + blank line
	if start > 0 {
		first++
	}
	i := start + y - first
	if y < first || i < start || i >= end {
		return 0, false
	}
	return i, true
}

// handleMouse routes a mouse event to the first active overlay, in the same
// order Update routes keys and View draws them. Overlays with text inputs
// and the delete confirmations ignore the mouse on purpose: a stray click
// must never confirm a delete.
func (m Model) handleMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	ev := tea.MouseEvent(msg)
	wheel := ev.Button == tea.MouseButtonWheelUp || ev.Button == tea.MouseButtonWheelDown
	if ev.Action != tea.MouseActionPress {
		return m, nil // releases and drags carry nothing we act on
	}
	delta := wheelStep
	if ev.Button == tea.MouseButtonWheelUp {
		delta = -wheelStep
	}

	switch {
	case m.helpActive:
		if !wheel {
			m.helpActive = false // like any key
		}
		return m, nil
	case m.searchActive:
		return m.handleSearchMouse(ev, wheel, delta)
	case m.manage.kind != manageNone, m.fetch.active:
		return m, nil
	case m.settingsActive:
		return m.handleSettingsMouse(ev, wheel, delta)
	case m.rss.active:
		return m.handleRSSMouse(ev, wheel, delta)
	}
	return m.handleMainMouse(ev, wheel, delta)
}

func (m Model) handleMainMouse(ev tea.MouseEvent, wheel bool, delta int) (tea.Model, tea.Cmd) {
	inSeries := ev.X < leftPaneWidth

	if wheel {
		// Scroll the pane under the pointer, whichever one has focus.
		if inSeries {
			return m.moveSeries(delta)
		}
		return m.moveEpisodes(delta), nil
	}

	switch ev.Button {
	case tea.MouseButtonLeft:
		if inSeries {
			m.focus = focusSeries
			i, ok := m.listRowAt(ev.Y, 0, len(m.series), m.seriesIdx)
			if !ok {
				return m, nil // title, blank area or a "more" line: just focus
			}
			var double bool
			m, double = m.registerClick(targetSeries, i)
			if double {
				m.focus = focusEpisodes // like enter on a series
				return m, nil
			}
			if i == m.seriesIdx {
				return m, nil
			}
			return m.moveSeries(i - m.seriesIdx)
		}

		m.focus = focusEpisodes
		i, ok := m.listRowAt(ev.Y, 0, len(m.episodes), m.episodeIdx)
		if !ok {
			return m, nil
		}
		m.episodeIdx = i
		var double bool
		m, double = m.registerClick(targetEpisodes, i)
		if double { // like enter on an episode
			ep := m.episodes[i]
			m.statusMsg = "opening " + ep.FileName
			return m, playerOpenCmd(ep)
		}
		return m, nil

	case tea.MouseButtonRight:
		// Right-click an episode: toggle watched, like space.
		if inSeries {
			return m, nil
		}
		m.focus = focusEpisodes
		if i, ok := m.listRowAt(ev.Y, 0, len(m.episodes), m.episodeIdx); ok {
			m.episodeIdx = i
			return m, toggleStatusCmd(m.store, m.episodes[i])
		}
	}
	return m, nil
}

func (m Model) handleSearchMouse(ev tea.MouseEvent, wheel bool, delta int) (tea.Model, tea.Cmd) {
	last := max(0, len(m.searchResults)-1)
	if wheel {
		m.searchIdx = clamp(m.searchIdx+delta, 0, last)
		return m, nil
	}
	if ev.Button != tea.MouseButtonLeft {
		return m, nil
	}
	// Overlay layout: title, blank, query, blank, then the optional
	// "loading..." line before the rows (see viewSearch).
	top := 2
	if m.searchLoading {
		top++
	}
	if i, ok := m.listRowAt(ev.Y, top, len(m.searchResults), m.searchIdx); ok {
		m.searchIdx = i
		return m.jumpToSearchResult(m.searchResults[i]) // a click picks the result, like enter
	}
	return m, nil
}

func (m Model) handleSettingsMouse(ev tea.MouseEvent, wheel bool, delta int) (tea.Model, tea.Cmd) {
	if m.settingsEditing {
		return m, nil
	}
	last := len(settings.Keys) - 1
	if wheel {
		m.settingsIdx = clamp(m.settingsIdx+delta, 0, last)
		return m, nil
	}
	if ev.Button != tea.MouseButtonLeft {
		return m, nil
	}
	// Rows start after the title and blank line, plus "loading..." (no
	// windowing: every key is always listed).
	first := 2
	if m.settingsLoading {
		first++
	}
	i := ev.Y - first
	if i < 0 || i > last {
		return m, nil
	}
	m.settingsIdx = i
	var double bool
	m, double = m.registerClick(targetSettings, i)
	if double { // like enter: edit the value
		key := settings.Keys[i]
		m.settingsEditing = true
		if key == settings.PasswordKey {
			m.settingsInput = ""
		} else {
			m.settingsInput = m.settingsValues[key]
		}
	}
	return m, nil
}

func (m Model) handleRSSMouse(ev tea.MouseEvent, wheel bool, delta int) (tea.Model, tea.Cmd) {
	inFeeds := ev.X < leftPaneWidth

	if wheel {
		// Scroll the pane under the pointer without stealing focus.
		saved := m.rss.focus
		m.rss.focus = rssFocusArticles
		if inFeeds {
			m.rss.focus = rssFocusFeeds
		}
		m = m.moveRSSSelection(delta)
		m.rss.focus = saved
		return m, nil
	}

	if inFeeds {
		m.rss.focus = rssFocusFeeds
		i, ok := m.listRowAt(ev.Y, 0, len(m.rss.feeds), m.rss.feedIdx)
		if !ok {
			return m, nil
		}
		switch ev.Button {
		case tea.MouseButtonLeft:
			if i != m.rss.feedIdx {
				m.rss.feedIdx, m.rss.articleIdx = i, 0
			}
			var double bool
			m, double = m.registerClick(targetRSSFeeds, i)
			if double {
				m.rss.focus = rssFocusArticles // like enter on a feed
			}
		case tea.MouseButtonRight:
			m.rss.feedIdx, m.rss.articleIdx = i, 0
			return m.handleRSSKey(tea.KeyMsg{Type: tea.KeySpace}) // mark the whole feed read
		}
		return m, nil
	}

	m.rss.focus = rssFocusArticles
	arts := m.rss.currentArticles()
	i, ok := m.listRowAt(ev.Y, 0, len(arts), m.rss.articleIdx)
	if !ok {
		return m, nil
	}
	m.rss.articleIdx = i
	switch ev.Button {
	case tea.MouseButtonLeft:
		var double bool
		m, double = m.registerClick(targetRSSArticles, i)
		if double && !m.rss.submitting {
			return m.handleRSSKey(tea.KeyMsg{Type: tea.KeyEnter}) // download, like enter
		}
	case tea.MouseButtonRight:
		return m.handleRSSKey(tea.KeyMsg{Type: tea.KeySpace}) // mark read
	}
	return m, nil
}

// moveSeries moves the series selection by delta rows (clamped) and loads
// the new series' episodes. Independent of which pane has focus.
func (m Model) moveSeries(delta int) (tea.Model, tea.Cmd) {
	if len(m.series) == 0 {
		return m, nil
	}
	prev := m.seriesIdx
	m.seriesIdx = clamp(m.seriesIdx+delta, 0, len(m.series)-1)
	if m.seriesIdx == prev {
		return m, nil
	}
	m.episodeIdx = 0
	if s, ok := m.selectedSeries(); ok {
		return m, loadEpisodesCmd(m.store, s.ID)
	}
	return m, nil
}

// moveEpisodes moves the episode selection by delta rows (clamped).
func (m Model) moveEpisodes(delta int) Model {
	if len(m.episodes) > 0 {
		m.episodeIdx = clamp(m.episodeIdx+delta, 0, len(m.episodes)-1)
	}
	return m
}
