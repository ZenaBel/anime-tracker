package fetch

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestIsHLS(t *testing.T) {
	for u, want := range map[string]bool{
		"https://h/a/index.m3u8":         true,
		"https://h/a/INDEX.M3U8?token=1": true,
		"https://h/a/b.mp4":              false,
		"https://h/a/b.mp4?x=index.m3u8": false,
		"https://h/a/b":                  false,
	} {
		if got := IsHLS(u); got != want {
			t.Errorf("IsHLS(%q) = %v, want %v", u, got, want)
		}
	}
	if got := URLExt("https://h/a/index.m3u8"); got != ".mkv" {
		t.Errorf("URLExt(m3u8) = %q", got)
	}
}

// makeHLS has ffmpeg produce a tiny HLS stream (3 segments) in a temp dir.
func makeHLS(t *testing.T) string {
	t.Helper()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	out, err := exec.Command(ffmpeg, "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc=size=160x120:rate=10:duration=6",
		"-f", "lavfi", "-i", "sine=duration=6",
		"-c:v", "libx264", "-c:a", "aac", "-f", "hls", "-hls_time", "2",
		"-hls_list_size", "0", "-hls_playlist_type", "vod", filepath.Join(dir, "index.m3u8")).CombinedOutput()
	if err != nil {
		t.Skipf("ffmpeg can't make a test stream: %v\n%s", err, out)
	}
	return dir
}

func TestDownloadHLS(t *testing.T) {
	dir := makeHLS(t)
	var gotReferer string
	fs := http.FileServer(http.Dir(dir))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotReferer = r.Header.Get("Referer")
		fs.ServeHTTP(w, r)
	}))
	defer srv.Close()

	dest := filepath.Join(t.TempDir(), "ep.mkv")
	var last Progress
	if err := DownloadHLS(context.Background(), srv.URL+"/index.m3u8", "https://site/", dest, func(p Progress) { last = p }); err != nil {
		t.Fatal(err)
	}
	if gotReferer != "https://site/" {
		t.Errorf("Referer = %q", gotReferer)
	}
	st, err := os.Stat(dest)
	if err != nil || st.Size() == 0 {
		t.Fatalf("no output: %v", err)
	}
	if _, err := os.Stat(dest + ".part"); err == nil {
		t.Error(".part left behind")
	}
	if last.Done != st.Size() || last.Total != st.Size() {
		t.Errorf("final progress %+v, size %d", last, st.Size())
	}
	if codec, err := DetectCodec(dest); err != nil || codec != "AVC" {
		t.Errorf("DetectCodec = %q, %v", codec, err)
	}
}

func TestDownloadHLSFailureLeavesNothing(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	dest := filepath.Join(t.TempDir(), "ep.mkv")
	if err := DownloadHLS(context.Background(), srv.URL+"/index.m3u8", "", dest, nil); err == nil {
		t.Fatal("want an error for a 404 playlist")
	}
	for _, p := range []string{dest, dest + ".part"} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s exists after failure", p)
		}
	}
}

func TestRunHLSFillsCodecAndRecords(t *testing.T) {
	dir := makeHLS(t)
	srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
	defer srv.Close()
	store := newStore(t)
	lib := t.TempDir()
	res, err := Run(context.Background(), store, lib, Request{
		URL: srv.URL + "/index.m3u8", Title: "Show - Studio []",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := filepath.Base(res.FilePath); got != "Show_[01]_[AVC].mkv" {
		t.Errorf("file = %q", got)
	}
}
