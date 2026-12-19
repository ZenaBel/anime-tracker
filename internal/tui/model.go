package tui

import (
	"context"
	"sort"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"anime-tracker/internal/clipboard"
	"anime-tracker/internal/db"
	"anime-tracker/internal/fetch"
	"anime-tracker/internal/library"
	"anime-tracker/internal/player"
	"anime-tracker/internal/qbt"
	"anime-tracker/internal/remote"
	"anime-tracker/internal/scanner"
	"anime-tracker/internal/search"
	"anime-tracker/internal/settings"
)

type focusPane int

const (
	focusSeries focusPane = iota
	focusEpisodes
)

var sortCycle = []db.SortMode{db.SortAlphaAsc, db.SortAlphaDesc, db.SortAdded, db.SortLastWatched}

type Model struct {
	store   *db.Store
	rootDir string

	// allSeries is the unfiltered result of the last load; series is what
	// the filter lets through and what the panes/search actually show.
	allSeries []db.SeriesProgress
	series    []db.SeriesProgress
	episodes  []db.Episode

	seriesIdx  int
	episodeIdx int
	focus      focusPane
	sortMode   db.SortMode
	filter     db.SeriesFilter

	width, height int
	statusMsg     string
	err           error

	searchActive      bool
	searchLoading     bool
	searchQuery       string
	searchScope       search.Scope
	searchAllEpisodes []db.Episode
	searchResults     []search.Result
	searchIdx         int

	// pendingEpisodeID, when >0, is the episode a search jump wants
	// selected once its series' episode list finishes loading; consumed
	// (and cleared) by the next episodesLoadedMsg.
	pendingEpisodeID int64

	// restoreSeriesID is the series that was selected last session; the
	// first series load selects it (once) instead of the first row.
	restoreSeriesID int64

	manage manageState

	settingsActive  bool
	settingsLoading bool
	settingsValues  map[string]string
	settingsIdx     int
	settingsEditing bool
	settingsInput   string

	rss rssState

	fetch fetchState

	// Background jobs each get their own status line and error, so one
	// failing (e.g. qBittorrent unreachable during sync) never hides or
	// clobbers another's progress (a running URL download).
	fetchJob, syncJob jobStatus
	syncing           bool

	helpActive bool

	// scrollTick advances on every scrollTickMsg (see scrollTickCmd) and
	// drives the scrolling-text animation for whichever row is currently
	// selected, when its content is too wide for its column.
	scrollTick int

	// peekTail, toggled by ctrl+e, overrides the scrolling-text bounce and
	// jumps straight to the tail of the selected row's text — e.g. to read
	// an RSS article title's codec tag (AVC/HEVC) without waiting out the
	// bounce cycle.
	peekTail bool

	// click is the previous left click, for double-click detection.
	click lastClick
}

// jobStatus is what a background job (URL download, torrent sync) shows in
// the footer: its progress/result text, or the error that stopped it.
type jobStatus struct {
	text string
	err  error
}

func (j jobStatus) set(text string) jobStatus { return jobStatus{text: text} }
func (j jobStatus) fail(err error) jobStatus  { return jobStatus{err: err} }

// scrollTickInterval controls how often the selected row's scrolling-text
// animation advances (see scrollingText in view.go).
const scrollTickInterval = 200 * time.Millisecond

// scrollTickMsg drives the scrolling-text animation; it's scheduled
// continuously for the life of the program (see Init/Update), independent
// of whichever overlay happens to be active.
type scrollTickMsg struct{}

func scrollTickCmd() tea.Cmd {
	return tea.Tick(scrollTickInterval, func(time.Time) tea.Msg { return scrollTickMsg{} })
}

// rssFocus is which of the RSS overlay's two panes has focus,
// mirroring the main view's series/episodes pane split.
type rssFocus int

const (
	rssFocusFeeds rssFocus = iota
	rssFocusArticles
)

// rssFeedGroup is one row in the feeds pane: a real subscribed feed, or
// (as the first entry, Name == rssUnreadFeedName) a synthetic aggregate of
// every unread article across all feeds — matching qBittorrent's own WebUI
// RSS panel, which shows the same "Unread" pseudo-feed above the real
// ones.
type rssFeedGroup struct {
	Name     string
	Unread   int
	Articles []qbt.RSSArticle
}

const rssUnreadFeedName = "Unread"

// groupArticlesByFeed builds the feeds pane's rows from a flat article
// list: the synthetic "Unread" aggregate first, then each real feed
// (alphabetical) with its own full article list (read and unread alike,
// same as selecting a specific feed in qBittorrent's own RSS panel).
func groupArticlesByFeed(all []qbt.RSSArticle) []rssFeedGroup {
	var unread []qbt.RSSArticle
	byFeed := make(map[string][]qbt.RSSArticle)
	var names []string
	for _, a := range all {
		if !a.IsRead {
			unread = append(unread, a)
		}
		if _, ok := byFeed[a.FeedName]; !ok {
			names = append(names, a.FeedName)
		}
		byFeed[a.FeedName] = append(byFeed[a.FeedName], a)
	}
	sort.Strings(names)
	qbt.SortArticlesNewestFirst(unread)

	groups := []rssFeedGroup{{Name: rssUnreadFeedName, Unread: len(unread), Articles: unread}}
	for _, name := range names {
		arts := byFeed[name]
		qbt.SortArticlesNewestFirst(arts)
		unreadCount := 0
		for _, a := range arts {
			if !a.IsRead {
				unreadCount++
			}
		}
		groups = append(groups, rssFeedGroup{Name: name, Unread: unreadCount, Articles: arts})
	}
	return groups
}

// rssState holds the RSS overlay's state; active whenever active is true.
type rssState struct {
	active  bool
	loading bool

	feeds      []rssFeedGroup
	feedIdx    int
	articleIdx int
	focus      rssFocus

	// populated once a download is submitted, for status/error display
	article    qbt.RSSArticle
	submitting bool
}

// currentArticles returns the article list for whichever feed is
// currently selected.
func (r rssState) currentArticles() []qbt.RSSArticle {
	if r.feedIdx < 0 || r.feedIdx >= len(r.feeds) {
		return nil
	}
	return r.feeds[r.feedIdx].Articles
}

// markArticleRead flips IsRead to true (in place, everywhere articleID
// appears — both its real feed's group and the synthetic "Unread"
// aggregate carry their own copy) and adjusts each affected group's
// Unread count. A no-op if the article is already read or not found.
func (r *rssState) markArticleRead(articleID string) {
	for gi := range r.feeds {
		for ai := range r.feeds[gi].Articles {
			a := &r.feeds[gi].Articles[ai]
			if a.ID == articleID && !a.IsRead {
				a.IsRead = true
				r.feeds[gi].Unread--
			}
		}
	}
}

// markGroupRead marks every currently-unread article in feeds[groupIdx] as
// read, cascading to every other group's own copy of the same articles
// (see markArticleRead) — used for the feeds pane's "mark this whole
// feed/Unread read" action.
func (r *rssState) markGroupRead(groupIdx int) {
	if groupIdx < 0 || groupIdx >= len(r.feeds) {
		return
	}
	var ids []string
	for _, a := range r.feeds[groupIdx].Articles {
		if !a.IsRead {
			ids = append(ids, a.ID)
		}
	}
	for _, id := range ids {
		r.markArticleRead(id)
	}
}

// distinctUnreadFeedNames returns the unique RSSArticle.FeedName values
// among articles' currently-unread ones — the real qBittorrent feeds that
// actually need a MarkRSSFeedRead call. For a single real feed's group
// this is just that one name; for the synthetic "Unread" aggregate it can
// be several, since it spans every subscribed feed.
func distinctUnreadFeedNames(articles []qbt.RSSArticle) []string {
	seen := make(map[string]bool)
	var names []string
	for _, a := range articles {
		if a.IsRead || seen[a.FeedName] {
			continue
		}
		seen[a.FeedName] = true
		names = append(names, a.FeedName)
	}
	return names
}

// manageKind identifies which rename/delete overlay (if any) is active.
type manageKind int

const (
	manageNone manageKind = iota
	manageRenameSeries
	manageRenameEpisode
	manageDeleteSeries
	manageDeleteEpisode
	manageDeleteSeriesFiles
)

// manageState holds the rename/delete overlay's state; it's active
// whenever kind != manageNone. input is the editable new-name buffer for a
// rename; delete confirmations don't use it.
type manageState struct {
	kind  manageKind
	input string
}

func NewModel(store *db.Store, rootDir string) Model {
	return restoreUIState(Model{store: store, rootDir: rootDir, sortMode: db.SortAlphaAsc})
}

func (m Model) Init() tea.Cmd {
	return tea.Batch(loadSeriesCmd(m.store, m.sortMode), scrollTickCmd())
}

func (m Model) selectedSeries() (db.SeriesProgress, bool) {
	if m.seriesIdx < 0 || m.seriesIdx >= len(m.series) {
		return db.SeriesProgress{}, false
	}
	return m.series[m.seriesIdx], true
}

func (m Model) selectedEpisode() (db.Episode, bool) {
	if m.episodeIdx < 0 || m.episodeIdx >= len(m.episodes) {
		return db.Episode{}, false
	}
	return m.episodes[m.episodeIdx], true
}

func (m Model) selectedSearchResult() (search.Result, bool) {
	if m.searchIdx < 0 || m.searchIdx >= len(m.searchResults) {
		return search.Result{}, false
	}
	return m.searchResults[m.searchIdx], true
}

// withSearchResults re-runs the fuzzy search against the current query and
// scope, clamping the selection into the new result count.
func (m Model) withSearchResults() Model {
	m.searchResults = search.Search(m.series, m.searchAllEpisodes, m.searchQuery, m.searchScope)
	if m.searchIdx >= len(m.searchResults) {
		m.searchIdx = max(0, len(m.searchResults)-1)
	}
	return m
}

// jumpToSearchResult closes search and selects r in the normal panes: a
// series result focuses the series pane; an episode result focuses the
// episode pane and selects that exact episode once its series' episode
// list (re)loads.
func (m Model) jumpToSearchResult(r search.Result) (Model, tea.Cmd) {
	m.searchActive = false
	m.seriesIdx = indexByID(m.series, r.Series.ID, func(s db.SeriesProgress) int64 { return s.ID }, m.seriesIdx)

	if r.Kind == search.KindSeries {
		m.focus = focusSeries
		m.episodeIdx = 0
		return m, loadEpisodesCmd(m.store, r.Series.ID)
	}
	m.focus = focusEpisodes
	m.pendingEpisodeID = r.Episode.ID
	return m, loadEpisodesCmd(m.store, r.Series.ID)
}

// withFilteredSeries stores all as the unfiltered series list, applies the
// current filter to it, and reloads the selected series' episodes. The
// selection is tracked by id so it survives the list shrinking or
// reordering. Pass m.allSeries to just re-apply a changed filter.
func (m Model) withFilteredSeries(all []db.SeriesProgress) (Model, tea.Cmd) {
	var selectedID int64
	if s, ok := m.selectedSeries(); ok {
		selectedID = s.ID
	} else if m.restoreSeriesID != 0 {
		selectedID = m.restoreSeriesID
	}
	m.restoreSeriesID = 0
	m.allSeries = all
	m.series = db.FilterSeries(all, m.filter)
	m.seriesIdx = indexByID(m.series, selectedID, func(s db.SeriesProgress) int64 { return s.ID }, m.seriesIdx)

	if s, ok := m.selectedSeries(); ok {
		return m, loadEpisodesCmd(m.store, s.ID)
	}
	m.episodes = nil
	return m, nil
}

func nextSortMode(current db.SortMode) db.SortMode {
	for i, s := range sortCycle {
		if s == current {
			return sortCycle[(i+1)%len(sortCycle)]
		}
	}
	return sortCycle[0]
}

func loadSeriesCmd(store *db.Store, sort db.SortMode) tea.Cmd {
	return func() tea.Msg {
		all, err := store.ListSeriesWithProgress(context.Background(), sort)
		return seriesLoadedMsg{series: all, err: err}
	}
}

func loadEpisodesCmd(store *db.Store, seriesID int64) tea.Cmd {
	return func() tea.Msg {
		eps, err := store.ListEpisodesBySeries(context.Background(), seriesID)
		return episodesLoadedMsg{episodes: eps, err: err}
	}
}

func loadSearchDataCmd(store *db.Store) tea.Cmd {
	return func() tea.Msg {
		eps, err := store.ListAllEpisodes(context.Background())
		return searchDataLoadedMsg{episodes: eps, err: err}
	}
}

func loadSettingsCmd(store *db.Store) tea.Cmd {
	return func() tea.Msg {
		values, err := store.AllSettings(context.Background())
		return settingsLoadedMsg{values: values, err: err}
	}
}

func saveSettingCmd(store *db.Store, key, value string) tea.Cmd {
	return func() tea.Msg {
		return settingsSavedMsg{err: store.SetSetting(context.Background(), key, value)}
	}
}

func unsetSettingCmd(store *db.Store, key string) tea.Cmd {
	return func() tea.Msg {
		return settingsSavedMsg{err: store.UnsetSetting(context.Background(), key)}
	}
}

// loadRSSArticlesCmd fetches every article qBittorrent's own RSS reader
// has already parsed, across every feed; grouping into feeds/unread-count
// happens once it lands (see groupArticlesByFeed).
func loadRSSArticlesCmd(store *db.Store) tea.Cmd {
	return func() tea.Msg {
		ctx := context.Background()
		client, err := settings.Connect(ctx, store)
		if err != nil {
			return rssArticlesLoadedMsg{err: err}
		}
		all, err := client.ListRSSArticles(ctx)
		return rssArticlesLoadedMsg{articles: all, err: err}
	}
}

func submitRSSDownloadCmd(store *db.Store, article qbt.RSSArticle) tea.Cmd {
	return func() tea.Msg {
		ctx := context.Background()
		savePath, err := settings.RemoteDownloadSavePath(ctx, store)
		if err != nil {
			return rssDownloadDoneMsg{err: err}
		}
		client, err := settings.Connect(ctx, store)
		if err != nil {
			return rssDownloadDoneMsg{err: err}
		}
		if err := client.AddTorrent(ctx, article.TorrentURL, savePath, qbt.Tag); err != nil {
			return rssDownloadDoneMsg{err: err}
		}
		_ = client.MarkRSSArticleRead(ctx, article.FeedName, article.ID) // best-effort; the download already succeeded
		return rssDownloadDoneMsg{}
	}
}

// markRSSArticleReadCmd tells qBittorrent an article's been read (space
// key in the RSS overlay); the local state is already updated
// optimistically before this fires (see rssState.markArticleRead).
func markRSSArticleReadCmd(store *db.Store, feedName, articleID string) tea.Cmd {
	return func() tea.Msg {
		ctx := context.Background()
		client, err := settings.Connect(ctx, store)
		if err != nil {
			return rssMarkReadDoneMsg{err: err}
		}
		return rssMarkReadDoneMsg{err: client.MarkRSSArticleRead(ctx, feedName, articleID)}
	}
}

// markRSSFeedsReadCmd marks every one of feedNames fully read (space key
// on the feeds pane) — one MarkRSSFeedRead call per real feed involved,
// stopping at the first failure.
func markRSSFeedsReadCmd(store *db.Store, feedNames []string) tea.Cmd {
	return func() tea.Msg {
		ctx := context.Background()
		client, err := settings.Connect(ctx, store)
		if err != nil {
			return rssMarkReadDoneMsg{err: err}
		}
		for _, name := range feedNames {
			if err := client.MarkRSSFeedRead(ctx, name); err != nil {
				return rssMarkReadDoneMsg{err: err}
			}
		}
		return rssMarkReadDoneMsg{}
	}
}

// syncDownloadsCmd starts pulling finished remote downloads into the
// library in the background and reports the streaming channel; progress
// and the final result arrive via waitForSyncEventCmd.
func syncDownloadsCmd(store *db.Store, libraryRoot string) tea.Cmd {
	return func() tea.Msg {
		ch := remote.SyncDownloadsStream(context.Background(), store, libraryRoot)
		return syncDownloadsStartedMsg{ch: ch}
	}
}

func waitForSyncEventCmd(ch <-chan remote.SyncEvent) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return nil
		}
		return syncEventMsg{ch: ch, event: ev}
	}
}

func openFolderCmd(dir string) tea.Cmd {
	return func() tea.Msg {
		return folderOpenedMsg{dir: dir, err: player.OpenFolder(dir)}
	}
}

func readClipboardCmd() tea.Cmd {
	return func() tea.Msg {
		text, err := clipboard.Read(context.Background())
		if err != nil {
			return clipboardMsg{}
		}
		return clipboardMsg{urls: fetch.ExtractURLs(text)}
	}
}

func scanCmd(store *db.Store, rootDir string) tea.Cmd {
	return func() tea.Msg {
		res, err := scanner.Scan(context.Background(), store, rootDir)
		return scanCompleteMsg{result: res, err: err}
	}
}

// playerOpenCmd launches the player and reports back immediately with
// whether an mpv-IPC completion channel is being tracked; it does not
// block on playback finishing.
func playerOpenCmd(ep db.Episode) tea.Cmd {
	return func() tea.Msg {
		ch, err := player.Open(ep.FilePath)
		return playerLaunchedMsg{ep: ep, ch: ch, err: err}
	}
}

func waitForPlaybackCmd(ep db.Episode, ch <-chan player.PlaybackResult) tea.Cmd {
	return func() tea.Msg {
		result := <-ch
		return playbackFinishedMsg{ep: ep, result: result}
	}
}

func setWatchingCmd(store *db.Store, ep db.Episode) tea.Cmd {
	return func() tea.Msg {
		now := time.Now()
		err := store.SetStatus(context.Background(), ep.ID, db.StatusWatching, &now, nil)
		return actionDoneMsg{err: err}
	}
}

func markWatched(ctx context.Context, store *db.Store, ep db.Episode) error {
	started := ep.StartedAt
	if started == nil {
		now := time.Now()
		started = &now
	}
	now := time.Now()
	if err := store.SetStatus(ctx, ep.ID, db.StatusWatched, started, &now); err != nil {
		return err
	}
	return store.SetPlaybackProgress(ctx, ep.ID, 0, 0) // clear, episode is done
}

func markWatchedCmd(store *db.Store, ep db.Episode) tea.Cmd {
	return func() tea.Msg {
		return actionDoneMsg{err: markWatched(context.Background(), store, ep)}
	}
}

// updateProgressCmd persists the last known mpv playback position for an
// episode, so a progress bar can be rendered for it.
func updateProgressCmd(store *db.Store, episodeID int64, positionSecs, durationSecs float64) tea.Cmd {
	return func() tea.Msg {
		if durationSecs <= 0 {
			return actionDoneMsg{}
		}
		return actionDoneMsg{err: store.SetPlaybackProgress(context.Background(), episodeID, positionSecs, durationSecs)}
	}
}

func renameSeriesCmd(store *db.Store, s db.SeriesProgress, newTitle string) tea.Cmd {
	return func() tea.Msg {
		return manageDoneMsg{err: library.RenameSeries(context.Background(), store, s, newTitle)}
	}
}

func deleteSeriesCmd(store *db.Store, s db.SeriesProgress) tea.Cmd {
	return func() tea.Msg {
		return manageDoneMsg{err: library.DeleteSeries(context.Background(), store, s)}
	}
}

// deleteSeriesFilesCmd removes a series' files from disk but keeps its
// watch history in the database (see library.DeleteSeriesFiles).
func deleteSeriesFilesCmd(store *db.Store, s db.SeriesProgress) tea.Cmd {
	return func() tea.Msg {
		return manageDoneMsg{err: library.DeleteSeriesFiles(context.Background(), store, s)}
	}
}

func renameEpisodeCmd(store *db.Store, ep db.Episode, newFileName string) tea.Cmd {
	return func() tea.Msg {
		return manageDoneMsg{err: library.RenameEpisode(context.Background(), store, ep, newFileName)}
	}
}

func deleteEpisodeCmd(store *db.Store, ep db.Episode) tea.Cmd {
	return func() tea.Msg {
		return manageDoneMsg{err: library.DeleteEpisode(context.Background(), store, ep)}
	}
}

func toggleStatusCmd(store *db.Store, ep db.Episode) tea.Cmd {
	return func() tea.Msg {
		ctx := context.Background()
		if ep.Status == db.StatusWatched {
			err := store.SetStatus(ctx, ep.ID, db.StatusNew, nil, nil)
			return actionDoneMsg{err: err}
		}
		return actionDoneMsg{err: markWatched(ctx, store, ep)}
	}
}

// playlistOpenCmd launches episodes as an mpv playlist and reports back
// immediately with the tracking channel; it does not block on the
// playlist finishing.
func playlistOpenCmd(episodes []db.Episode) tea.Cmd {
	return func() tea.Msg {
		paths := make([]string, len(episodes))
		for i, ep := range episodes {
			paths[i] = ep.FilePath
		}
		ch, err := player.OpenPlaylist(paths)
		return playlistLaunchedMsg{episodes: episodes, ch: ch, err: err}
	}
}

func waitForPlaylistItemCmd(episodes []db.Episode, ch <-chan player.PlaylistResult, received int) tea.Cmd {
	return func() tea.Msg {
		result, ok := <-ch
		if !ok {
			return playlistDoneMsg{received: received}
		}
		return playlistItemFinishedMsg{episodes: episodes, ch: ch, result: result, received: received + 1}
	}
}

// playlistItemResultCmd applies one playlist file's outcome to its
// episode: watched episodes are marked done; a still-in-progress one gets
// its status bumped to watching (if it was new) and its position saved.
func playlistItemResultCmd(store *db.Store, ep db.Episode, result player.PlaylistResult) tea.Cmd {
	return func() tea.Msg {
		ctx := context.Background()
		if result.Watched {
			return actionDoneMsg{err: markWatched(ctx, store, ep)}
		}
		if ep.Status == db.StatusNew {
			now := time.Now()
			if err := store.SetStatus(ctx, ep.ID, db.StatusWatching, &now, nil); err != nil {
				return actionDoneMsg{err: err}
			}
		}
		if result.DurationSecs <= 0 {
			return actionDoneMsg{}
		}
		return actionDoneMsg{err: store.SetPlaybackProgress(ctx, ep.ID, result.PositionSecs, result.DurationSecs)}
	}
}
