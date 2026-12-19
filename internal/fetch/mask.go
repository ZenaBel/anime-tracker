// Package fetch downloads episodes straight from a direct video URL into the
// library — no torrent client involved. A series remembers the file-name
// mask it was downloaded with, so after the first episode only the URL
// changes: the episode number is filled in automatically.
package fetch

import (
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"

	"anime-tracker/internal/db"
	"anime-tracker/internal/scanner"
)

// DefaultMask is the fallback when a mask can't be derived from the series
// name (see DeriveMask). The extension is left off on purpose: it's taken
// from the URL.
const DefaultMask = "{title} - {n:02}"

var (
	reTrailingTags = regexp.MustCompile(`\s*\[([^\]]*)\]\s*$`)
	reCodec        = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])(HEVC|AVC|AV1|VP9|H\.?26[45]|x26[45])(?:$|[^A-Za-z0-9])`)
)

// DeriveMask builds the episode mask for a series from its folder name, so
// nothing has to be configured by hand. For the naming scheme
//
//	Aishiteru Game wo Owarasetai - AniLiberty [WEB-DL 1080p HEVC]
//
// it gives "Aishiteru_Game_wo_Owarasetai_[{n:02}]_[HEVC]": the title (without
// the " - Source" and "[tags]" suffix) joined with underscores, the episode
// number in brackets, and the codec found in the tags, if any. A name
// without trailing [tags] is used whole (a " - " in it is part of the
// title, not a source); one with no codec just gets no codec bracket.
//
// An empty trailing "[]" ("Show - Studio []") means "work the codec out
// from the video": the mask gets "_[{codec}]", filled in after the
// download from the file itself (see DetectCodec).
func DeriveMask(seriesTitle string) string {
	title := strings.TrimSpace(seriesTitle)
	codec, hadTags, autoCodec := "", false, false
	for {
		m := reTrailingTags.FindStringSubmatchIndex(title)
		if m == nil {
			break
		}
		hadTags = true
		if strings.TrimSpace(title[m[2]:m[3]]) == "" {
			autoCodec = true // an empty "[]": fill the codec in from the file
		}
		if c := reCodec.FindStringSubmatch(title[m[2]:m[3]]); c != nil && codec == "" {
			codec = c[1]
		}
		title = title[:m[0]]
	}
	if hadTags {
		if i := strings.LastIndex(title, " - "); i > 0 {
			title = title[:i] // drop the " - Source" part
		}
	}
	if codec == "" && autoCodec {
		codec = "{codec}"
	}
	base := strings.NewReplacer("/", "_", "\\", "_").Replace(strings.Join(strings.Fields(title), "_"))
	if base == "" {
		return DefaultMask
	}
	mask := base + "_[{n:02}]"
	if codec != "" {
		mask += "_[" + codec + "]"
	}
	return mask
}

var reMaskToken = regexp.MustCompile(`\{(n|title|codec)(?::0*(\d+))?\}`)

// ValidateMask checks that mask can name an episode: it must contain {n}
// (otherwise every episode would overwrite the previous one).
func ValidateMask(mask string) error {
	hasN := false
	for _, m := range reMaskToken.FindAllStringSubmatch(mask, -1) {
		if m[1] == "n" {
			hasN = true
		}
	}
	if !hasN {
		return fmt.Errorf("mask %q has no {n} placeholder for the episode number (e.g. %q)", mask, DefaultMask)
	}
	return nil
}

// RenderMask expands mask for one episode. Placeholders:
//
//	{n}      the episode number
//	{n:02}   the episode number, zero-padded to 2 digits (any width works)
//	{title}  the series title
//	{codec}  the video's codec (HEVC, AVC, AV1, VP9), read from the
//	         downloaded file; codec is what to show until it's known
//
// If the result doesn't end in a known video extension, urlExt (see
// URLExt) is appended, so a mask can omit it.
func RenderMask(mask, title string, n int, urlExt, codec string) (string, error) {
	if codec == "" {
		codec = CodecPending
	}
	if err := ValidateMask(mask); err != nil {
		return "", err
	}
	name := reMaskToken.ReplaceAllStringFunc(mask, func(tok string) string {
		m := reMaskToken.FindStringSubmatch(tok)
		switch m[1] {
		case "title":
			return title
		case "codec":
			return codec
		}
		width := 0
		if m[2] != "" {
			width, _ = strconv.Atoi(m[2])
		}
		return fmt.Sprintf("%0*d", width, n)
	})
	name = strings.TrimSpace(name)
	if strings.ContainsAny(name, "/\\") || name == "" || name == "." || name == ".." {
		return "", fmt.Errorf("mask produced an invalid file name %q", name)
	}
	if !scanner.IsVideoFile(name) {
		name += urlExt
	}
	return name, nil
}

// URLExt returns the video extension of rawURL's path (".mp4" by default
// when the URL has none or an unknown one; ".mkv" for an HLS playlist, which
// is remuxed into Matroska).
func URLExt(rawURL string) string {
	if IsHLS(rawURL) {
		return HLSExt
	}
	if u, err := url.Parse(rawURL); err == nil {
		if ext := strings.ToLower(path.Ext(u.Path)); scanner.IsVideoFile("x"+ext) && ext != "" {
			return ext
		}
	}
	return ".mp4"
}

// NextEpisode returns the number after the highest one already tracked for
// a series (watched episodes whose files were deleted still count, since
// their rows stay in the database), or 1 for a series with none.
func NextEpisode(eps []db.Episode) int {
	next := 1
	for _, ep := range eps {
		if ep.EpisodeNumber != nil && *ep.EpisodeNumber >= next {
			next = *ep.EpisodeNumber + 1
		}
	}
	return next
}
