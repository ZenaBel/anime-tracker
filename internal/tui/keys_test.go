package tui

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"anime-tracker/internal/db"
	"anime-tracker/internal/fetch"
	"anime-tracker/internal/search"
)

func sendKey(m Model, k tea.KeyMsg) (Model, tea.Cmd) {
	next, cmd := m.Update(k)
	return next.(Model), cmd
}

func listModel(n int) Model {
	var eps []db.Episode
	for i := 1; i <= n; i++ {
		eps = append(eps, db.Episode{ID: int64(i), Status: db.StatusNew})
	}
	return Model{episodes: eps, focus: focusEpisodes, height: 20}
}

func TestHomeEndAndVimPaging(t *testing.T) {
	m := listModel(100)
	m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEnd})
	if m.episodeIdx != 99 {
		t.Errorf("End -> %d, want 99", m.episodeIdx)
	}
	m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyHome})
	if m.episodeIdx != 0 {
		t.Errorf("Home -> %d, want 0", m.episodeIdx)
	}
	m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyCtrlD})
	if m.episodeIdx != m.pageStep() {
		t.Errorf("ctrl+d -> %d, want %d", m.episodeIdx, m.pageStep())
	}
	m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyCtrlU})
	if m.episodeIdx != 0 {
		t.Errorf("ctrl+u -> %d, want 0", m.episodeIdx)
	}
}

func TestTabSwitchesPanes(t *testing.T) {
	m := listModel(3)
	m.focus = focusSeries
	m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyTab})
	if m.focus != focusEpisodes {
		t.Fatal("tab should move to the episodes pane")
	}
	m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyTab})
	if m.focus != focusSeries {
		t.Fatal("tab should move back to the series pane")
	}
}

func TestEscDismissesMessagesButNotRunningJobs(t *testing.T) {
	m := listModel(1)
	m.err = fmt.Errorf("boom")
	m.statusMsg = "something"
	m.fetchJob = jobStatus{err: fmt.Errorf("old download error")}
	m.syncJob = jobStatus{text: "syncing x: 50%"}
	m.syncing = true // still running: its line must stay

	m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.err != nil || m.statusMsg != "" || m.fetchJob != (jobStatus{}) {
		t.Errorf("esc should clear error, status and the finished download's line: %+v", m)
	}
	if m.syncJob.text == "" {
		t.Error("esc must not clear a sync that's still running")
	}
}

func TestNextUnwatchedPlaysFirstUnwatched(t *testing.T) {
	m := listModel(4)
	m.episodes[0].Status = db.StatusWatched
	m.episodes[1].Status = db.StatusWatched
	m.focus = focusSeries
	m, cmd := sendKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	if cmd == nil || m.episodeIdx != 2 || m.focus != focusEpisodes {
		t.Fatalf("n should select and open episode index 2: idx=%d focus=%v cmd=%v", m.episodeIdx, m.focus, cmd != nil)
	}

	for i := range m.episodes {
		m.episodes[i].Status = db.StatusWatched
	}
	m, cmd = sendKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	if cmd != nil || m.statusMsg != "nothing left to watch in this series" {
		t.Errorf("all watched: cmd=%v status=%q", cmd != nil, m.statusMsg)
	}
}

func TestClipboardFillsEmptyURLBoxOnly(t *testing.T) {
	m := Model{fetch: fetchState{active: true, field: fetchFieldURL}}
	next, _ := m.Update(clipboardMsg{urls: []string{"https://a/x.mp4", "https://a/y.mp4"}})
	m = next.(Model)
	if m.fetch.urls != "https://a/x.mp4 https://a/y.mp4" || m.fetch.clipNote == "" {
		t.Fatalf("clipboard not applied: %+v", m.fetch)
	}

	// Never clobber what the user already typed, or fill a closed form.
	m.fetch.urls = "https://mine/z.mp4"
	next, _ = m.Update(clipboardMsg{urls: []string{"https://a/x.mp4"}})
	if got := next.(Model).fetch.urls; got != "https://mine/z.mp4" {
		t.Errorf("typed URL was overwritten: %q", got)
	}
	closed := Model{}
	next, _ = closed.Update(clipboardMsg{urls: []string{"https://a/x.mp4"}})
	if next.(Model).fetch.urls != "" {
		t.Error("closed form must stay empty")
	}
}

func TestExtractURLs(t *testing.T) {
	got := fetch.ExtractURLs("  some words\nhttps://a.b/x.mp4 junk HTTP://c.d/y.mp4\nftp://e/f  not-a-url http://")
	want := []string{"https://a.b/x.mp4", "HTTP://c.d/y.mp4"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("ExtractURLs = %v, want %v", got, want)
	}
}

// Sort, filter and selected series survive a restart.
func TestUIStateIsRestoredNextLaunch(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	store := db.NewStore(conn)

	m := NewModel(store, t.TempDir())
	m.series = []db.SeriesProgress{{ID: 7, Title: "A"}, {ID: 9, Title: "B"}}
	m.allSeries = m.series

	m = pump(t, m, func() tea.Msg { return nil })
	m, cmd := sendKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}}) // sort -> za
	m = pump(t, m, cmd)
	m, cmd = sendKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}}) // filter -> unwatched
	m = pump(t, m, cmd)
	m.series = []db.SeriesProgress{{ID: 7, Title: "A"}, {ID: 9, Title: "B"}}
	m.seriesIdx = 0
	m, cmd = sendKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}}) // select series 9
	m = pump(t, m, cmd)

	again := NewModel(store, t.TempDir())
	if again.sortMode != db.SortAlphaDesc || again.filter != db.FilterUnwatched || again.restoreSeriesID != 9 {
		t.Fatalf("restored sort=%v filter=%v series=%d", again.sortMode, again.filter, again.restoreSeriesID)
	}

	// The first series load selects the remembered one, once.
	next, _ := again.Update(seriesLoadedMsg{series: []db.SeriesProgress{
		{ID: 7, Title: "A", Total: 2}, {ID: 9, Title: "B", Total: 2}, {ID: 11, Title: "C", Total: 2},
	}})
	again = next.(Model)
	if s, ok := again.selectedSeries(); !ok || s.ID != 9 {
		t.Errorf("selected = %+v, want series 9", s)
	}
	if again.restoreSeriesID != 0 {
		t.Error("restore id should be consumed")
	}
}

// One Backspace wipes links that were pasted from the clipboard; once the
// user types, Backspace goes back to deleting a character at a time.
func TestBackspaceClearsClipboardFill(t *testing.T) {
	m := Model{fetch: fetchState{active: true, field: fetchFieldURL}}
	next, _ := m.Update(clipboardMsg{urls: []string{"https://a/x.mp4", "https://a/y.mp4"}})
	m = next.(Model)
	m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyBackspace})
	if m.fetch.urls != "" || m.fetch.clipNote != "" || m.fetch.clipFilled {
		t.Fatalf("backspace should clear the pasted links entirely: %+v", m.fetch)
	}

	m = keys(m, "https://b/z.mp4")
	m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyBackspace})
	if m.fetch.urls != "https://b/z.mp4"[:len("https://b/z.mp4")-1] {
		t.Errorf("typed text should lose one character, got %q", m.fetch.urls)
	}

	// Typing after an auto-fill also switches to per-character deletion.
	m = Model{fetch: fetchState{active: true, field: fetchFieldURL}}
	next, _ = m.Update(clipboardMsg{urls: []string{"https://a/x.mp4"}})
	m = keys(next.(Model), "?")
	m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyBackspace})
	if m.fetch.urls != "https://a/x.mp4" {
		t.Errorf("after typing, backspace should remove one char: %q", m.fetch.urls)
	}
}

// However many footer messages are showing, the whole frame must fit the
// terminal (else Bubble Tea cuts lines off the top) and the "?: help" line
// must still be there.
func TestMainViewFitsTerminalWithFooterMessages(t *testing.T) {
	m := listModel(100)
	for i := 0; i < 100; i++ {
		m.series = append(m.series, db.SeriesProgress{ID: int64(i + 1), Title: fmt.Sprint("S", i), Total: 3})
	}
	m.width, m.height = 120, 24

	check := func(label string) {
		t.Helper()
		lines := strings.Split(m.View(), "\n")
		if len(lines) > m.height {
			t.Errorf("%s: %d lines don't fit a %d-line terminal", label, len(lines), m.height)
		}
		if !strings.Contains(m.View(), "?: help") {
			t.Errorf("%s: help line missing", label)
		}
	}
	check("no messages")
	m.statusMsg = "status"
	check("status")
	m.err = fmt.Errorf("boom")
	m.fetchJob = jobStatus{text: "saved x"}
	check("error + download")
	m.syncJob = jobStatus{err: fmt.Errorf("logging in: timeout")}
	check("error + download + sync")

	m, _ = sendKey(m, tea.KeyMsg{Type: tea.KeyEsc})
	check("after esc")
	if got := len(strings.Split(m.View(), "\n")); got != m.height-1 {
		t.Errorf("after esc the frame should be back to %d lines, got %d", m.height-1, got)
	}
	if !strings.HasSuffix(m.View(), "\n") {
		t.Error("frames must end with a blank line (see View)")
	}
}

func click(x, y int, b tea.MouseButton) tea.MouseMsg {
	return tea.MouseMsg{X: x, Y: y, Button: b, Action: tea.MouseActionPress}
}

func sendMouse(m Model, ev tea.MouseMsg) (Model, tea.Cmd) {
	next, cmd := m.Update(ev)
	return next.(Model), cmd
}

func mouseModel() Model {
	m := listModel(10)
	m.focus = focusSeries
	for i := 1; i <= 5; i++ {
		m.series = append(m.series, db.SeriesProgress{ID: int64(i)})
	}
	return m
}

func TestMouseClickSelectsRowAndFocusesPane(t *testing.T) {
	m := mouseModel()
	// Rows start on line 2 (title + blank), so y=4 is the third row.
	m, _ = sendMouse(m, click(rightPaneStart(), 4, tea.MouseButtonLeft))
	if m.focus != focusEpisodes || m.episodeIdx != 2 {
		t.Fatalf("click on episode row: focus=%v idx=%d, want episodes/2", m.focus, m.episodeIdx)
	}
	m, cmd := sendMouse(m, click(5, 3, tea.MouseButtonLeft))
	if m.focus != focusSeries || m.seriesIdx != 1 {
		t.Fatalf("click on series row: focus=%v idx=%d, want series/1", m.focus, m.seriesIdx)
	}
	if cmd == nil {
		t.Error("selecting another series should reload its episodes")
	}
}

func TestMouseClickOutsideRowsOnlyFocuses(t *testing.T) {
	m := mouseModel()
	m, _ = sendMouse(m, click(rightPaneStart(), 0, tea.MouseButtonLeft)) // the pane title
	if m.focus != focusEpisodes || m.episodeIdx != 0 {
		t.Errorf("title click: focus=%v idx=%d", m.focus, m.episodeIdx)
	}
	m, _ = sendMouse(m, click(5, 40, tea.MouseButtonLeft)) // far below the last row
	if m.focus != focusSeries || m.seriesIdx != 0 {
		t.Errorf("blank-area click: focus=%v idx=%d", m.focus, m.seriesIdx)
	}
}

func TestMouseDoubleClickSeriesFocusesEpisodes(t *testing.T) {
	m := mouseModel()
	m, _ = sendMouse(m, click(5, 2, tea.MouseButtonLeft))
	if m.focus != focusSeries {
		t.Fatal("first click should only select")
	}
	m, _ = sendMouse(m, click(5, 2, tea.MouseButtonLeft))
	if m.focus != focusEpisodes {
		t.Error("double-click on a series should focus its episodes")
	}
}

func TestMouseSlowSecondClickIsNotDouble(t *testing.T) {
	m := mouseModel()
	m, _ = sendMouse(m, click(5, 2, tea.MouseButtonLeft))
	m.click.at = m.click.at.Add(-time.Second)
	m, _ = sendMouse(m, click(5, 2, tea.MouseButtonLeft))
	if m.focus != focusSeries {
		t.Error("clicks a second apart must not count as a double-click")
	}
}

func TestMouseWheelScrollsPaneUnderPointer(t *testing.T) {
	m := mouseModel()
	m, _ = sendMouse(m, click(rightPaneStart()+3, 5, tea.MouseButtonWheelDown))
	if m.episodeIdx != wheelStep || m.focus != focusSeries {
		t.Errorf("wheel over episodes: idx=%d focus=%v, want %d and focus unchanged", m.episodeIdx, m.focus, wheelStep)
	}
	m, _ = sendMouse(m, click(rightPaneStart()+3, 5, tea.MouseButtonWheelUp))
	if m.episodeIdx != 0 {
		t.Errorf("wheel up: idx=%d, want 0", m.episodeIdx)
	}
	m, _ = sendMouse(m, click(2, 5, tea.MouseButtonWheelDown))
	if m.seriesIdx != wheelStep {
		t.Errorf("wheel over series: idx=%d, want %d", m.seriesIdx, wheelStep)
	}
}

func TestMouseRightClickTogglesEpisode(t *testing.T) {
	m := mouseModel()
	m, cmd := sendMouse(m, click(rightPaneStart(), 3, tea.MouseButtonRight))
	if m.episodeIdx != 1 || cmd == nil {
		t.Errorf("right-click: idx=%d cmd=%v, want idx 1 and a toggle command", m.episodeIdx, cmd)
	}
}

func TestMouseIgnoredInDeleteConfirm(t *testing.T) {
	m := mouseModel()
	m.manage = manageState{kind: manageDeleteEpisode}
	m, cmd := sendMouse(m, click(rightPaneStart(), 2, tea.MouseButtonLeft))
	if m.manage.kind != manageDeleteEpisode || cmd != nil {
		t.Error("a click must neither confirm nor dismiss a delete prompt")
	}
}

func TestMouseSearchClickJumps(t *testing.T) {
	m := mouseModel()
	m.searchActive = true
	m.searchResults = []search.Result{
		{Kind: search.KindSeries, Series: m.series[0]},
		{Kind: search.KindSeries, Series: m.series[3]},
	}
	// title, blank, query, blank: the rows start on line 4, so y=5 is the second.
	m, _ = sendMouse(m, click(10, 5, tea.MouseButtonLeft))
	if m.searchActive || m.seriesIdx != 3 {
		t.Errorf("search click: active=%v seriesIdx=%d, want closed and 3", m.searchActive, m.seriesIdx)
	}
}

func rightPaneStart() int { return leftPaneWidth + 1 }

// The mouse maps screen rows to list rows by arithmetic, so pin it to what
// View actually draws: the row listRowAt names must be the one on that line.
func TestMouseRowGeometryMatchesView(t *testing.T) {
	m := mouseModel()
	m.height = 14 // small enough to force a scrolled window with "↑ more"
	for i := range m.series {
		m.series[i].Title = fmt.Sprintf("Series%d", i)
	}
	m.series = append(m.series, make([]db.SeriesProgress, 20)...)
	for i := 5; i < len(m.series); i++ {
		m.series[i] = db.SeriesProgress{ID: int64(i + 1), Title: fmt.Sprintf("Series%d", i)}
	}
	for _, sel := range []int{0, 12, 24} {
		m.seriesIdx = sel
		lines := strings.Split(m.View(), "\n")
		hits := 0
		for y, line := range lines {
			i, ok := m.listRowAt(y, 0, len(m.series), m.seriesIdx)
			if ok {
				hits++
				if !strings.Contains(line, fmt.Sprintf("Series%d ", i)) {
					t.Errorf("sel=%d: line %d = %q, but listRowAt says row %d", sel, y, line, i)
				}
			}
		}
		if hits < 3 {
			t.Errorf("sel=%d: only %d clickable rows found", sel, hits)
		}
	}
}
