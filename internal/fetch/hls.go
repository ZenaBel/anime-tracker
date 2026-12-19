package fetch

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"strconv"
	"strings"
	"sync"
)

// HLSExt is the container HLS streams are remuxed into. Matroska takes
// whatever codecs the stream carries without re-encoding (MP4 is pickier),
// and DetectCodec reads it.
const HLSExt = ".mkv"

// IsHLS reports whether rawURL points at an HLS playlist (.m3u8), which has
// to be assembled from many segments rather than fetched as one file.
func IsHLS(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	ext := strings.ToLower(path.Ext(u.Path))
	return ext == ".m3u8" || ext == ".m3u"
}

// ErrNoFFmpeg is returned for HLS URLs when ffmpeg isn't installed.
var ErrNoFFmpeg = errors.New("HLS (.m3u8) downloads need ffmpeg, which wasn't found in PATH — install it (e.g. `sudo dnf install ffmpeg` / `apt install ffmpeg` / `brew install ffmpeg`)")

// DownloadHLS fetches the HLS stream at rawURL into dest as a Matroska file,
// copying the streams as they are (no re-encoding) via ffmpeg. As with
// Download, data goes to dest+".part" first and is renamed once complete.
// ffmpeg can't resume a half-written file, so an interrupted run starts over.
// Progress.Total is an estimate extrapolated from how much of the stream's
// duration has been written.
func DownloadHLS(ctx context.Context, rawURL, referer, dest string, onProgress func(Progress)) error {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%q isn't a valid http(s) URL", rawURL)
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return ErrNoFFmpeg
	}

	part := dest + ".part"
	os.Remove(part)

	args := []string{"-hide_banner", "-nostdin", "-loglevel", "error", "-stats_period", "0.5",
		"-progress", "pipe:1", "-user_agent", "anime-tracker",
		"-reconnect", "1", "-reconnect_streamed", "1", "-reconnect_delay_max", "5"}
	if referer != "" {
		args = append(args, "-headers", "Referer: "+referer+"\r\n")
	}
	args = append(args, "-i", rawURL, "-c", "copy", "-f", "matroska", "-y", part)

	cmd := exec.CommandContext(ctx, ffmpeg, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("starting ffmpeg: %w", err)
	}

	// -loglevel error keeps stderr to real problems; keep the last few lines
	// for the error message.
	var (
		mu     sync.Mutex
		errOut []string
		wg     sync.WaitGroup
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			if line := strings.TrimSpace(sc.Text()); line != "" {
				mu.Lock()
				errOut = append(errOut, line)
				if len(errOut) > 5 {
					errOut = errOut[1:]
				}
				mu.Unlock()
			}
		}
	}()

	durationUs := streamDurationUs(ctx, rawURL, referer)
	var size, outUs int64
	sc := bufio.NewScanner(stdout)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if !ok {
			continue
		}
		switch k {
		case "total_size":
			size, _ = strconv.ParseInt(v, 10, 64)
		case "out_time_us", "out_time_ms": // both are microseconds in ffmpeg
			if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				outUs = n
			}
		case "progress": // marks the end of one snapshot
			if onProgress != nil {
				p := Progress{Done: size}
				if durationUs > 0 && outUs > 0 && size > 0 {
					p.Total = max(size, size*durationUs/outUs)
				}
				onProgress(p)
			}
		}
	}
	wg.Wait()
	waitErr := cmd.Wait()

	if ctx.Err() != nil {
		os.Remove(part)
		return ctx.Err()
	}
	if waitErr != nil {
		os.Remove(part)
		mu.Lock()
		msg := strings.Join(errOut, "; ")
		mu.Unlock()
		if msg == "" {
			msg = waitErr.Error()
		}
		return fmt.Errorf("ffmpeg: %s", msg)
	}
	st, err := os.Stat(part)
	if err != nil || st.Size() == 0 {
		os.Remove(part)
		return fmt.Errorf("ffmpeg produced no output for %s", u.Host)
	}
	if onProgress != nil {
		onProgress(Progress{Done: st.Size(), Total: st.Size()})
	}
	if err := os.Rename(part, dest); err != nil {
		return fmt.Errorf("finalizing download: %w", err)
	}
	return nil
}

// streamDurationUs sums a media playlist's #EXTINF durations (microseconds)
// so progress can show a percentage. It returns 0 — progress then shows only
// the size — for anything it can't read (master playlists, errors).
func streamDurationUs(ctx context.Context, rawURL, referer string) int64 {
	body, err := fetchSmall(ctx, rawURL, referer, 4<<20)
	if err != nil {
		return 0
	}
	var total float64
	for _, line := range strings.Split(body, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "#EXTINF:")
		if !ok {
			continue
		}
		num, _, _ := strings.Cut(rest, ",")
		if s, err := strconv.ParseFloat(strings.TrimSpace(num), 64); err == nil {
			total += s
		}
	}
	return int64(total * 1e6)
}

// fetchSmall GETs rawURL and returns up to limit bytes of the body.
func fetchSmall(ctx context.Context, rawURL, referer string, limit int64) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "anime-tracker")
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	resp, err := httpClient().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s answered %s", req.URL.Host, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	return string(b), err
}
