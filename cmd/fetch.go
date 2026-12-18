package cmd

import (
	"context"
	"fmt"
	"os"
	"os/signal"

	"github.com/spf13/cobra"

	"anime-tracker/internal/db"
	"anime-tracker/internal/fetch"
)

var (
	fetchCreate  bool
	fetchMask    string
	fetchEpisode int
	fetchReferer string
	fetchForce   bool
	fetchDryRun  bool
)

func init() {
	f := fetchCmd.Flags()
	f.BoolVar(&fetchCreate, "create", false, "treat <series> as the exact title of a NEW series (creates its folder) instead of matching a tracked one")
	f.StringVarP(&fetchMask, "mask", "m", "", `episode file-name mask, e.g. "{title} - {n:02}" (saved for the series; default: its saved mask)`)
	f.IntVarP(&fetchEpisode, "episode", "e", 0, "episode number of the first URL (default: next after the highest tracked); later URLs count up from it")
	f.StringVar(&fetchReferer, "referer", "", "Referer header to send (default: config fetch.referer)")
	f.BoolVar(&fetchForce, "force", false, "overwrite an episode file that already exists")
	f.BoolVar(&fetchDryRun, "dry-run", false, "print the file names that would be written, download nothing")
}

var fetchCmd = &cobra.Command{
	Use:   "fetch <series> <url>...",
	Short: "Download episodes from direct video URLs straight into a series folder",
	Long: `Downloads each <url> into the series' folder, named from the series' mask
with the episode number filled in. The mask is remembered per series, so
after the first download you only pass URLs:

  anime-tracker fetch --create "Aishiteru Game wo Owarasetai - AniLiberty [WEB-DL 1080p HEVC]" <url-of-ep-1>
  anime-tracker fetch aishiteru <url-of-ep-2>
  anime-tracker fetch aishiteru <url-3> <url-4> <url-5>     # a batch: downloaded in turn as eps 3, 4, 5

Without -m the mask is derived from the series name: the title before
" - Source [tags]", spaces as underscores, the episode in brackets and the
codec from the tags — the example above saves
Aishiteru_Game_wo_Owarasetai_[01]_[HEVC].mp4, then [02], [03], ... A name
without trailing [tags] is used whole (Frieren -> Frieren_[01].mp4).
An empty "[]" at the end of the name ("Foo - Studio []") drops the
" - Studio" part and fills the codec in from the downloaded file
(Foo_[01]_[HEVC].mp4). Pass -m to use a different mask instead. Mask placeholders: {n} episode number, {n:02} zero-padded (any width),
{title} the series title, {codec} the video codec read from the file. The extension may be left off — it's taken from
the URL. -e sets the number to start from (e.g. to fill a gap or start at
13 for a second cour); otherwise it continues after the highest episode
already tracked, deleted/watched ones included.

Interrupted downloads leave a ".part" file and resume on the next run.
If the host answers 403, it probably wants a Referer:
  anime-tracker config set fetch.referer https://<site>/`,
	Args: cobra.MinimumNArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		cmd.SilenceUsage = true // runtime failures aren't usage mistakes
		store, cfg, closeStore, err := openStore(cmd)
		if err != nil {
			return err
		}
		defer closeStore()

		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
		defer stop()

		req := fetch.Request{Mask: fetchMask, Episode: fetchEpisode, Referer: fetchReferer, Overwrite: fetchForce}
		if fetchCreate {
			req.Title = args[0]
		} else {
			s, err := findSeriesByQuery(ctx, store, args[0])
			if err != nil {
				return fmt.Errorf("%w (use --create to start a new series)", err)
			}
			req.Title, req.DirPath = s.Title, s.DirPath
		}
		return runFetch(ctx, store, cfg.Dir, req, args[1:])
	},
}

func runFetch(ctx context.Context, store *db.Store, root string, req fetch.Request, urls []string) error {
	if fetchDryRun {
		plans, err := fetch.PlanBatch(ctx, store, root, req, urls)
		if err != nil {
			return err
		}
		for i, p := range plans {
			fmt.Printf("[%d/%d] %s\n", i+1, len(plans), p.FileName)
		}
		fmt.Printf("dry run — %d file(s) would be written to %s (mask %q)\n", len(plans), plans[0].Dir, plans[0].Mask)
		return nil
	}

	results, err := fetch.RunBatch(ctx, store, root, req, urls, func(ev fetch.BatchEvent) {
		switch {
		case ev.Result != nil:
			fmt.Printf("\r  %-40s\n", "")
			if ev.Result.NewSeries {
				fmt.Printf("  new series %q (mask %q)\n", ev.Result.Title, ev.Result.Mask)
			}
			fmt.Printf("  saved %s (%s)\n", ev.Result.FilePath, fetch.FormatBytes(ev.Result.Size))
		case ev.Progress != nil:
			fmt.Printf("\r  %-40s", ev.Progress)
		default:
			fmt.Printf("[%d/%d] %s\n", ev.Index+1, ev.Total, ev.FileName)
		}
	})
	if err != nil {
		fmt.Println()
		return fmt.Errorf("%w (%d of %d downloaded)", err, len(results), len(urls))
	}
	return nil
}
