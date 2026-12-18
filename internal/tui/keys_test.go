package tui

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"anime-tracker/internal/db"
	"anime-tracker/internal/fetch"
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
