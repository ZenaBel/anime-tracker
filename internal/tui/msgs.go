package tui

import (
	"anime-tracker/internal/db"
	"anime-tracker/internal/player"
	"anime-tracker/internal/qbt"
	"anime-tracker/internal/remote"
	"anime-tracker/internal/scanner"
)

type seriesLoadedMsg struct {
	series []db.SeriesProgress
	err    error
}

type episodesLoadedMsg struct {
	episodes []db.Episode
	err      error
}

type scanCompleteMsg struct {
	result scanner.Result
	err    error
}

type actionDoneMsg struct {
	err error
}

// playerLaunchedMsg reports that the player process has been started.
// ch is non-nil only when mpv IPC playback tracking is active.
type playerLaunchedMsg struct {
	ep  db.Episode
	ch  <-chan player.PlaybackResult
	err error
}

// playbackFinishedMsg reports the mpv IPC result once tracked playback
// ends (either at EOF or by early quit).
type playbackFinishedMsg struct {
	ep     db.Episode
	result player.PlaybackResult
}

// playlistLaunchedMsg reports that an mpv playlist has been started. ch is
// nil if launching failed.
type playlistLaunchedMsg struct {
	episodes []db.Episode // in playlist order; result.FileIndex indexes into this
	ch       <-chan player.PlaylistResult
	err      error
}

// playlistItemFinishedMsg reports one file's result within a still-running
// playlist; ch is carried forward so the handler can keep listening for
// the next one. received counts results seen so far, including this one.
type playlistItemFinishedMsg struct {
	episodes []db.Episode
	ch       <-chan player.PlaylistResult
	result   player.PlaylistResult
	received int
}

// playlistDoneMsg reports that the playlist's result channel closed —
// mpv exited, whether by reaching the end or an early quit. received==0
// means mpv's IPC socket never connected, so nothing was ever tracked.
type playlistDoneMsg struct {
	received int
}

// searchDataLoadedMsg carries every tracked episode, fetched fresh on
// opening search so it can be fuzzy-matched globally (not just within
// whatever series happens to be selected).
type searchDataLoadedMsg struct {
	episodes []db.Episode
	err      error
}

// manageDoneMsg reports the result of a rename/delete action initiated
// from the manage overlay (see model.go's manageState).
type manageDoneMsg struct {
	err error
}

// settingsLoadedMsg carries every stored qBittorrent/SSH setting, fetched
// on opening the settings overlay and again after each edit.
type settingsLoadedMsg struct {
	values map[string]string
	err    error
}

// settingsSavedMsg reports the result of a set/unset from the settings
// overlay.
type settingsSavedMsg struct {
	err error
}

// rssArticlesLoadedMsg carries every unread RSS article qBittorrent's own
// RSS reader has fetched, loaded on opening the RSS overlay.
type rssArticlesLoadedMsg struct {
	articles []qbt.RSSArticle
	err      error
}

// rssDownloadDoneMsg reports the result of submitting a chosen RSS
// article's torrent to the remote qBittorrent.
type rssDownloadDoneMsg struct {
	err error
}

// rssMarkReadDoneMsg reports the result of a manual "mark as read" (space
// key) once qBittorrent's API call returns. The local read state is
// already updated optimistically by the time this arrives; err is only
// surfaced if the API call itself failed.
type rssMarkReadDoneMsg struct {
	err error
}

// syncDownloadsStartedMsg reports that a sync-downloads run has started in
// the background (see the "S" key / `sync-downloads`); ch streams its
// progress and final result.
type syncDownloadsStartedMsg struct {
	ch <-chan remote.SyncEvent
}

// syncEventMsg carries one event read off a syncDownloadsStartedMsg's
// channel — either a progress tick or (event.Done) the final result — with
// ch carried forward so the handler can keep draining it.
// fetchDefaultsMsg carries the saved mask and next episode number used to
// pre-fill the download-by-URL overlay for an existing series.
type fetchDefaultsMsg struct {
	seriesID int64
	mask     string
	next     int
	err      error
}

// fetchStartedMsg reports that a background URL download batch has begun;
// ch streams its progress and final result.
type fetchStartedMsg struct {
	ch <-chan fetchUpdate
}

// fetchUpdateMsg carries one update read off a fetchStartedMsg's channel,
// with ch carried forward so the handler can keep draining it.
type fetchUpdateMsg struct {
	ch     <-chan fetchUpdate
	update fetchUpdate
}

// folderOpenedMsg reports the result of opening a series folder in the OS
// file manager ('o').
type folderOpenedMsg struct {
	dir string
	err error
}

// clipboardMsg carries the http(s) URLs found on the clipboard when the
// download form opened; empty if there were none or it couldn't be read.
type clipboardMsg struct {
	urls []string
}

type syncEventMsg struct {
	ch    <-chan remote.SyncEvent
	event remote.SyncEvent
}
