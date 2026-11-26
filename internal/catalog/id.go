// Package catalog provides lossless cross-plugin Subsonic ID encoding and a
// bounded LRU-backed metadata/cover index persisted to disk.
package catalog

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"strings"
)

const (
	KindTrack    = "tr"
	KindAlbum    = "al"
	KindArtist   = "ar"
	KindPlaylist = "pl"
	KindShow     = "sh"
	KindStation  = "st"
	KindBrowse   = "br"
	KindRoot     = "rt"
	KindCover    = "cv"

	idSep = "~"
)

// EncodeID builds a URL-, XML-, JSON-, and filesystem-safe Subsonic ID scoped to pluginID.
// Neither plugin IDs nor raw base64url strings contain '~', making parsing unambiguous.
func EncodeID(kind, pluginID, rawID string) string {
	return kind + idSep + pluginID + idSep + base64.RawURLEncoding.EncodeToString([]byte(rawID))
}

// DecodeID splits a composite ID created by EncodeID.
func DecodeID(id string) (kind, pluginID, rawID string, err error) {
	parts := strings.Split(id, idSep)
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" {
		return "", "", "", errors.New("invalid resource id")
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return "", "", "", errors.New("invalid resource id encoding")
	}
	return parts[0], parts[1], string(b), nil
}

// CoverID deterministically derives a short stable coverArt ID for (pluginID, imageURL).
func CoverID(pluginID, imageURL string) string {
	sum := sha256.Sum256([]byte(pluginID + "\x00" + imageURL))
	return KindCover + idSep + pluginID + idSep + hex.EncodeToString(sum[:12])
}

// IsNumericID reports whether s is a non-empty ASCII decimal string (e.g. MuseAmp's catalog ID contract).
func IsNumericID(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// numericIDBase ensures derived numeric IDs stay in a 12-16 digit range safe for JS/Swift Int64.
const (
	numericIDBase uint64 = 100_000_000_000
	numericIDMask uint64 = (1 << 52) - 1
)

func deriveNumericID(compositeID string) uint64 {
	sum := sha256.Sum256([]byte(compositeID))
	return numericIDBase + (binary.BigEndian.Uint64(sum[:8]) & numericIDMask)
}
