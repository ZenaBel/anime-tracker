package fetch

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"anime-tracker/internal/db"
)

// RefererSetting is the settings key holding the default Referer header.
const RefererSetting = "fetch.referer"

// Request describes one episode download.
type Request struct {
	URL string

	// Title is the series' folder name under the library root. DirPath, if
	// set, overrides where that folder is (pass a tracked series' own
	// DirPath so it's found even when it isn't directly under the root).
	Title   string
	DirPath string

	// Mask is the episode file-name mask; "" means the series' saved mask,
	// or one derived from the series name (DeriveMask) if it has none yet.
	Mask string
	// Episode is the episode number; 0 means the next one after the
	// highest already tracked.
	Episode int
	// Referer overrides the fetch.referer setting.
	Referer string
	// Overwrite replaces the episode file if it already exists.
	Overwrite bool
}

// Result describes a finished download.
type Result struct {
	SeriesID  int64
	Title     string
	Episode   int
	Mask      string
	FilePath  string
	Size      int64
	NewSeries bool
}

// Plan is what a Request resolves to before anything is downloaded.
type Plan struct {
	Title    string
	Dir      string
	SeriesID int64 // 0 if the series isn't tracked yet
	Mask     string
	Episode  int
	FileName string
}

// Resolve works out the series, mask, episode number and file name a
// request would use, without touching the network or disk.
func Resolve(ctx context.Context, store *db.Store, libraryRoot string, req Request) (Plan, error) {
	title := strings.TrimSpace(req.Title)
	if title == "" {
		return Plan{}, fmt.Errorf("series title can't be empty")
	}
	if strings.ContainsAny(title, "/\\") || title == "." || title == ".." {
		return Plan{}, fmt.Errorf("series title %q can't contain a path separator", title)
	}
	dir := req.DirPath
	if dir == "" {
		dir = filepath.Join(libraryRoot, title)
	}

	p := Plan{Title: title, Dir: dir, Mask: req.Mask, Episode: req.Episode}
	id, tracked, err := store.SeriesIDByDirPath(ctx, dir)
	if err != nil {
		return Plan{}, err
	}
	if tracked {
		p.SeriesID = id
		if p.Mask == "" {
			if p.Mask, err = store.SeriesFetchMask(ctx, id); err != nil {
				return Plan{}, err
			}
		}
		if p.Episode == 0 {
			eps, err := store.ListEpisodesBySeries(ctx, id)
			if err != nil {
				return Plan{}, err
			}
			p.Episode = NextEpisode(eps)
		}
	}
	if p.Mask == "" {
		p.Mask = DeriveMask(title)
	}
	if p.Episode == 0 {
		p.Episode = 1
	}
	if p.Episode < 0 {
		return Plan{}, fmt.Errorf("episode number can't be negative")
	}
	if p.FileName, err = RenderMask(p.Mask, title, p.Episode, URLExt(req.URL), ""); err != nil {
		return Plan{}, err
	}
	return p, nil
}

// Run downloads req.URL into the series folder as <mask rendered with the
// episode number>, then records the series (creating it if new), the
// episode, and the mask it used so the next download only needs a URL.
func Run(ctx context.Context, store *db.Store, libraryRoot string, req Request, onProgress func(Progress)) (Result, error) {
	plan, err := Resolve(ctx, store, libraryRoot, req)
	if err != nil {
		return Result{}, err
	}
	dest := filepath.Join(plan.Dir, plan.FileName)
	// With {codec} in the mask the final name is only known once the file
	// is here; plan.FileName holds a placeholder name until then.
	needsCodec := strings.Contains(plan.Mask, "{codec}")
	if _, err := os.Stat(dest); err == nil && !req.Overwrite && !needsCodec {
		return Result{}, fmt.Errorf("%s already exists (pass --episode for another number, or --force to overwrite)", dest)
	}

	referer := req.Referer
	if referer == "" {
		referer, _, err = store.GetSetting(ctx, RefererSetting)
		if err != nil {
			return Result{}, err
		}
	}

	if err := os.MkdirAll(plan.Dir, 0o755); err != nil {
		return Result{}, fmt.Errorf("creating series folder: %w", err)
	}
	if IsHLS(req.URL) {
		err = DownloadHLS(ctx, req.URL, referer, dest, onProgress)
	} else {
		err = Download(ctx, nil, req.URL, referer, dest, onProgress)
	}
	if err != nil {
		return Result{}, err
	}
	if needsCodec {
		codec, err := DetectCodec(dest)
		if err != nil {
			codec = CodecUnknown // keep the download; the name says what happened
		}
		final, err := RenderMask(plan.Mask, plan.Title, plan.Episode, URLExt(req.URL), codec)
		if err != nil {
			return Result{}, err
		}
		plan.FileName = final
		finalPath := filepath.Join(plan.Dir, final)
		if _, err := os.Stat(finalPath); err == nil && !req.Overwrite {
			os.Remove(dest)
			return Result{}, fmt.Errorf("%s already exists (pass --episode for another number, or --force to overwrite)", finalPath)
		}
		if err := os.Rename(dest, finalPath); err != nil {
			return Result{}, fmt.Errorf("naming the downloaded file: %w", err)
		}
		dest = finalPath
	}
	info, err := os.Stat(dest)
	if err != nil {
		return Result{}, err
	}

	seriesID, isNew, err := store.UpsertSeries(ctx, plan.Title, plan.Dir)
	if err != nil {
		return Result{}, err
	}
	ep := plan.Episode
	if _, err := store.UpsertEpisodeSeen(ctx, seriesID, dest, plan.FileName, &ep, info.Size(), info.ModTime()); err != nil {
		return Result{}, err
	}
	if err := store.SetSeriesFetchMask(ctx, seriesID, plan.Mask); err != nil {
		return Result{}, err
	}
	return Result{
		SeriesID: seriesID, Title: plan.Title, Episode: ep, Mask: plan.Mask,
		FilePath: dest, Size: info.Size(), NewSeries: isNew,
	}, nil
}
