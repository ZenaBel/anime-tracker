package tui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"anime-tracker/internal/db"
	"anime-tracker/internal/fetch"
)

// fetchField is which input of the download-by-URL overlay has focus.
type fetchField int

const (
	fetchFieldTitle fetchField = iota // only editable for a new series
	fetchFieldMask
	fetchFieldEpisode
	fetchFieldURL
)

// fetchState is the "download from direct URL" overlay (key 'u') plus the
// bookkeeping for the one download batch that may run at a time.
//
// For an existing series the mask and next episode number come pre-filled
// from what it was last downloaded with, so the common case is: u, paste
// URL, enter. ctrl+n switches to creating a new series instead.
type fetchState struct {
	active    bool
	loading   bool // pre-filling mask/episode for the selected series
	newSeries bool
	field     fetchField

	title, dirPath string
	mask, episode  string
	urls           string

	// maskEdited is set once the mask was typed by hand; until then it
	// follows the series name (fetch.DeriveMask).
	maskEdited bool

	// clipNote says the URL box was pre-filled from the clipboard; while
	// clipFilled is set (nothing typed since), one Backspace clears it all.
	clipNote   string
	clipFilled bool

	running bool
	cancel  context.CancelFunc
}

// fetchFields lists the inputs shown, in tab order.
func (f fetchState) fetchFields() []fetchField {
	return []fetchField{fetchFieldTitle, fetchFieldMask, fetchFieldEpisode, fetchFieldURL}
}

// asNewSeries switches the overlay from "the selected series" to creating a
// new one: blank title, default mask, episode 1. The pasted URLs are kept.
func (f fetchState) asNewSeries() fetchState {
	return fetchState{active: true, newSeries: true, field: fetchFieldTitle, mask: fetch.DeriveMask(""), episode: "1", urls: f.urls, clipNote: f.clipNote, clipFilled: f.clipFilled}
}

// withDerivedMask re-derives the mask from the series name unless the user
// has taken the mask over.
func (f fetchState) withDerivedMask() fetchState {
	if !f.maskEdited {
		f.mask = fetch.DeriveMask(f.title)
	}
	return f
}

// afterEdit keeps the derived mask in step with whatever was just edited.
func (f fetchState) afterEdit() fetchState {
	switch f.field {
	case fetchFieldMask:
		f.maskEdited = true
	case fetchFieldTitle:
		f = f.withDerivedMask()
	}
	return f
}

func (f fetchState) moveField(delta int) fetchState {
	fields := f.fetchFields()
	idx := 0
	for i, fl := range fields {
		if fl == f.field {
			idx = i
		}
	}
	f.field = fields[(idx+delta+len(fields))%len(fields)]
	return f
}

func (f *fetchState) input() *string {
	switch f.field {
	case fetchFieldTitle:
		return &f.title
	case fetchFieldMask:
		return &f.mask
	case fetchFieldEpisode:
		return &f.episode
	}
	return &f.urls
}

// urlList splits the URL field on whitespace, so several pasted URLs
// (one per line) download as consecutive episodes.
func (f fetchState) urlList() []string { return strings.Fields(f.urls) }

// preview renders the file name the current inputs would produce.
func (f fetchState) preview() string {
	n := 1
	if v, err := strconv.Atoi(strings.TrimSpace(f.episode)); err == nil {
		n = v
	}
	ext := ".mp4"
	if urls := f.urlList(); len(urls) > 0 {
		ext = fetch.URLExt(urls[0])
	}
	name, err := fetch.RenderMask(f.mask, strings.TrimSpace(f.title), n, ext, "")
	if err != nil {
		return "(" + err.Error() + ")"
	}
	return name
}

func (m Model) openFetch() (tea.Model, tea.Cmd) {
	if m.fetch.running {
		m.fetchJob = m.fetchJob.set("a download is already running (X cancels it)")
		return m, nil
	}
	m.err = nil
	s, ok := m.selectedSeries()
	if !ok {
		m.fetch = fetchState{}.asNewSeries()
		return m, readClipboardCmd()
	}
	m.fetch = fetchState{active: true, loading: true, field: fetchFieldURL, title: s.Title, dirPath: s.DirPath, mask: fetch.DeriveMask(s.Title)}
	return m, tea.Batch(loadFetchDefaultsCmd(m.store, s), readClipboardCmd())
}

// handleFetchKey drives the overlay's inputs.
func (m Model) handleFetchKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	f := m.fetch
	switch msg.Type {
	case tea.KeyEsc:
		m.fetch.active = false
		return m, nil

	case tea.KeyTab, tea.KeyDown:
		m.fetch = f.moveField(1)
		return m, nil

	case tea.KeyShiftTab, tea.KeyUp:
		m.fetch = f.moveField(-1)
		return m, nil

	case tea.KeyCtrlN:
		if !f.newSeries {
			m.fetch = f.asNewSeries()
		}
		return m, nil

	case tea.KeyEnter:
		return m.submitFetch()

	case tea.KeyBackspace:
		if f.field == fetchFieldURL && f.clipFilled {
			f.urls, f.clipNote, f.clipFilled = "", "", false
			m.fetch = f
			return m, nil
		}
		if f.field == fetchFieldTitle && !f.newSeries {
			m.fetch = f.asNewSeries() // editing the series name = starting a new series
			return m, nil
		}
		in := f.input()
		if r := []rune(*in); len(r) > 0 {
			*in = string(r[:len(r)-1])
		}
		m.fetch = f.afterEdit()
		return m, nil

	case tea.KeyRunes, tea.KeySpace:
		text := string(msg.Runes)
		if msg.Type == tea.KeySpace {
			text = " "
		}
		// Pasted URL lists arrive with newlines/tabs; keep them as spaces.
		text = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ").Replace(text)
		if f.field == fetchFieldEpisode {
			text = strings.Map(func(r rune) rune {
				if r >= '0' && r <= '9' {
					return r
				}
				return -1
			}, text)
		}
		if f.field == fetchFieldTitle && !f.newSeries {
			f = f.asNewSeries() // typing over the series name = starting a new series
		}
		if f.field == fetchFieldURL {
			f.clipFilled = false // typed over/after the pasted links: edit them normally
		}
		in := f.input()
		*in += text
		m.fetch = f.afterEdit()
		return m, nil
	}
	return m, nil
}

func (m Model) submitFetch() (tea.Model, tea.Cmd) {
	f := m.fetch
	urls := f.urlList()
	if len(urls) == 0 {
		m.err = fmt.Errorf("paste at least one video URL first")
		return m, nil
	}
	if err := fetch.ValidateMask(f.mask); err != nil {
		m.err = err
		return m, nil
	}
	req := fetch.Request{Title: f.title, DirPath: f.dirPath, Mask: f.mask}
	if e := strings.TrimSpace(f.episode); e != "" {
		n, err := strconv.Atoi(e)
		if err != nil {
			m.err = fmt.Errorf("episode must be a number")
			return m, nil
		}
		req.Episode = n
	}
	if f.newSeries && strings.TrimSpace(f.title) == "" {
		m.err = fmt.Errorf("series title can't be empty")
		return m, nil
	}
	// Validate everything that can be checked without the network before
	// closing the overlay, so mistakes stay fixable in place.
	if _, err := fetch.PlanBatch(context.Background(), m.store, m.rootDir, req, urls); err != nil {
		m.err = err
		return m, nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	m.err = nil
	m.fetch = fetchState{running: true, cancel: cancel}
	m.fetchJob = m.fetchJob.set(fmt.Sprintf("starting download of %d file(s)...", len(urls)))
	return m, startFetchCmd(ctx, m.store, m.rootDir, req, urls)
}

// cancelFetch stops a running download; its .part file is kept so the next
// attempt resumes it.
func (m Model) cancelFetch() (tea.Model, tea.Cmd) {
	if m.fetch.running && m.fetch.cancel != nil {
		m.fetch.cancel()
		m.fetchJob = m.fetchJob.set("cancelling download...")
	}
	return m, nil
}

// fetchUpdate is one message from the background download batch.
type fetchUpdate struct {
	ev      fetch.BatchEvent
	done    bool
	results []fetch.Result
	err     error
}

func loadFetchDefaultsCmd(store *db.Store, s db.SeriesProgress) tea.Cmd {
	return func() tea.Msg {
		ctx := context.Background()
		mask, err := store.SeriesFetchMask(ctx, s.ID)
		if err != nil {
			return fetchDefaultsMsg{seriesID: s.ID, err: err}
		}
		eps, err := store.ListEpisodesBySeries(ctx, s.ID)
		return fetchDefaultsMsg{seriesID: s.ID, mask: mask, next: fetch.NextEpisode(eps), err: err}
	}
}

func startFetchCmd(ctx context.Context, store *db.Store, root string, req fetch.Request, urls []string) tea.Cmd {
	return func() tea.Msg {
		ch := make(chan fetchUpdate, 1)
		go func() {
			defer close(ch)
			results, err := fetch.RunBatch(ctx, store, root, req, urls, func(ev fetch.BatchEvent) {
				u := fetchUpdate{ev: ev}
				if ev.Progress != nil {
					// Progress is only cosmetic: drop a tick rather than
					// stall the transfer when the UI is behind.
					select {
					case ch <- u:
					default:
					}
					return
				}
				ch <- u
			})
			ch <- fetchUpdate{done: true, results: results, err: err}
		}()
		return fetchStartedMsg{ch: ch}
	}
}

func waitForFetchCmd(ch <-chan fetchUpdate) tea.Cmd {
	return func() tea.Msg {
		u, ok := <-ch
		if !ok {
			return nil
		}
		return fetchUpdateMsg{ch: ch, update: u}
	}
}

// onFetchUpdate folds one background update into the model's status line.
func (m Model) onFetchUpdate(msg fetchUpdateMsg) (tea.Model, tea.Cmd) {
	u := msg.update
	if !u.done {
		switch {
		case u.ev.Progress != nil:
			m.fetchJob = m.fetchJob.set(fmt.Sprintf("fetching [%d/%d] %s: %s  (X: cancel)", u.ev.Index+1, u.ev.Total, truncate(u.ev.FileName, 40), u.ev.Progress))
		case u.ev.Result != nil:
			m.fetchJob = m.fetchJob.set(fmt.Sprintf("saved %s", filepath.Base(u.ev.Result.FilePath)))
		default:
			m.fetchJob = m.fetchJob.set(fmt.Sprintf("fetching [%d/%d] %s...  (X: cancel)", u.ev.Index+1, u.ev.Total, truncate(u.ev.FileName, 40)))
		}
		return m, waitForFetchCmd(msg.ch)
	}

	m.fetch = fetchState{}
	switch {
	case errors.Is(u.err, context.Canceled):
		m.fetchJob = m.fetchJob.set(fmt.Sprintf("download cancelled after %d file(s) — a partial file is kept and resumes next time", len(u.results)))
	case u.err != nil:
		m.fetchJob = m.fetchJob.fail(u.err)
	default:
		m.fetchJob = m.fetchJob.set(fmt.Sprintf("downloaded %d episode(s) into %s", len(u.results), u.results[len(u.results)-1].Title))
	}
	if len(u.results) > 0 {
		return m, loadSeriesCmd(m.store, m.sortMode)
	}
	return m, nil
}

func (m Model) viewFetch() string {
	f := m.fetch
	var b strings.Builder
	b.WriteString(focusedTitle.Render("Download episode from URL"))
	b.WriteString("\n\n")
	if f.loading {
		b.WriteString(dimTitle.Render("loading series defaults..."))
		b.WriteString("\n\n")
	}

	row := func(field fetchField, label, value string, editable bool) {
		line := fmt.Sprintf("%-9s %s", label, value)
		switch {
		case f.field == field && editable:
			b.WriteString(selectedStyle.Render("> "+line) + "▌")
		case !editable:
			b.WriteString("  " + dimTitle.Render(line))
		default:
			b.WriteString("  " + line)
		}
		b.WriteString("\n")
	}

	if f.newSeries {
		row(fetchFieldTitle, "series:", f.title+dimTitle.Render("   (new series — its folder is created)"), true)
	} else {
		row(fetchFieldTitle, "series:", f.title+dimTitle.Render("   (existing — go here and type to create a new series)"), true)
	}
	row(fetchFieldMask, "mask:", f.mask, true)
	row(fetchFieldEpisode, "episode:", f.episode, true)

	urls := f.urlList()
	if len(urls) <= 1 {
		row(fetchFieldURL, "url:", truncateLeft(f.urls, 80), true)
	} else {
		// Several links: list each on its own line with the episode it
		// will become, so it's clear what was pasted and in what order.
		first, _ := strconv.Atoi(strings.TrimSpace(f.episode))
		if strings.TrimSpace(f.episode) == "" {
			first = 0 // "next": shown as a plain order number below
		}
		header := fmt.Sprintf("urls:     %d links — downloaded in this order, one episode each", len(urls))
		if f.field == fetchFieldURL {
			b.WriteString(selectedStyle.Render("> " + header))
		} else {
			b.WriteString("  " + header)
		}
		b.WriteString("\n")
		from := max(0, len(urls)-8)
		if from > 0 {
			b.WriteString(dimTitle.Render(fmt.Sprintf("      … %d earlier", from)) + "\n")
		}
		for i := from; i < len(urls); i++ {
			label := fmt.Sprintf("#%d", i+1)
			if first > 0 {
				label = fmt.Sprintf("ep %d", first+i)
			}
			line := fmt.Sprintf("      %-6s %s", label, truncateLeft(urls[i], 70))
			if i == len(urls)-1 && f.field == fetchFieldURL {
				line += "▌"
			}
			b.WriteString(line + "\n")
		}
	}

	b.WriteString("\n")
	if f.clipNote != "" {
		b.WriteString(dimTitle.Render(f.clipNote) + "\n")
	}
	b.WriteString(dimTitle.Render("saves as: ") + f.preview())
	if len(urls) > 1 {
		b.WriteString(dimTitle.Render(fmt.Sprintf("  (+%d more, numbered consecutively)", len(urls)-1)))
		b.WriteString("\n" + dimTitle.Render("backspace removes characters from the end of the last link"))
	}
	b.WriteString("\n\n")
	if m.err != nil {
		b.WriteString(errStyle.Render("error: " + m.err.Error()))
		b.WriteString("\n\n")
	}
	hint := "tab/shift+tab: field  ·  enter: download  ·  esc: cancel"
	if f.clipFilled {
		hint = "backspace: clear the pasted links  ·  " + hint
	}
	if !f.newSeries {
		hint += "  ·  ctrl+n: new series"
	}
	b.WriteString(helpStyle.Render(hint))
	b.WriteString("\n")
	b.WriteString(helpStyle.Render("mask: {title} {n} {n:02}  ·  episode blank = next  ·  several URLs = several episodes in a row"))
	return searchPaneStyle.Render(b.String())
}

// truncateLeft keeps the tail of s (where a URL's distinguishing part is),
// prefixing "…" when it had to cut.
func truncateLeft(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return "…" + string(r[len(r)-n+1:])
}
