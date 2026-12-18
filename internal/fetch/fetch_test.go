package fetch

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"anime-tracker/internal/db"
	"anime-tracker/internal/scanner"
)

func newStore(t *testing.T) *db.Store {
	t.Helper()
	conn, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return db.NewStore(conn)
}

func TestRenderMask(t *testing.T) {
	cases := []struct {
		mask, title string
		n           int
		want        string
		wantErr     bool
	}{
		{"{title} - {n:02}", "Frieren", 5, "Frieren - 05.mp4", false},
		{"{title} - {n:02}.mkv", "Frieren", 5, "Frieren - 05.mkv", false},
		{"[Grp] {title} - {n} [1080p]", "X", 12, "[Grp] X - 12 [1080p].mp4", false},
		{"{title} - {n:03}", "Mr. Robot", 7, "Mr. Robot - 007.mp4", false},
		{"{title} - {n:02}", "Show", 123, "Show - 123.mp4", false},
		{"no number", "Show", 1, "", true},
		{"{title}/{n}", "Show", 1, "", true},
	}
	for _, c := range cases {
		got, err := RenderMask(c.mask, c.title, c.n, ".mp4", "")
		if (err != nil) != c.wantErr || got != c.want {
			t.Errorf("RenderMask(%q,%q,%d) = %q, %v; want %q (err=%v)", c.mask, c.title, c.n, got, err, c.want, c.wantErr)
		}
	}
}

func TestDeriveMask(t *testing.T) {
	cases := map[string]string{
		"Aishiteru Game wo Owarasetai - AniLiberty [WEB-DL 1080p HEVC]": "Aishiteru_Game_wo_Owarasetai_[{n:02}]_[HEVC]",
		"Show - Src [WEB-DL 1080p x265]":                                "Show_[{n:02}]_[x265]",
		"Show - Src [WEB-DL 1080p]":                                     "Show_[{n:02}]",
		"Show - Src [1080p] [AVC]":                                      "Show_[{n:02}]_[AVC]",
		"Frieren":                                                       "Frieren_[{n:02}]",
		"Re:Zero - Starting Life":                                       "Re:Zero_-_Starting_Life_[{n:02}]",
		"  Spaced   Out  ":                                              "Spaced_Out_[{n:02}]",
		"":                                                              DefaultMask,
		"Doumo Suki - NDA Studio []":                                    "Doumo_Suki_[{n:02}]_[{codec}]",
		"Doumo Suki - NDA Studio [WEB-DL 1080p] []":                     "Doumo_Suki_[{n:02}]_[{codec}]",
		"Doumo Suki [HEVC] []":                                          "Doumo_Suki_[{n:02}]_[HEVC]",
	}
	for title, want := range cases {
		got := DeriveMask(title)
		if got != want {
			t.Errorf("DeriveMask(%q) = %q, want %q", title, got, want)
		}
		if err := ValidateMask(got); err != nil {
			t.Errorf("DeriveMask(%q) = %q isn't a valid mask: %v", title, got, err)
		}
	}
}

// A series with no saved mask gets one derived from its name, and the file
// it produces parses back to the same episode number (so rescans agree).
func TestRunUsesDerivedMask(t *testing.T) {
	ctx := context.Background()
	store := newStore(t)
	root := t.TempDir()
	srv := serve(t, "video", true, "")
	title := "Aishiteru Game wo Owarasetai - AniLiberty [WEB-DL 1080p HEVC]"

	res, err := Run(ctx, store, root, Request{URL: srv.URL + "/a_2160.mp4", Title: title}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := filepath.Base(res.FilePath); got != "Aishiteru_Game_wo_Owarasetai_[01]_[HEVC].mp4" {
		t.Fatalf("file = %q", got)
	}
	res, err = Run(ctx, store, root, Request{URL: srv.URL + "/b_2160.mp4", Title: title}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := filepath.Base(res.FilePath); got != "Aishiteru_Game_wo_Owarasetai_[02]_[HEVC].mp4" {
		t.Fatalf("file = %q", got)
	}
	if n := scanner.ParseEpisodeNumber(filepath.Base(res.FilePath)); n == nil || *n != 2 {
		t.Fatalf("ParseEpisodeNumber = %v, want 2", n)
	}
}

func TestURLExt(t *testing.T) {
	if got := URLExt("https://h/.%D0%B0s//a/b_2160.MP4?x=1"); got != ".mp4" {
		t.Errorf("got %q", got)
	}
	if got := URLExt("https://h/video"); got != ".mp4" {
		t.Errorf("got %q", got)
	}
	if got := URLExt("https://h/a.mkv"); got != ".mkv" {
		t.Errorf("got %q", got)
	}
}

func TestNextEpisode(t *testing.T) {
	n := func(v int) *int { return &v }
	if got := NextEpisode(nil); got != 1 {
		t.Errorf("empty: %d", got)
	}
	if got := NextEpisode([]db.Episode{{EpisodeNumber: n(3)}, {EpisodeNumber: n(7)}, {}}); got != 8 {
		t.Errorf("got %d", got)
	}
}

func serve(t *testing.T, body string, support206 bool, wantReferer string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if wantReferer != "" && r.Header.Get("Referer") != wantReferer {
			http.Error(w, "no", http.StatusForbidden)
			return
		}
		if rng := r.Header.Get("Range"); rng != "" && support206 {
			var from int
			if _, err := sscanRange(rng, &from); err == nil {
				w.Header().Set("Content-Range", "bytes "+itoa(from)+"-"+itoa(len(body)-1)+"/"+itoa(len(body)))
				w.Header().Set("Content-Length", itoa(len(body)-from))
				w.WriteHeader(http.StatusPartialContent)
				w.Write([]byte(body[from:]))
				return
			}
		}
		w.Header().Set("Content-Length", itoa(len(body)))
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func itoa(n int) string { return strconv.Itoa(n) }

func sscanRange(h string, from *int) (int, error) { return fmt.Sscanf(h, "bytes=%d-", from) }

func TestDownload(t *testing.T) {
	ctx := context.Background()
	body := strings.Repeat("0123456789", 1000)

	t.Run("plain", func(t *testing.T) {
		srv := serve(t, body, true, "")
		dest := filepath.Join(t.TempDir(), "a.mp4")
		var last Progress
		if err := Download(ctx, nil, srv.URL+"/x.mp4", "", dest, func(p Progress) { last = p }); err != nil {
			t.Fatal(err)
		}
		got, _ := os.ReadFile(dest)
		if string(got) != body {
			t.Fatal("content mismatch")
		}
		if last.Done != int64(len(body)) || last.Total != int64(len(body)) {
			t.Errorf("progress = %+v", last)
		}
		if _, err := os.Stat(dest + ".part"); !os.IsNotExist(err) {
			t.Error(".part left behind")
		}
	})

	t.Run("resume", func(t *testing.T) {
		srv := serve(t, body, true, "")
		dest := filepath.Join(t.TempDir(), "a.mp4")
		os.WriteFile(dest+".part", []byte(body[:4000]), 0o644)
		if err := Download(ctx, nil, srv.URL, "", dest, nil); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(dest); string(got) != body {
			t.Fatal("resumed content mismatch")
		}
	})

	t.Run("server ignores range: restarts", func(t *testing.T) {
		srv := serve(t, body, false, "")
		dest := filepath.Join(t.TempDir(), "a.mp4")
		os.WriteFile(dest+".part", []byte("garbage"), 0o644)
		if err := Download(ctx, nil, srv.URL, "", dest, nil); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(dest); string(got) != body {
			t.Fatal("content mismatch")
		}
	})

	t.Run("referer", func(t *testing.T) {
		srv := serve(t, body, true, "https://site.example/")
		dest := filepath.Join(t.TempDir(), "a.mp4")
		err := Download(ctx, nil, srv.URL, "", dest, nil)
		if err == nil || !strings.Contains(err.Error(), "Referer") {
			t.Fatalf("want a Referer hint, got %v", err)
		}
		if err := Download(ctx, nil, srv.URL, "https://site.example/", dest, nil); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("bad url", func(t *testing.T) {
		if err := Download(ctx, nil, "ftp://x/y", "", filepath.Join(t.TempDir(), "a.mp4"), nil); err == nil {
			t.Fatal("expected error")
		}
	})
}

func TestRunRemembersMaskAndCountsEpisodes(t *testing.T) {
	ctx := context.Background()
	store := newStore(t)
	root := t.TempDir()
	srv := serve(t, "video-bytes", true, "")

	res, err := Run(ctx, store, root, Request{URL: srv.URL + "/a_2160.mp4", Title: "Frieren", Mask: "{title} - {n:02}"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Episode != 1 || !res.NewSeries || filepath.Base(res.FilePath) != "Frieren - 01.mp4" {
		t.Fatalf("first result = %+v", res)
	}

	// Second download: no mask, no episode — both come from the first.
	res, err = Run(ctx, store, root, Request{URL: srv.URL + "/b_2160.mp4", Title: "Frieren"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Episode != 2 || res.NewSeries || filepath.Base(res.FilePath) != "Frieren - 02.mp4" {
		t.Fatalf("second result = %+v", res)
	}

	// Explicit number wins; existing file is protected unless Overwrite.
	if _, err := Run(ctx, store, root, Request{URL: srv.URL, Title: "Frieren", Episode: 2}, nil); err == nil {
		t.Fatal("expected already-exists error")
	}
	if _, err := Run(ctx, store, root, Request{URL: srv.URL, Title: "Frieren", Episode: 2, Overwrite: true}, nil); err != nil {
		t.Fatal(err)
	}

	series, _ := store.ListSeriesWithProgress(ctx, db.SortAlphaAsc)
	if len(series) != 1 || series[0].Total != 2 {
		t.Fatalf("series = %+v", series)
	}
}

func TestRunRejectsBadInput(t *testing.T) {
	ctx := context.Background()
	store := newStore(t)
	root := t.TempDir()
	for _, req := range []Request{
		{URL: "http://x/y.mp4", Title: ""},
		{URL: "http://x/y.mp4", Title: "../evil"},
		{URL: "http://x/y.mp4", Title: "Ok", Mask: "no-number"},
	} {
		if _, err := Run(ctx, store, root, req, nil); err == nil {
			t.Errorf("Run(%+v) should fail", req)
		}
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Errorf("failed runs created %d entries in the library", len(entries))
	}
}

// box builds an MP4 box.
func box(typ string, payload []byte) []byte {
	b := make([]byte, 8, 8+len(payload))
	binary.BigEndian.PutUint32(b, uint32(8+len(payload)))
	copy(b[4:], typ)
	return append(b, payload...)
}

// fakeMP4 is just enough structure for DetectCodec: ftyp, a big mdat that
// must be skipped (it even contains a misleading "avc1"), and a moov with a
// sample entry of the given fourcc — before or after the mdat.
func fakeMP4(fourcc string, moovFirst bool) []byte {
	moov := box("moov", box("trak", append([]byte("....mp4a...."), []byte("....."+fourcc+"....")...)))
	mdat := box("mdat", append(bytes.Repeat([]byte{0}, 100000), []byte("avc1")...))
	out := box("ftyp", []byte("isom\x00\x00\x02\x00"))
	if moovFirst {
		return append(append(out, moov...), mdat...)
	}
	return append(append(out, mdat...), moov...)
}

func TestDetectCodec(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, b []byte) string {
		p := filepath.Join(dir, name)
		os.WriteFile(p, b, 0o644)
		return p
	}
	cases := []struct {
		name string
		data []byte
		want string
	}{
		{"hevc-moov-last.mp4", fakeMP4("hvc1", false), "HEVC"},
		{"hevc-hev1.mp4", fakeMP4("hev1", true), "HEVC"},
		{"avc-moov-first.mp4", fakeMP4("avc1", true), "AVC"},
		{"av1.mp4", fakeMP4("av01", false), "AV1"},
		{"x.mkv", append([]byte{0x1A, 0x45, 0xDF, 0xA3}, []byte("....V_MPEGH/ISO/HEVC....")...), "HEVC"},
	}
	for _, c := range cases {
		got, err := DetectCodec(write(c.name, c.data))
		if err != nil || got != c.want {
			t.Errorf("%s: DetectCodec = %q, %v; want %q", c.name, got, err, c.want)
		}
	}
	if _, err := DetectCodec(write("junk.mp4", []byte("not a video at all, really"))); err == nil {
		t.Error("junk should not yield a codec")
	}
	if _, err := DetectCodec(write("tiny.mp4", []byte("ab"))); err == nil {
		t.Error("tiny file should not yield a codec")
	}
}

// "Series - Studio []" => the codec in the file name comes from the video.
func TestRunFillsCodecFromFile(t *testing.T) {
	ctx := context.Background()
	store := newStore(t)
	root := t.TempDir()
	srv := serve(t, string(fakeMP4("hvc1", false)), true, "")
	title := "Doumo Suki na Hito - NDA Studio []"

	plans, err := PlanBatch(ctx, store, root, Request{Title: title}, []string{srv.URL + "/a.mp4"})
	if err != nil || plans[0].FileName != "Doumo_Suki_na_Hito_[01]_[auto].mp4" {
		t.Fatalf("plan = %+v, %v", plans, err)
	}

	res, err := Run(ctx, store, root, Request{URL: srv.URL + "/a.mp4", Title: title}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := filepath.Base(res.FilePath); got != "Doumo_Suki_na_Hito_[01]_[HEVC].mp4" {
		t.Fatalf("file = %q", got)
	}
	res, err = Run(ctx, store, root, Request{URL: srv.URL + "/b.mp4", Title: title}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := filepath.Base(res.FilePath); got != "Doumo_Suki_na_Hito_[02]_[HEVC].mp4" {
		t.Fatalf("second file = %q", got)
	}
	entries, _ := os.ReadDir(filepath.Join(root, title))
	if len(entries) != 2 {
		t.Errorf("expected exactly 2 files (no leftovers), got %d", len(entries))
	}
	eps, _ := store.ListEpisodesBySeries(ctx, res.SeriesID)
	if len(eps) != 2 || eps[1].FileName != "Doumo_Suki_na_Hito_[02]_[HEVC].mp4" {
		t.Errorf("tracked episodes = %+v", eps)
	}
}
