package tui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"anime-tracker/internal/db"
)

func keys(m Model, s string) Model {
	for _, r := range s {
		var next tea.Model
		if r == ' ' {
			next, _ = m.Update(tea.KeyMsg{Type: tea.KeySpace})
		} else {
			next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		}
		m = next.(Model)
	}
	return m
}

func press(m Model, t tea.KeyType) (Model, tea.Cmd) {
	next, cmd := m.Update(tea.KeyMsg{Type: t})
	return next.(Model), cmd
}

// pump runs cmd and every follow-up it produces until nothing is left,
// feeding each message back through Update.
func pump(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	for cmd != nil {
		msg := cmd()
		if msg == nil {
			return m
		}
		var next tea.Model
		next, cmd = m.Update(msg)
		m = next.(Model)
	}
	return m
}

func TestFetchOverlay_NewSeriesThenNextEpisode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "5")
		w.Write([]byte("video"))
	}))
	defer srv.Close()

	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	store := db.NewStore(conn)
	root := t.TempDir()
	m := NewModel(store, root)

	// Empty library: 'u' opens straight into new-series mode.
	m = keys(m, "u")
	if !m.fetch.active || !m.fetch.newSeries {
		t.Fatalf("overlay state = %+v", m.fetch)
	}
	m = keys(m, "Show")
	m, _ = press(m, tea.KeyTab) // -> mask (keep default)
	m, _ = press(m, tea.KeyTab) // -> episode (keep 1)
	m, _ = press(m, tea.KeyTab) // -> url
	m = keys(m, srv.URL+"/a.mp4")
	if got := m.fetch.preview(); got != "Show_[01].mp4" {
		t.Fatalf("preview = %q", got)
	}
	if v := m.View(); !strings.Contains(v, "saves as: Show_[01].mp4") || !strings.Contains(v, "series:") {
		t.Fatalf("overlay view missing fields:\n%s", v)
	}
	m, cmd := press(m, tea.KeyEnter)
	if m.err != nil || m.fetch.active || !m.fetch.running {
		t.Fatalf("after submit: err=%v state=%+v", m.err, m.fetch)
	}
	m = pump(t, m, cmd)
	if m.fetch.running || m.err != nil {
		t.Fatalf("after run: err=%v running=%v status=%q", m.err, m.fetch.running, m.statusMsg)
	}
	if _, err := os.Stat(filepath.Join(root, "Show", "Show_[01].mp4")); err != nil {
		t.Fatal(err)
	}
	// loadSeriesCmd was returned by the final update and already pumped.
	if len(m.series) != 1 {
		t.Fatalf("series not reloaded: %+v", m.series)
	}

	// Existing series: mask and next episode are pre-filled; only the URL is needed.
	m = keys(m, "u")
	m = pump(t, m, loadFetchDefaultsCmd(store, m.series[0]))
	if m.fetch.newSeries || m.fetch.mask != "Show_[{n:02}]" || m.fetch.episode != "2" || m.fetch.field != fetchFieldURL {
		t.Fatalf("defaults = %+v", m.fetch)
	}
	m = keys(m, srv.URL+"/b.mp4 "+srv.URL+"/c.mp4") // two URLs -> episodes 2 and 3
	m, cmd = press(m, tea.KeyEnter)
	m = pump(t, m, cmd)
	if m.err != nil {
		t.Fatal(m.err)
	}
	for _, name := range []string{"Show_[02].mp4", "Show_[03].mp4"} {
		if _, err := os.Stat(filepath.Join(root, "Show", name)); err != nil {
			t.Error(err)
		}
	}
	eps, _ := store.ListEpisodesBySeries(context.Background(), m.series[0].ID)
	if len(eps) != 3 {
		t.Errorf("tracked %d episodes, want 3", len(eps))
	}
}

// The mask follows the series name as it's typed (until edited by hand).
func TestFetchOverlay_MaskDerivedFromSeriesName(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	m := NewModel(db.NewStore(conn), t.TempDir())
	m = keys(m, "u")
	m = keys(m, "Aishiteru Game wo Owarasetai - AniLiberty [WEB-DL 1080p HEVC]")
	if want := "Aishiteru_Game_wo_Owarasetai_[{n:02}]_[HEVC]"; m.fetch.mask != want {
		t.Fatalf("mask = %q, want %q", m.fetch.mask, want)
	}
	if got := m.fetch.preview(); got != "Aishiteru_Game_wo_Owarasetai_[01]_[HEVC].mp4" {
		t.Fatalf("preview = %q", got)
	}

	// Once the mask is edited by hand, renaming the series stops overriding it.
	m, _ = press(m, tea.KeyTab)
	m = keys(m, "X")
	m, _ = press(m, tea.KeyShiftTab)
	m = keys(m, "!")
	if !strings.HasSuffix(m.fetch.mask, "X") {
		t.Fatalf("hand-edited mask was overwritten: %q", m.fetch.mask)
	}
}

func TestFetchOverlay_Validation(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	m := NewModel(db.NewStore(conn), t.TempDir())
	m = keys(m, "u")

	m, _ = press(m, tea.KeyEnter) // no title, no URL
	if m.err == nil || !m.fetch.active {
		t.Fatal("empty submit should keep the overlay open with an error")
	}
	m = keys(m, "Show")
	m, _ = press(m, tea.KeyTab)
	m.fetch.mask = "no placeholder"
	m, _ = press(m, tea.KeyTab)
	m, _ = press(m, tea.KeyTab)
	m = keys(m, "http://x/y.mp4")
	if m, _ = press(m, tea.KeyEnter); m.err == nil || !m.fetch.active {
		t.Fatal("mask without {n} should be rejected in place")
	}
	if m, _ = press(m, tea.KeyEsc); m.fetch.active {
		t.Fatal("esc should close the overlay")
	}
}

// Typing on the "series" row of an existing series starts a new one,
// without needing the ctrl+n chord (some terminals swallow it).
func TestFetchOverlay_TypingOnSeriesRowStartsNewSeries(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	m := NewModel(db.NewStore(conn), t.TempDir())
	m.fetch = fetchState{active: true, title: "Frieren", dirPath: "/x/Frieren", mask: "{title} - {n:02}", episode: "5", field: fetchFieldURL}

	m = keys(m, "http://x/a.mp4")
	m, _ = press(m, tea.KeyTab) // wraps around to the series row
	if m.fetch.field != fetchFieldTitle || m.fetch.newSeries {
		t.Fatalf("expected focus on the existing series row, got %+v", m.fetch)
	}
	m = keys(m, "Dandadan")
	if !m.fetch.newSeries || m.fetch.title != "Dandadan" || m.fetch.dirPath != "" || m.fetch.episode != "1" {
		t.Fatalf("typing should start a new series: %+v", m.fetch)
	}
	if m.fetch.urls != "http://x/a.mp4" {
		t.Errorf("pasted URL was lost: %q", m.fetch.urls)
	}
}
