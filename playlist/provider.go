package playlist

import "errors"

// ErrNeedsAuth is returned by providers that require interactive sign-in
// before they can be used.
var ErrNeedsAuth = errors.New("sign-in required")

// ErrListChanged is returned when a list changed underneath a load that was
// reading it in pages, so the pages already read can no longer be combined
// into one coherent result. Reopening the list starts a clean load.
var ErrListChanged = errors.New("list changed while loading")

// ErrPlaylistUnchanged is returned by the fn of an UpdatePlaylist call when fn
// made no change. UpdatePlaylist then saves nothing and returns nil.
var ErrPlaylistUnchanged = errors.New("playlist unchanged")

// PlaylistInfo describes a playlist with its name and track count.
type PlaylistInfo struct {
	ID             string
	Name           string
	TrackCount     int
	DurationSecs   int
	Section        string
	DirSourceCount int
	Favorite       bool
}

// Provider is the interface for playlist sources.
type Provider interface {
	Name() string
	Playlists() ([]PlaylistInfo, error)
	Tracks(playlistID string) ([]Track, error)
}

// Authenticator is optionally implemented by providers that require sign-in.
type Authenticator interface {
	Authenticate() error
}

// Refresher is optionally implemented by providers that cache playlist or
// track data and support invalidating that cache.
type Refresher interface {
	Refresh()
}

// RefreshablePlaylist is optionally implemented by Refresher providers whose
// specific playlist IDs remain valid across Refresh() and can be reloaded in
// place.
type RefreshablePlaylist interface {
	Refresher
	CanRefreshPlaylist(id string) bool
}
