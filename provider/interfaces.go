package provider

import (
	"context"
	"time"

	"github.com/cliamp/provider-zvuk/playlist"
)

// Searcher is implemented by providers that support searching for tracks.
type Searcher interface {
	SearchTracks(ctx context.Context, query string, limit int) ([]playlist.Track, error)
}

// ArtistBrowser is implemented by providers that support listing artists
// and their albums.
type ArtistBrowser interface {
	Artists() ([]ArtistInfo, error)
	ArtistAlbums(artistID string) ([]AlbumInfo, error)
}

// AlbumBrowser is implemented by providers that support paginated album
// listing with configurable sort order.
type AlbumBrowser interface {
	AlbumList(sortType string, offset, size int) ([]AlbumInfo, error)
	AlbumSortTypes() []SortType
	DefaultAlbumSort() string
}

// AlbumTrackLoader is implemented by providers that can return the tracks
// of a specific album.
type AlbumTrackLoader interface {
	AlbumTracks(albumID string) ([]playlist.Track, error)
}

// PlaybackReporter is implemented by providers that accept now-playing and
// playback-completion reports for tracks they originated.
type PlaybackReporter interface {
	CanReportPlayback(track playlist.Track) bool
	ReportNowPlaying(track playlist.Track, position time.Duration, canSeek bool) error
	ReportScrobble(track playlist.Track, elapsed, duration time.Duration, canSeek bool) error
}

// TrackFavoriter is implemented by providers that keep a favorite state for
// tracks on their own service.
type TrackFavoriter interface {
	CanFavoriteTrack(track playlist.Track) bool
	SetTrackFavorite(ctx context.Context, track playlist.Track, favorite bool) error
}

// Closer is implemented by providers that hold resources that should be
// released on shutdown.
type Closer interface {
	Close()
}
