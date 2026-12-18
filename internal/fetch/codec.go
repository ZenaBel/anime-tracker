package fetch

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
)

// CodecPending stands in for {codec} wherever the real codec isn't known
// yet (a preview, or the temporary name used while downloading).
const CodecPending = "auto"

// CodecUnknown is used when the finished file's codec couldn't be read.
const CodecUnknown = "unknown"

// codec signatures: a video sample entry inside an MP4's moov box, or a
// Matroska CodecID string. The earliest one in the data wins.
var codecNeedles = []struct{ needle, name string }{
	{"hvc1", "HEVC"}, {"hev1", "HEVC"},
	{"avc1", "AVC"}, {"avc3", "AVC"},
	{"av01", "AV1"}, {"vp09", "VP9"},
	{"V_MPEGH/ISO/HEVC", "HEVC"}, {"V_MPEG4/ISO/AVC", "AVC"},
	{"V_AV1", "AV1"}, {"V_VP9", "VP9"},
}

var errNoCodec = errors.New("no known video codec found")

func codecIn(b []byte) (string, error) {
	best, bestAt := "", -1
	for _, c := range codecNeedles {
		if i := bytes.Index(b, []byte(c.needle)); i >= 0 && (bestAt < 0 || i < bestAt) {
			best, bestAt = c.name, i
		}
	}
	if bestAt < 0 {
		return "", errNoCodec
	}
	return best, nil
}

const (
	maxMoovBytes = 64 << 20
	mkvHeadBytes = 4 << 20
)

// DetectCodec reads the video codec (HEVC, AVC, AV1 or VP9) straight from
// an MP4 or MKV file's headers — no ffprobe needed. It never reads the
// whole file: only the moov box (MP4) or the first few MiB (MKV).
func DetectCodec(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}

	var magic [4]byte
	if _, err := f.ReadAt(magic[:], 0); err != nil {
		return "", fmt.Errorf("reading %s: %w", path, err)
	}
	if magic == [4]byte{0x1A, 0x45, 0xDF, 0xA3} { // EBML header: Matroska/WebM
		buf := make([]byte, min(st.Size(), mkvHeadBytes))
		if _, err := io.ReadFull(io.NewSectionReader(f, 0, int64(len(buf))), buf); err != nil {
			return "", err
		}
		return codecIn(buf)
	}
	return mp4Codec(f, st.Size())
}

// mp4Codec walks the top-level boxes (seeking past mdat, which is where the
// bulk is) to find moov, which may sit before or after the media data.
func mp4Codec(f io.ReaderAt, size int64) (string, error) {
	for off := int64(0); off+8 <= size; {
		var hdr [16]byte
		if _, err := f.ReadAt(hdr[:8], off); err != nil {
			return "", err
		}
		boxSize, headLen := int64(binary.BigEndian.Uint32(hdr[:4])), int64(8)
		switch boxSize {
		case 1: // 64-bit size follows the type
			if _, err := f.ReadAt(hdr[8:16], off+8); err != nil {
				return "", err
			}
			boxSize, headLen = int64(binary.BigEndian.Uint64(hdr[8:16])), 16
		case 0: // runs to end of file
			boxSize = size - off
		}
		if boxSize < headLen {
			return "", fmt.Errorf("corrupt MP4 box at offset %d", off)
		}
		if string(hdr[4:8]) == "moov" {
			buf := make([]byte, min(boxSize-headLen, maxMoovBytes, size-off-headLen))
			if _, err := f.ReadAt(buf, off+headLen); err != nil && !errors.Is(err, io.EOF) {
				return "", err
			}
			return codecIn(buf)
		}
		off += boxSize
	}
	return "", errNoCodec
}
