package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"anime-tracker/internal/db"
	"anime-tracker/internal/scanner"
	"anime-tracker/internal/search"
	"anime-tracker/internal/settings"
	"anime-tracker/internal/statusicon"
)

const (
	leftPaneWidth   = 46
	rightPaneWidth  = 60
	searchPaneWidth = leftPaneWidth + rightPaneWidth
	barWidth        = 10
	epBarWidth      = 6
)

var (
	selectedStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("212"))
	focusedTitle    = lipgloss.NewStyle().Bold(true).Underline(true)
	dimTitle        = lipgloss.NewStyle().Faint(true)
	errStyle        = lipgloss.NewStyle().Foreground(lipgloss.Color("196"))
	helpStyle       = lipgloss.NewStyle().Faint(true)
	leftPaneStyle   = lipgloss.NewStyle().Width(leftPaneWidth).Padding(0, 1)
	rightPaneStyle  = lipgloss.NewStyle().Width(rightPaneWidth).Padding(0, 1)
	searchPaneStyle = lipgloss.NewStyle().Width(searchPaneWidth).Padding(0, 1)
)

// truncate shortens s to at most n runes, appending an ellipsis if cut.
func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n <= 1 {
		return string(r[:n])
	}
	return string(r[:n-1]) + "…"
}

// scrollHoldTicks is how many ticks scrollingText pauses at each end (the
// start, and again once the tail is fully revealed) before continuing —
// long enough to actually read that end before it moves on.
const scrollHoldTicks = 8

// scrollingText renders s within n runes: if it already fits, or the row
// isn't selected, it's just truncate()'d as usual. Otherwise — the
// selected row's content is too wide for its column — it bounces: hold at
// the start, slide forward until the tail is fully visible, hold there,
// then slide back to the start and repeat. Every frame is a real
// contiguous substring of s (no wraparound splice/separator), which reads
// far more naturally than a looping ticker for short list rows.
//
// peek overrides the bounce and jumps straight to the tail — e.g. an RSS
// article title's codec tag (AVC/HEVC) sits at the end and waiting out the
// bounce cycle to see it is tedious; ctrl+e toggles this on demand instead
// of waiting.
func scrollingText(s string, n int, selected bool, tick int, peek bool) string {
	r := []rune(s)
	if !selected || len(r) <= n || n <= 1 {
		return truncate(s, n)
	}

	extra := len(r) - n // how many positions it takes to reveal the tail
	if peek {
		return string(r[extra:])
	}
	cycle := 2*scrollHoldTicks + 2*extra
	phase := tick % cycle

	var pos int
	switch {
	case phase < scrollHoldTicks: // hold at start
		pos = 0
	case phase < scrollHoldTicks+extra: // slide forward to the tail
		pos = phase - scrollHoldTicks
	case phase < 2*scrollHoldTicks+extra: // hold at the tail
		pos = extra
	default: // slide back to the start
		pos = extra - (phase - (2*scrollHoldTicks + extra))
	}

	return string(r[pos : pos+n])
}

// nonListRows is how many lines the layout spends on things that aren't
// list rows: pane title + blank line (2), the blank separator and up to
// two footer lines (help + status/error) below the panes (3), up to two
// scroll indicator lines ("↑ N more" / "↓ N more") within a pane (2), and
// the frame's trailing blank line (1, see View).
const nonListRows = 8

// footerMessageLines counts the message lines the main view's footer shows
// under its fixed "?: help" line: the error/status, plus one each for a
// download and a sync job that have something to say.
func (m Model) footerMessageLines() int {
	n := 0
	if m.err != nil || m.statusMsg != "" {
		n++
	}
	for _, j := range []jobStatus{m.fetchJob, m.syncJob} {
		if j.err != nil || j.text != "" {
			n++
		}
	}
	return n
}

// visibleRows returns how many list rows fit in the current terminal
// height. Falls back to a sane default before the first WindowSizeMsg.
func (m Model) visibleRows() int {
	if m.height <= 0 {
		return 20
	}
	// nonListRows already leaves room for one footer message; more than
	// that (an error plus download/sync lines) would push the frame past
	// the terminal height and Bubble Tea would cut the top off.
	n := m.height - nonListRows - max(0, m.footerMessageLines()-1)
	if n < 3 {
		n = 3
	}
	return n
}

// pageStep is how far PgUp/PgDn move: half the visible rows, like vim's
// ctrl-d/ctrl-u and bubbles' viewport HalfPageDown. A full page would swap
// out the whole list at once and lose your place; half keeps the rows
// around the cursor on screen.
func (m Model) pageStep() int {
	return max(1, m.visibleRows()/2)
}

// visibleWindow returns the [start, end) slice bounds that keep selected
// within a window of at most maxVisible items out of total.
func visibleWindow(total, selected, maxVisible int) (start, end int) {
	if total <= maxVisible {
		return 0, total
	}
	start = selected - maxVisible/2
	if start < 0 {
		start = 0
	}
	end = start + maxVisible
	if end > total {
		end = total
		start = end - maxVisible
	}
	return start, end
}

// View renders the current frame. It always ends with an empty line:
// Bubble Tea's renderer skips lines that didn't change since the last
// frame, and when a frame gets shorter it then erases everything from the
// cursor down — which, if the new last line was one of the skipped ones
// (e.g. "?: help" once an error line below it is dismissed), wipes that
// line from the screen. A trailing blank line is always safe to erase.
func (m Model) View() string {
	return m.view() + "\n"
}

func (m Model) view() string {
	if m.helpActive {
		return m.viewHelp()
	}
	if m.searchActive {
		return m.viewSearch()
	}
	if m.manage.kind != manageNone {
		return m.viewManage()
	}
	if m.settingsActive {
		return m.viewSettings()
	}
	if m.rss.active {
		return m.viewRSS()
	}
	if m.fetch.active {
		return m.viewFetch()
	}

	left := m.viewSeriesPane()
	right := m.viewEpisodesPane()
	body := lipgloss.JoinHorizontal(lipgloss.Top, left, right)

	var footer strings.Builder
	footer.WriteString(helpStyle.Render("?: help  ·  sort: " + m.sortMode.String() + "  ·  filter: " + m.filter.String() + "  ·  q: quit"))
	if m.err != nil {
		footer.WriteString("\n")
		footer.WriteString(errStyle.Render("error: " + m.err.Error()))
	} else if m.statusMsg != "" {
		footer.WriteString("\n")
		footer.WriteString(m.statusMsg)
	}

	for _, job := range []struct {
		name string
		st   jobStatus
	}{{"download", m.fetchJob}, {"sync", m.syncJob}} {
		switch {
		case job.st.err != nil:
			footer.WriteString("\n" + errStyle.Render(job.name+" error: "+job.st.err.Error()))
		case job.st.text != "":
			footer.WriteString("\n" + job.st.text)
		}
	}

	return body + "\n\n" + footer.String()
}

func (m Model) viewSeriesPane() string {
	title := "Series"
	if m.focus == focusSeries {
		title = focusedTitle.Render(title)
	} else {
		title = dimTitle.Render(title)
	}

	var b strings.Builder
	b.WriteString(title)
	b.WriteString("\n\n")

	if len(m.series) == 0 {
		if len(m.allSeries) > 0 {
			b.WriteString(dimTitle.Render("(no series match filter: " + m.filter.String() + " — press f to change)"))
		} else {
			b.WriteString(dimTitle.Render("(no series found — press r to scan)"))
		}
	}

	maxVisible := m.visibleRows()
	start, end := visibleWindow(len(m.series), m.seriesIdx, maxVisible)
	if start > 0 {
		b.WriteString(dimTitle.Render(fmt.Sprintf("  ↑ %d more", start)))
		b.WriteString("\n")
	}
	for i := start; i < end; i++ {
		s := m.series[i]
		titleText := s.Title
		if s.FilesDeleted {
			titleText = "⊘ " + titleText
		}
		title := scrollingText(titleText, 18, i == m.seriesIdx, m.scrollTick, m.peekTail)
		line := fmt.Sprintf("%s %-18s %3d/%-3d", progressBar(s.Watched, s.Total), title, s.Watched, s.Total)
		if i == m.seriesIdx {
			line = selectedStyle.Render("> " + line)
		} else {
			line = "  " + line
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
	if end < len(m.series) {
		b.WriteString(dimTitle.Render(fmt.Sprintf("  ↓ %d more", len(m.series)-end)))
		b.WriteString("\n")
	}

	return leftPaneStyle.Render(b.String())
}

func (m Model) viewEpisodesPane() string {
	title := "Episodes"
	if m.focus == focusEpisodes {
		title = focusedTitle.Render(title)
	} else {
		title = dimTitle.Render(title)
	}

	var b strings.Builder
	b.WriteString(title)
	b.WriteString("\n\n")

	if len(m.episodes) == 0 {
		b.WriteString(dimTitle.Render("(no episodes)"))
	}

	maxVisible := m.visibleRows()
	start, end := visibleWindow(len(m.episodes), m.episodeIdx, maxVisible)
	if start > 0 {
		b.WriteString(dimTitle.Render(fmt.Sprintf("  ↑ %d more", start)))
		b.WriteString("\n")
	}
	for i := start; i < end; i++ {
		ep := m.episodes[i]
		extra := ""
		if ep.Status == db.StatusWatching {
			if pct, ok := ep.ProgressPercent(); ok {
				extra = fmt.Sprintf(" %s %3d%%", percentBar(pct, epBarWidth), pct)
			}
		}
		nameWidth := rightPaneWidth - 6 - len(extra)
		if nameWidth < 10 {
			nameWidth = 10
		}
		line := fmt.Sprintf("%s%s %s", statusicon.Icon(ep.Status), extra, scrollingText(ep.FileName, nameWidth, i == m.episodeIdx, m.scrollTick, m.peekTail))
		if i == m.episodeIdx {
			line = selectedStyle.Render("> " + line)
		} else {
			line = "  " + line
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
	if end < len(m.episodes) {
		b.WriteString(dimTitle.Render(fmt.Sprintf("  ↓ %d more", len(m.episodes)-end)))
		b.WriteString("\n")
	}

	return rightPaneStyle.Render(b.String())
}

func (m Model) viewSearch() string {
	var b strings.Builder
	b.WriteString(focusedTitle.Render("Search"))
	b.WriteString(dimTitle.Render(fmt.Sprintf(" (scope: %s — tab to change)", m.searchScope.String())))
	b.WriteString("\n\n")
	b.WriteString("> " + m.searchQuery + "▌")
	b.WriteString("\n\n")

	if m.searchLoading {
		b.WriteString(dimTitle.Render("loading episodes for search..."))
		b.WriteString("\n")
	}

	if len(m.searchResults) == 0 {
		b.WriteString(dimTitle.Render("(no matches)"))
		b.WriteString("\n")
	}

	maxVisible := m.visibleRows()
	start, end := visibleWindow(len(m.searchResults), m.searchIdx, maxVisible)
	if start > 0 {
		b.WriteString(dimTitle.Render(fmt.Sprintf("  ↑ %d more", start)))
		b.WriteString("\n")
	}
	for i := start; i < end; i++ {
		line := formatSearchResult(m.searchResults[i], i == m.searchIdx, m.scrollTick, m.peekTail)
		if i == m.searchIdx {
			line = selectedStyle.Render("> " + line)
		} else {
			line = "  " + line
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
	if end < len(m.searchResults) {
		b.WriteString(dimTitle.Render(fmt.Sprintf("  ↓ %d more", len(m.searchResults)-end)))
		b.WriteString("\n")
	}

	b.WriteString("\n")
	b.WriteString(helpStyle.Render("type to filter  tab: scope  ↑/↓: move  enter: jump  esc: cancel"))

	return searchPaneStyle.Render(b.String())
}

// helpRow is one "key: description" line in the help overlay.
type helpRow struct {
	key, desc string
}

func (m Model) viewHelp() string {
	var b strings.Builder
	b.WriteString(focusedTitle.Render("Keybindings"))
	b.WriteString("\n\n")

	section := func(title string, rows []helpRow) {
		b.WriteString(dimTitle.Render(title))
		b.WriteString("\n")
		for _, r := range rows {
			b.WriteString(fmt.Sprintf("  %-14s %s\n", r.key, r.desc))
		}
		b.WriteString("\n")
	}

	section("Navigation", []helpRow{
		{"↑/↓, j/k", "move selection"},
		{"PgUp/PgDn", "move selection half a page (also ctrl+u/ctrl+d; works in search and RSS too)"},
		{"Home/End", "jump to the first/last row (also in search and RSS)"},
		{"tab", "switch between the series and episodes panes"},
		{"n", "play the next unwatched episode of the selected series"},
		{"o", "open the selected series' folder in the file manager"},
		{"esc", "dismiss the footer's error/status messages"},
		{"←/→, h/l", "switch between the series and episodes panes"},
		{"enter", "on a series: focus its episodes  ·  on an episode: open/play it"},
		{"space", "toggle the selected episode watched/unwatched"},
		{"p", "play all unwatched episodes of the series as a playlist"},
		{"ctrl+e", "toggle jumping straight to the tail of a truncated name (e.g. RSS codec tags)"},
	})

	section("Mouse", []helpRow{
		{"click", "select a row or focus a pane (search: jump to the result; click anywhere closes this help)"},
		{"double-click", "series: focus its episodes  ·  episode: play  ·  settings: edit  ·  RSS: open feed / download article"},
		{"right-click", "episode: toggle watched  ·  RSS: mark article/feed read"},
		{"wheel", "scroll the list under the pointer (hold shift to select text)"},
	})

	section("Library management", []helpRow{
		{"R", "rename the selected series or episode (renames the file/folder too)"},
		{"D", "delete permanently: file(s) on disk and the database record"},
		{"d", "delete a series' files but keep its record and watch history (series pane)"},
	})

	section("Download from a direct video URL", []helpRow{
		{"u", "open the download form for the selected series (mask + next episode pre-filled; link on the clipboard is filled in; enter)"},
		{"  in the form", "tab/shift+tab: next/prev field · enter: download · esc: cancel"},
		{"  new series", "tab to \"series\" and type its full name; the mask is derived from it (ctrl+n also works)"},
		{"  batch", "paste several URLs (space/newline separated): downloaded one after another as episodes N, N+1, N+2…"},
		{"X", "cancel a running URL download (the partial file resumes next time)"},
	})

	section("Other", []helpRow{
		{"r", "rescan the library"},
		{"s", "cycle sort mode"},
		{"f, F", "cycle series filter forward/back (all, unwatched, watching, not-started, completed, deleted)"},
		{"/", "search series and episodes"},
		{"c", "settings"},
		{"g", "RSS feed browser"},
		{"S", "sync downloads from qBittorrent"},
		{"q, ctrl+c", "quit"},
	})

	b.WriteString(helpStyle.Render("press any key to close"))

	return searchPaneStyle.Render(b.String())
}

func (m Model) viewManage() string {
	var b strings.Builder

	switch m.manage.kind {
	case manageRenameSeries:
		s, _ := m.selectedSeries()
		b.WriteString(focusedTitle.Render("Rename series"))
		b.WriteString("\n\n")
		b.WriteString(dimTitle.Render("current: " + s.Title))
		b.WriteString("\n> " + m.manage.input + "▌\n\n")
		b.WriteString(helpStyle.Render("renames the folder on disk too  ·  enter: confirm  esc: cancel"))

	case manageRenameEpisode:
		ep, _ := m.selectedEpisode()
		b.WriteString(focusedTitle.Render("Rename episode"))
		b.WriteString("\n\n")
		b.WriteString(dimTitle.Render("current: " + ep.FileName))
		b.WriteString("\n> " + m.manage.input + "▌\n\n")
		b.WriteString(helpStyle.Render("renames the file on disk too  ·  enter: confirm  esc: cancel"))

	case manageDeleteSeries:
		s, _ := m.selectedSeries()
		b.WriteString(errStyle.Render("Delete series"))
		b.WriteString("\n\n")
		b.WriteString(fmt.Sprintf("Permanently delete %q and all %d episode file(s) from disk?\nThis cannot be undone.", s.Title, s.Total))
		b.WriteString("\n\n")
		b.WriteString(helpStyle.Render("y / enter: confirm  ·  any other key: cancel"))

	case manageDeleteEpisode:
		ep, _ := m.selectedEpisode()
		b.WriteString(errStyle.Render("Delete episode"))
		b.WriteString("\n\n")
		b.WriteString(fmt.Sprintf("Permanently delete %q from disk?\nThis cannot be undone.", ep.FileName))
		b.WriteString("\n\n")
		b.WriteString(helpStyle.Render("y / enter: confirm  ·  any other key: cancel"))

	case manageDeleteSeriesFiles:
		s, _ := m.selectedSeries()
		b.WriteString(errStyle.Render("Delete files (keep record)"))
		b.WriteString("\n\n")
		b.WriteString(fmt.Sprintf("Delete %q's %d episode file(s) from disk to free space?\nThe series and its watch history stay in the database.", s.Title, s.Total))
		b.WriteString("\n\n")
		b.WriteString(helpStyle.Render("y / enter: confirm  ·  any other key: cancel"))
	}

	return searchPaneStyle.Render(b.String())
}

func (m Model) viewSettings() string {
	var b strings.Builder

	if m.settingsEditing {
		key := settings.Keys[m.settingsIdx]
		b.WriteString(focusedTitle.Render("Settings — editing " + key))
		b.WriteString("\n\n")
		display := m.settingsInput
		if key == settings.PasswordKey {
			display = strings.Repeat("•", len([]rune(m.settingsInput)))
		}
		b.WriteString("> " + display + "▌\n\n")
		b.WriteString(helpStyle.Render("enter: save  esc: cancel"))
		return searchPaneStyle.Render(b.String())
	}

	b.WriteString(focusedTitle.Render("Settings"))
	b.WriteString("\n\n")
	if m.settingsLoading {
		b.WriteString(dimTitle.Render("loading..."))
		b.WriteString("\n")
	}

	for i, key := range settings.Keys {
		value, ok := m.settingsValues[key]
		var display string
		switch {
		case !ok || value == "":
			display = dimTitle.Render("(not set)")
		case key == settings.PasswordKey:
			display = "********"
		default:
			display = value
		}
		line := fmt.Sprintf("%-20s %s", key, display)
		if i == m.settingsIdx {
			line = selectedStyle.Render("> " + line)
		} else {
			line = "  " + line
		}
		b.WriteString(line)
		b.WriteString("\n")
	}

	b.WriteString("\n")
	b.WriteString(helpStyle.Render("enter: edit  x: clear  esc: close"))

	return searchPaneStyle.Render(b.String())
}

func (m Model) viewRSS() string {
	left := m.viewRSSFeedsPane()
	right := m.viewRSSArticlesPane()
	body := lipgloss.JoinHorizontal(lipgloss.Top, left, right)

	var footer strings.Builder
	if m.rss.loading {
		footer.WriteString(helpStyle.Render("loading..."))
	} else {
		footer.WriteString(helpStyle.Render("↑/↓ or j/k: move  ←/→ or h/l: switch pane  space: mark read  enter: open/download  esc: close"))
	}
	if m.rss.submitting {
		footer.WriteString("\n")
		footer.WriteString(dimTitle.Render("queuing " + m.rss.article.Title + "..."))
	}
	if m.err != nil {
		footer.WriteString("\n")
		footer.WriteString(errStyle.Render("error: " + m.err.Error()))
	}

	return body + "\n\n" + footer.String()
}

func (m Model) viewRSSFeedsPane() string {
	title := "RSS Feeds"
	if m.rss.focus == rssFocusFeeds {
		title = focusedTitle.Render(title)
	} else {
		title = dimTitle.Render(title)
	}

	var b strings.Builder
	b.WriteString(title)
	b.WriteString("\n\n")

	if len(m.rss.feeds) == 0 && !m.rss.loading {
		b.WriteString(dimTitle.Render("(no feeds)"))
	}

	maxVisible := m.visibleRows()
	start, end := visibleWindow(len(m.rss.feeds), m.rss.feedIdx, maxVisible)
	if start > 0 {
		b.WriteString(dimTitle.Render(fmt.Sprintf("  ↑ %d more", start)))
		b.WriteString("\n")
	}
	for i := start; i < end; i++ {
		f := m.rss.feeds[i]
		line := fmt.Sprintf("%-20s (%d)", scrollingText(f.Name, 20, i == m.rss.feedIdx, m.scrollTick, m.peekTail), f.Unread)
		if i == m.rss.feedIdx {
			line = selectedStyle.Render("> " + line)
		} else {
			line = "  " + line
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
	if end < len(m.rss.feeds) {
		b.WriteString(dimTitle.Render(fmt.Sprintf("  ↓ %d more", len(m.rss.feeds)-end)))
		b.WriteString("\n")
	}

	return leftPaneStyle.Render(b.String())
}

func (m Model) viewRSSArticlesPane() string {
	title := "Articles"
	if m.rss.focus == rssFocusArticles {
		title = focusedTitle.Render(title)
	} else {
		title = dimTitle.Render(title)
	}

	var b strings.Builder
	b.WriteString(title)
	b.WriteString("\n\n")

	articles := m.rss.currentArticles()
	if len(articles) == 0 && !m.rss.loading {
		b.WriteString(dimTitle.Render("(no articles)"))
	}

	maxVisible := m.visibleRows()
	start, end := visibleWindow(len(articles), m.rss.articleIdx, maxVisible)
	if start > 0 {
		b.WriteString(dimTitle.Render(fmt.Sprintf("  ↑ %d more", start)))
		b.WriteString("\n")
	}
	for i := start; i < end; i++ {
		a := articles[i]
		title := scrollingText(a.Title, rightPaneWidth-4, i == m.rss.articleIdx, m.scrollTick, m.peekTail)
		switch {
		case i == m.rss.articleIdx:
			b.WriteString(selectedStyle.Render("> " + title))
		case a.IsRead:
			b.WriteString(dimTitle.Render("  " + title))
		default:
			b.WriteString("  " + title)
		}
		b.WriteString("\n")
	}
	if end < len(articles) {
		b.WriteString(dimTitle.Render(fmt.Sprintf("  ↓ %d more", len(articles)-end)))
		b.WriteString("\n")
	}

	return rightPaneStyle.Render(b.String())
}

func formatSearchResult(r search.Result, selected bool, tick int, peek bool) string {
	if r.Kind == search.KindSeries {
		return fmt.Sprintf("[series]  %-40s %3d/%-3d", scrollingText(r.Series.Title, 40, selected, tick, peek), r.Series.Watched, r.Series.Total)
	}
	return fmt.Sprintf("[episode] %s %-25s %s", statusicon.Icon(r.Episode.Status), truncate(r.Series.Title, 25), scrollingText(r.Episode.FileName, 55, selected, tick, peek))
}

func progressBar(watched, total int) string {
	percent := 0
	if total > 0 {
		percent = watched * 100 / total
	}
	return percentBar(percent, barWidth)
}

func percentBar(percent, width int) string {
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	filled := percent * width / 100
	return "[" + strings.Repeat("#", filled) + strings.Repeat("-", width-filled) + "]"
}

func formatScanSummary(res scanner.Result) string {
	s := fmt.Sprintf("scanned: %d new series, %d new episodes, %d newly watched", res.NewSeries, res.NewEpisodes, res.NewlyWatched)
	if len(res.SkippedSeries) > 0 {
		s += fmt.Sprintf(" (%d skipped, unreadable)", len(res.SkippedSeries))
	}
	return s
}
