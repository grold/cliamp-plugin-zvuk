package playlist

import "strings"

// Track represents a single audio file or HTTP stream.
type Track struct {
	Path         string
	Title        string
	Artist       string
	Album        string
	Genre        string
	Year         int
	TrackNumber  int
	Stream       bool
	Realtime     bool
	Feed         bool
	DurationSecs int
	UserRating   int
	Bookmark     bool
	Restricted   bool
	Unplayable   bool
	DirSourced   bool

	EmbeddedLyrics string
	AlbumArtURL    string

	ProviderMeta map[string]string
}

// Meta returns the value for a provider-specific metadata key, or "" if unset.
func (t Track) Meta(key string) string {
	if t.ProviderMeta == nil {
		return ""
	}
	return t.ProviderMeta[key]
}

// TotalDurationSecs sums DurationSecs across a slice of tracks, skipping
// entries with unknown duration (zero).
func TotalDurationSecs(tracks []Track) int {
	total := 0
	for _, t := range tracks {
		if t.DurationSecs > 0 {
			total += t.DurationSecs
		}
	}
	return total
}

func (t Track) IsLive() bool {
	return t.Realtime
}

// DisplayName returns a formatted display string for the track.
func (t Track) DisplayName() string {
	if t.Artist != "" {
		return t.Artist + " - " + t.Title
	}
	return t.Title
}

const (
	MetaKind      = "kind"
	MetaKindAlbum = "album"
	MetaAlbumID   = "albumID"
)

// IsAlbum reports whether the track is an album placeholder rather than
// something playable on its own.
func (t Track) IsAlbum() bool {
	return t.ProviderMeta[MetaKind] == MetaKindAlbum
}

// AlbumID returns the provider-side album id of an album placeholder.
func (t Track) AlbumID() string {
	if !t.IsAlbum() {
		return ""
	}
	return t.ProviderMeta[MetaAlbumID]
}

func NormalizeHost(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	host = strings.TrimPrefix(host, "www.")
	return strings.TrimPrefix(host, "m.")
}
