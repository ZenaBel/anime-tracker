package fetch

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// Progress is a snapshot of a running download. Total is 0 when the server
// didn't say how big the file is.
type Progress struct {
	Done, Total int64
}

// Percent returns 0-100, or -1 if the total is unknown.
func (p Progress) Percent() int {
	if p.Total <= 0 {
		return -1
	}
	return int(p.Done * 100 / p.Total)
}

func (p Progress) String() string {
	if p.Total <= 0 {
		return FormatBytes(p.Done)
	}
	return fmt.Sprintf("%d%% %s/%s", p.Percent(), FormatBytes(p.Done), FormatBytes(p.Total))
}

// FormatBytes renders n as a short human-readable size.
func FormatBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGT"[exp])
}

// httpClient has no overall timeout (episodes are big) but gives up on
// hosts that never answer; ctx cancellation stops a transfer mid-way.
func httpClient() *http.Client {
	return &http.Client{Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 15 * time.Second}).DialContext,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}}
}

const progressInterval = 200 * time.Millisecond

// Download fetches rawURL into dest. Data goes to dest+".part" first and is
// renamed only once complete, so a half-finished file is never mistaken for
// an episode; an existing .part is resumed with a Range request when the
// server supports it. referer, if non-empty, is sent as the Referer header
// (some video CDNs refuse requests that don't carry their site's).
func Download(ctx context.Context, client *http.Client, rawURL, referer, dest string, onProgress func(Progress)) error {
	if client == nil {
		client = httpClient()
	}
	part := dest + ".part"

	resp, offset, err := openResponse(ctx, client, rawURL, referer, part)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	flags := os.O_CREATE | os.O_WRONLY
	if offset > 0 {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}
	f, err := os.OpenFile(part, flags, 0o644)
	if err != nil {
		return fmt.Errorf("opening %s: %w", part, err)
	}

	total := int64(0)
	if resp.ContentLength >= 0 {
		total = offset + resp.ContentLength
	}
	w := &progressWriter{w: f, p: Progress{Done: offset, Total: total}, cb: onProgress}
	_, copyErr := io.Copy(w, resp.Body)
	closeErr := f.Close()
	if copyErr != nil {
		return fmt.Errorf("downloading: %w (partial data kept for resume)", copyErr)
	}
	if closeErr != nil {
		return closeErr
	}
	w.flush()
	if err := os.Rename(part, dest); err != nil {
		return fmt.Errorf("finalizing download: %w", err)
	}
	return nil
}

// openResponse issues the GET, resuming from part's size when possible.
// offset is how many bytes of the file are already on disk and kept.
func openResponse(ctx context.Context, client *http.Client, rawURL, referer, part string) (*http.Response, int64, error) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, 0, fmt.Errorf("%q isn't a valid http(s) URL", rawURL)
	}

	var offset int64
	if st, err := os.Stat(part); err == nil {
		offset = st.Size()
	}

	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, 0, err
		}
		req.Header.Set("User-Agent", "anime-tracker")
		if referer != "" {
			req.Header.Set("Referer", referer)
		}
		if offset > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, 0, fmt.Errorf("requesting %s: %w", u.Host, err)
		}

		switch {
		case resp.StatusCode == http.StatusPartialContent && offset > 0 &&
			strings.HasPrefix(resp.Header.Get("Content-Range"), fmt.Sprintf("bytes %d-", offset)):
			return resp, offset, nil
		case resp.StatusCode == http.StatusOK:
			return resp, 0, nil // server ignored the Range: start over
		case resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && offset > 0:
			resp.Body.Close()
			offset = 0 // stale/oversized .part: retry from scratch
			continue
		default:
			resp.Body.Close()
			if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnauthorized {
				return nil, 0, fmt.Errorf("%s answered %s — the host may require a Referer: `anime-tracker config set fetch.referer https://<site>/` (or --referer)", u.Host, resp.Status)
			}
			return nil, 0, fmt.Errorf("%s answered %s", u.Host, resp.Status)
		}
	}
}

type progressWriter struct {
	w    io.Writer
	p    Progress
	cb   func(Progress)
	last time.Time
}

func (pw *progressWriter) Write(b []byte) (int, error) {
	n, err := pw.w.Write(b)
	pw.p.Done += int64(n)
	if pw.cb != nil && time.Since(pw.last) >= progressInterval {
		pw.last = time.Now()
		pw.cb(pw.p)
	}
	return n, err
}

// flush emits the final snapshot regardless of throttling.
func (pw *progressWriter) flush() {
	if pw.cb != nil {
		pw.cb(pw.p)
	}
}
