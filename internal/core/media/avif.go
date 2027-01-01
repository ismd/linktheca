package media

import (
	"encoding/binary"
	"net/http"
)

// detectContentType is http.DetectContentType plus AVIF, which the standard
// library does not recognize.
func detectContentType(b []byte) string {
	if isAVIF(b) {
		return "image/avif"
	}

	return http.DetectContentType(b)
}

// isAVIF reports whether b starts like an AVIF file. Such a file opens with an
// ISO media "ftyp" box: a 4-byte box size, "ftyp", a major brand, a 4-byte
// version, then compatible brands up to the end of the box. AVIF is named by
// the brand "avif", or "avis" for animations, in either place.
func isAVIF(b []byte) bool {
	if len(b) < 16 || string(b[4:8]) != "ftyp" {
		return false
	}

	end := min(uint64(binary.BigEndian.Uint32(b)), uint64(len(b)))

	for i := uint64(8); i+4 <= end; i += 4 {
		if i == 12 {
			continue // the version, not a brand
		}

		if brand := string(b[i : i+4]); brand == "avif" || brand == "avis" {
			return true
		}
	}

	return false
}
