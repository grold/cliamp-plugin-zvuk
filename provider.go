package main

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cliamp/provider-zvuk/playlist"
	"github.com/cliamp/provider-zvuk/provider"
	cliamp "github.com/cliamp/provider-zvuk/sdk"
)

var (
	_ playlist.Provider            = (*Provider)(nil)
	_ playlist.RefreshablePlaylist = (*Provider)(nil)
	_ provider.Searcher            = (*Provider)(nil)
	_ provider.ArtistBrowser       = (*Provider)(nil)
	_ provider.AlbumBrowser        = (*Provider)(nil)
	_ provider.AlbumTrackLoader    = (*Provider)(nil)
	_ provider.PlaybackReporter    = (*Provider)(nil)
	_ provider.TrackFavoriter      = (*Provider)(nil)
)

const (
	// TrackURIPrefix is the URI scheme for Sber Zvuk tracks.
	TrackURIPrefix    = "zvuk:track:"
	pluginTrackPrefix = "plugin://zvuk/"

	likedPlaylistID    = "likes"
	wavePlaylistID     = "wave"
	playlistIDPrefix   = "pl:"
	urlTTL             = 45 * time.Second
	maxURLCacheEntries = 1000
	defaultQuality     = "flac"
)

// Config holds settings for the Sber Zvuk provider.
type Config struct {
	Enabled bool
	Token   string
	Quality string
}

// IsSet reports whether the provider should be shown.
func (c Config) IsSet() bool {
	return c.Enabled && strings.TrimSpace(c.Token) != ""
}

type waveState struct {
	tracks       []playlist.Track
	knownIDs     map[string]bool
	extending    bool
	extendedFrom string
	fresh        map[string]bool
	queued       int
}

type urlEntry struct {
	url string
	at  time.Time
}

// Provider implements cliamp provider interfaces for Sber Zvuk.
type Provider struct {
	api     *client
	quality string

	mu            sync.Mutex
	authed        bool
	playlistCache []playlist.PlaylistInfo
	artistCache   []provider.ArtistInfo
	albumCache    []provider.AlbumInfo
	wave          *waveState
	urlCache      map[string]urlEntry
}

// New creates a Sber Zvuk provider. Authentication is verified lazily on first use.
func New(token string, quality ...string) *Provider {
	q := defaultQuality
	if len(quality) > 0 && strings.TrimSpace(quality[0]) != "" {
		q = strings.ToLower(strings.TrimSpace(quality[0]))
	}
	return &Provider{
		api:      newClient(strings.TrimSpace(token)),
		quality:  q,
		urlCache: map[string]urlEntry{},
	}
}

// NewFromConfig returns a provider, or nil when Sber Zvuk is not configured.
func NewFromConfig(cfg Config) *Provider {
	if !cfg.IsSet() {
		return nil
	}
	return New(cfg.Token, cfg.Quality)
}

// Validate checks that token authenticates against the Sber Zvuk API.
func Validate(ctx context.Context, token string) error {
	return validateWithBases(ctx, token, defaultGraphQLURL, defaultTinyBase)
}

func validateWithBases(ctx context.Context, token, graphqlURL, tinyBase string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return fmt.Errorf("zvuk: token is required")
	}
	c := newClient(token)
	c.graphqlURL = graphqlURL
	c.tinyBase = strings.TrimRight(tinyBase, "/")
	_, err := c.verifyAuth(ctx)
	return err
}

func (p *Provider) Name() string { return "Sber Zvuk" }

// Refresh clears cached account, playlist, catalog, wave, and stream URL state.
func (p *Provider) Refresh() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.authed = false
	p.playlistCache = nil
	p.artistCache = nil
	p.albumCache = nil
	p.wave = nil
	p.urlCache = map[string]urlEntry{}
}

// CanRefreshPlaylist reports true only for the ephemeral personal wave.
func (p *Provider) CanRefreshPlaylist(id string) bool {
	return id == wavePlaylistID
}

// ensureAuth verifies the session token on first use without holding p.mu
// during network I/O so ResolveSource is never stalled.
func (p *Provider) ensureAuth(ctx context.Context) error {
	p.mu.Lock()
	authed := p.authed
	p.mu.Unlock()
	if authed {
		return nil
	}
	if _, err := p.api.verifyAuth(ctx); err != nil {
		return err
	}
	p.mu.Lock()
	p.authed = true
	p.mu.Unlock()
	return nil
}

func (p *Provider) markAuthed() {
	p.mu.Lock()
	p.authed = true
	p.mu.Unlock()
}

// Playlists returns Liked Tracks, Сила Звука wave, For You mixes, My Playlists,
// and Saved Playlists.
func (p *Provider) Playlists() ([]playlist.PlaylistInfo, error) {
	p.mu.Lock()
	if p.playlistCache != nil {
		out := append([]playlist.PlaylistInfo(nil), p.playlistCache...)
		p.mu.Unlock()
		return out, nil
	}
	p.mu.Unlock()

	ctx := context.Background()
	col, err := p.api.collectionIDs(ctx)
	if err != nil {
		return nil, err
	}
	p.markAuthed()

	ownIDs, _ := p.api.ownPlaylistIDs(ctx)
	recs, _ := p.api.musicRecommendations(ctx)

	infos := []playlist.PlaylistInfo{
		{
			ID:         likedPlaylistID,
			Name:       "Liked Tracks",
			TrackCount: len(col.Tracks),
			Section:    "My Music",
		},
		{
			ID:      wavePlaylistID,
			Name:    "Сила Звука",
			Section: "My Music",
		},
	}

	seen := map[string]bool{}
	for _, pl := range recs.Playlists {
		id := string(pl.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		infos = append(infos, playlist.PlaylistInfo{
			ID:           playlistIDPrefix + id,
			Name:         playlistTitle(pl.Title),
			TrackCount:   playlistTrackCount(pl),
			DurationSecs: pl.Duration,
			Section:      "Плейлисты для вас",
		})
	}

	allCollectionIDs := mergeUniqueIDs(col.Playlists, mapKeys(ownIDs))
	lists, err := p.api.playlists(ctx, allCollectionIDs)
	if err != nil {
		return nil, err
	}

	var mine, saved []playlist.PlaylistInfo
	for _, list := range lists {
		id := string(list.ID)
		if id == "" {
			continue
		}
		isMine := ownIDs[id]
		info := playlist.PlaylistInfo{
			ID:           playlistIDPrefix + id,
			Name:         playlistTitle(list.Title),
			TrackCount:   playlistTrackCount(list),
			DurationSecs: list.Duration,
			Section:      "Saved Playlists",
		}
		if isMine {
			info.Section = "My Playlists"
			mine = append(mine, info)
		} else if !seen[id] {
			saved = append(saved, info)
		}
		seen[id] = true
	}

	infos = append(infos, mine...)
	infos = append(infos, saved...)

	p.mu.Lock()
	p.playlistCache = append([]playlist.PlaylistInfo(nil), infos...)
	p.mu.Unlock()
	return infos, nil
}

// Tracks returns the tracks of Liked Tracks, Сила Звука, or a playlist.
func (p *Provider) Tracks(playlistID string) ([]playlist.Track, error) {
	playlistID = strings.TrimSpace(playlistID)
	ctx := context.Background()
	if err := p.ensureAuth(ctx); err != nil {
		return nil, err
	}

	switch {
	case playlistID == likedPlaylistID:
		ids, err := p.api.likedTrackIDs(ctx)
		if err != nil {
			return nil, err
		}
		remote, err := p.api.tracks(ctx, ids)
		if err != nil {
			return nil, err
		}
		return p.toPlaylistTracks(remote), nil
	case playlistID == wavePlaylistID:
		return p.loadWave(ctx)
	case strings.HasPrefix(playlistID, playlistIDPrefix):
		id := strings.TrimPrefix(playlistID, playlistIDPrefix)
		if id == "" || strings.ContainsAny(id, "/?#") {
			return nil, fmt.Errorf("zvuk: invalid playlist id %q", playlistID)
		}
		remote, err := p.api.playlistTracks(ctx, id)
		if err != nil {
			return nil, err
		}
		return p.toPlaylistTracks(remote), nil
	default:
		return nil, fmt.Errorf("zvuk: unknown playlist id %q", playlistID)
	}
}

func (p *Provider) loadWave(ctx context.Context) ([]playlist.Track, error) {
	p.mu.Lock()
	if p.wave != nil {
		out := append([]playlist.Track(nil), p.wave.tracks...)
		p.mu.Unlock()
		return out, nil
	}
	p.mu.Unlock()

	w := &waveState{knownIDs: map[string]bool{}}
	const initialBatches = 2
	for i := range initialBatches {
		batch, err := p.api.personalWave(ctx, 15)
		if err != nil {
			if i == 0 {
				return nil, err
			}
			break
		}
		for _, tr := range p.toPlaylistTracks(batch) {
			id := zvukTrackID(tr)
			if id == "" || w.knownIDs[id] {
				continue
			}
			w.knownIDs[id] = true
			w.tracks = append(w.tracks, tr)
		}
	}
	if len(w.tracks) == 0 {
		return nil, fmt.Errorf("zvuk: Сила Звука returned no tracks")
	}

	p.mu.Lock()
	if p.wave == nil {
		p.wave = w
	}
	out := append([]playlist.Track(nil), p.wave.tracks...)
	p.mu.Unlock()
	return out, nil
}

// SearchTracks searches the Sber Zvuk catalog for tracks and expandable albums.
func (p *Provider) SearchTracks(ctx context.Context, query string, limit int) ([]playlist.Track, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, nil
	}
	res, err := p.api.search(ctx, q, limit)
	if err != nil {
		return nil, err
	}
	tracks := p.toPlaylistTracks(res.Tracks)
	albumLimit := len(res.Releases)
	if limit > 0 {
		maxAlbums := max(5, limit/2)
		if albumLimit > maxAlbums {
			albumLimit = maxAlbums
		}
	}
	for _, r := range res.Releases[:albumLimit] {
		id := string(r.ID)
		if id == "" {
			continue
		}
		tracks = append(tracks, playlist.Track{
			Title:       strings.TrimSpace(r.Title),
			Artist:      joinArtists(r.Artists),
			Album:       strings.TrimSpace(r.Title),
			Year:        provider.YearFromDate(r.Date),
			AlbumArtURL: imageURL(r.Image),
			ProviderMeta: map[string]string{
				playlist.MetaKind:    playlist.MetaKindAlbum,
				playlist.MetaAlbumID: id,
			},
		})
	}
	return tracks, nil
}

// Artists returns artists from the user's saved collection, supplemented with
// artists from liked tracks/playlists and personalized recommendations.
func (p *Provider) Artists() ([]provider.ArtistInfo, error) {
	artists, _, err := p.loadCatalog(context.Background())
	return artists, err
}

// loadCatalog builds and caches both artist and album browsing lists in one
// pass so opening Artists and Albums shares API calls and stays gentle on
// rate limits.
func (p *Provider) loadCatalog(ctx context.Context) ([]provider.ArtistInfo, []provider.AlbumInfo, error) {
	p.mu.Lock()
	if p.artistCache != nil && p.albumCache != nil {
		artists := append([]provider.ArtistInfo(nil), p.artistCache...)
		albums := append([]provider.AlbumInfo(nil), p.albumCache...)
		p.mu.Unlock()
		return artists, albums, nil
	}
	p.mu.Unlock()

	col, err := p.api.collectionIDs(ctx)
	if err != nil {
		return nil, nil, err
	}
	p.markAuthed()

	seenArtists := map[string]bool{}
	var artistsOut []provider.ArtistInfo
	addArtist := func(info provider.ArtistInfo) {
		if info.ID == "" || info.Name == "" || seenArtists[info.ID] {
			return
		}
		seenArtists[info.ID] = true
		artistsOut = append(artistsOut, info)
	}

	seenAlbums := map[string]bool{}
	var albumsOut []provider.AlbumInfo
	addAlbum := func(r release) {
		info, ok := toAlbumInfo(r)
		if !ok || seenAlbums[info.ID] {
			return
		}
		seenAlbums[info.ID] = true
		albumsOut = append(albumsOut, info)
	}

	if len(col.Artists) > 0 {
		saved, err := p.api.artists(ctx, col.Artists)
		if err != nil {
			return nil, nil, err
		}
		for _, a := range saved {
			addArtist(provider.ArtistInfo{
				ID:         string(a.ID),
				Name:       strings.TrimSpace(a.Title),
				AlbumCount: len(a.Releases),
			})
		}
	}

	if len(col.Releases) > 0 {
		savedReleases, err := p.api.releasesShort(ctx, col.Releases)
		if err != nil {
			return nil, nil, err
		}
		for _, r := range savedReleases {
			addAlbum(r)
		}
	}

	for _, tr := range p.catalogTracks(ctx, col) {
		for _, a := range tr.Artists {
			addArtist(provider.ArtistInfo{
				ID:   string(a.ID),
				Name: strings.TrimSpace(a.Title),
			})
		}
		if tr.Release != nil {
			addAlbum(*tr.Release)
		}
	}

	if recs, err := p.api.musicRecommendations(ctx); err == nil {
		for _, a := range recs.Artists {
			addArtist(provider.ArtistInfo{
				ID:   string(a.ID),
				Name: strings.TrimSpace(a.Title),
			})
		}
		for _, r := range recs.Releases {
			addAlbum(r)
		}
	}

	p.mu.Lock()
	p.artistCache = append([]provider.ArtistInfo(nil), artistsOut...)
	p.albumCache = append([]provider.AlbumInfo(nil), albumsOut...)
	p.mu.Unlock()
	return artistsOut, albumsOut, nil
}

// catalogTracks returns tracks from the user's liked list (or playlists when
// the user's collection has few items) to supplement artist and album browsing.
func (p *Provider) catalogTracks(ctx context.Context, col collectionIDs) []track {
	var out []track
	if len(col.Tracks) > 0 {
		trackIDs := col.Tracks
		if len(trackIDs) > 100 {
			trackIDs = trackIDs[:100]
		}
		if liked, err := p.api.tracks(ctx, trackIDs); err == nil {
			out = append(out, liked...)
		}
	}
	if len(col.Artists) == 0 || len(col.Releases) == 0 || len(out) < 20 {
		const maxCatalogPlaylists = 2
		for i, pid := range col.Playlists {
			if i >= maxCatalogPlaylists {
				break
			}
			if pts, err := p.api.playlistTracks(ctx, pid); err == nil {
				out = append(out, pts...)
			}
		}
	}
	return out
}

// ArtistAlbums returns all releases for artistID.
func (p *Provider) ArtistAlbums(artistID string) ([]provider.AlbumInfo, error) {
	artistID = strings.TrimSpace(artistID)
	if artistID == "" {
		return nil, fmt.Errorf("zvuk: artist id is required")
	}
	ctx := context.Background()
	if err := p.ensureAuth(ctx); err != nil {
		return nil, err
	}
	releases, err := p.api.artistReleases(ctx, artistID)
	if err != nil {
		return nil, err
	}
	out := make([]provider.AlbumInfo, 0, len(releases))
	for _, r := range releases {
		if info, ok := toAlbumInfo(r); ok {
			if info.ArtistID == "" {
				info.ArtistID = artistID
			}
			out = append(out, info)
		}
	}
	return out, nil
}

// AlbumList returns albums from the user's saved collection, liked tracks, and
// personalized recommendations, sorted and paginated.
func (p *Provider) AlbumList(sortType string, offset, size int) ([]provider.AlbumInfo, error) {
	_, all, err := p.loadCatalog(context.Background())
	if err != nil {
		return nil, err
	}
	sorted := append([]provider.AlbumInfo(nil), all...)
	switch sortType {
	case "newest":
		sort.SliceStable(sorted, func(i, j int) bool {
			if sorted[i].Year != sorted[j].Year {
				return sorted[i].Year > sorted[j].Year
			}
			return strings.ToLower(sorted[i].Name) < strings.ToLower(sorted[j].Name)
		})
	default:
		sort.SliceStable(sorted, func(i, j int) bool {
			li, lj := strings.ToLower(sorted[i].Name), strings.ToLower(sorted[j].Name)
			if li != lj {
				return li < lj
			}
			return sorted[i].ID < sorted[j].ID
		})
	}
	if offset < 0 {
		offset = 0
	}
	if offset >= len(sorted) {
		return []provider.AlbumInfo{}, nil
	}
	sorted = sorted[offset:]
	if size > 0 && size < len(sorted) {
		sorted = sorted[:size]
	}
	return sorted, nil
}

func (p *Provider) AlbumSortTypes() []provider.SortType {
	return []provider.SortType{
		{ID: "name", Label: "By Name"},
		{ID: "newest", Label: "Newest"},
	}
}

func (p *Provider) DefaultAlbumSort() string {
	return "name"
}

// AlbumTracks returns the tracks of release albumID.
func (p *Provider) AlbumTracks(albumID string) ([]playlist.Track, error) {
	albumID = strings.TrimSpace(albumID)
	if albumID == "" {
		return nil, fmt.Errorf("zvuk: album id is required")
	}
	ctx := context.Background()
	if err := p.ensureAuth(ctx); err != nil {
		return nil, err
	}
	releases, err := p.api.releases(ctx, []string{albumID})
	if err != nil {
		return nil, err
	}
	if len(releases) == 0 {
		return nil, fmt.Errorf("zvuk: album %s not found", albumID)
	}
	rel := releases[0]
	genre := joinGenres(rel.Genres)
	relYear := provider.YearFromDate(rel.Date)
	relArt := imageURL(rel.Image)
	relTitle := strings.TrimSpace(rel.Title)

	tracks := p.toPlaylistTracks(rel.Tracks)
	for i := range tracks {
		if tracks[i].TrackNumber <= 0 {
			tracks[i].TrackNumber = i + 1
		}
		if tracks[i].Album == "" {
			tracks[i].Album = relTitle
		}
		if tracks[i].Year == 0 {
			tracks[i].Year = relYear
		}
		if tracks[i].AlbumArtURL == "" {
			tracks[i].AlbumArtURL = relArt
		}
		if tracks[i].Genre == "" {
			tracks[i].Genre = genre
		}
	}
	return tracks, nil
}

// ResolveSource resolves a zvuk:track: URI to a fresh stream URL at play time.
func (p *Provider) ResolveSource(uri string) (string, error) {
	id, ok := strings.CutPrefix(uri, TrackURIPrefix)
	if !ok || id == "" || strings.ContainsAny(id, "/?#") {
		return "", fmt.Errorf("zvuk: invalid track uri %q", uri)
	}
	return p.resolveStreamURL(id, false)
}

func (p *Provider) resolveStreamURL(trackID string, force bool) (string, error) {
	now := time.Now()
	p.mu.Lock()
	if !force {
		if e, ok := p.urlCache[trackID]; ok {
			if now.Sub(e.at) < urlTTL {
				p.mu.Unlock()
				return e.url, nil
			}
			delete(p.urlCache, trackID)
		}
	}
	p.mu.Unlock()

	u, err := p.api.streamURL(context.Background(), trackID, p.quality)
	if err != nil {
		return "", err
	}
	now = time.Now()
	p.mu.Lock()
	for k, e := range p.urlCache {
		if now.Sub(e.at) >= urlTTL {
			delete(p.urlCache, k)
		}
	}
	if len(p.urlCache) >= maxURLCacheEntries {
		clear(p.urlCache)
	}
	p.urlCache[trackID] = urlEntry{url: u, at: now}
	p.mu.Unlock()
	return u, nil
}

// Lyrics fetches synchronized LRC or plain-text lyrics for track.
func (p *Provider) Lyrics(ctx context.Context, track playlist.Track) (string, error) {
	id := zvukTrackID(track)
	if id == "" {
		return "", nil
	}
	return p.api.lyrics(ctx, id)
}

// CanReportPlayback reports whether track belongs to Zvuk.
func (p *Provider) CanReportPlayback(track playlist.Track) bool {
	return zvukTrackID(track) != ""
}

// ReportNowPlaying triggers endless Сила Звука wave extension when the queue
// runs out after the playing track. Sber Zvuk exposes no playback telemetry API.
func (p *Provider) ReportNowPlaying(track playlist.Track, _ time.Duration, _ bool) error {
	p.extendWave(track)
	return nil
}

// ReportScrobble satisfies provider.PlaybackReporter.
func (p *Provider) ReportScrobble(playlist.Track, time.Duration, time.Duration, bool) error {
	return nil
}

func (p *Provider) extendWave(track playlist.Track) {
	id := zvukTrackID(track)
	if id == "" {
		return
	}
	p.mu.Lock()
	w := p.wave
	if w == nil || w.extending || w.extendedFrom == id || !w.knownIDs[id] {
		p.mu.Unlock()
		return
	}
	w.extending = true
	p.mu.Unlock()

	defer func() {
		p.mu.Lock()
		if p.wave == w {
			w.extending = false
		}
		p.mu.Unlock()
	}()

	if !p.queueIsWaveTail(w, id) {
		return
	}

	const maxUnplayableBatches = 3
	for range maxUnplayableBatches {
		batch, err := p.api.personalWave(context.Background(), 15)
		if err != nil || p.waveGone(w) {
			return
		}
		if len(batch) == 0 {
			p.mu.Lock()
			if p.wave == w {
				w.extendedFrom = id
			}
			p.mu.Unlock()
			return
		}

		accepted, seenInBatch, ok := p.enqueuePlayable(w, batch)
		if !ok || p.waveGone(w) {
			return
		}
		p.mu.Lock()
		if p.wave != w {
			p.mu.Unlock()
			return
		}
		for _, sid := range seenInBatch {
			w.knownIDs[sid] = true
		}
		if len(accepted) == 0 {
			p.mu.Unlock()
			continue
		}
		w.tracks = append(w.tracks, accepted...)
		w.extendedFrom = id
		w.fresh = make(map[string]bool, len(accepted))
		for _, tr := range accepted {
			w.fresh[zvukTrackID(tr)] = true
		}
		w.queued = len(w.tracks)
		p.mu.Unlock()
		return
	}
}

func (p *Provider) queueIsWaveTail(w *waveState, playing string) bool {
	more, err := queueHasNext()
	if err != nil || more {
		return false
	}
	var rows []struct {
		Path string            `json:"path"`
		Meta map[string]string `json:"meta"`
	}
	if err := cliamp.Call("queue.list", map[string]any{}, &rows); err != nil || len(rows) == 0 {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.wave != w {
		return false
	}
	if w.fresh[playing] && len(rows) < w.queued {
		return false
	}
	for _, row := range rows {
		id := zvukTrackID(playlist.Track{Path: row.Path, ProviderMeta: row.Meta})
		if !w.knownIDs[id] {
			return false
		}
	}
	return true
}

func (p *Provider) waveGone(w *waveState) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.wave != w
}

func (p *Provider) enqueuePlayable(w *waveState, batch []track) (accepted []playlist.Track, seenIDs []string, ok bool) {
	var playable []playlist.Track
	for _, remote := range batch {
		id := string(remote.ID)
		if id == "" {
			continue
		}
		p.mu.Lock()
		alreadyKnown := w.knownIDs[id]
		p.mu.Unlock()
		if alreadyKnown {
			continue
		}
		converted := p.toPlaylistTracks([]track{remote})
		if len(converted) == 0 || converted[0].Unplayable {
			seenIDs = append(seenIDs, id)
			continue
		}
		playable = append(playable, converted[0])
	}
	for _, item := range playable {
		if p.waveGone(w) {
			return nil, nil, false
		}
		if err := enqueueWaveTrack(item); err != nil {
			if len(accepted) == 0 {
				return nil, nil, false
			}
			break
		}
		accepted = append(accepted, item)
		seenIDs = append(seenIDs, zvukTrackID(item))
	}
	return accepted, seenIDs, true
}

func queueHasNext() (bool, error) {
	var state struct {
		HasNext bool `json:"has_next"`
	}
	if err := cliamp.Call("queue.get", map[string]any{}, &state); err != nil {
		return false, err
	}
	return state.HasNext, nil
}

func enqueueWaveTrack(track playlist.Track) error {
	id := zvukTrackID(track)
	if id == "" {
		return fmt.Errorf("zvuk: track has no id")
	}
	return cliamp.Call("queue.add", map[string]any{
		"track": map[string]any{
			"path":          pluginTrackPrefix + url.PathEscape(id),
			"title":         track.Title,
			"artist":        track.Artist,
			"album":         track.Album,
			"genre":         track.Genre,
			"year":          track.Year,
			"track_number":  track.TrackNumber,
			"duration":      track.DurationSecs,
			"stream":        true,
			"album_art_url": track.AlbumArtURL,
		},
	}, nil)
}

// CanFavoriteTrack reports whether track belongs to Zvuk.
func (p *Provider) CanFavoriteTrack(track playlist.Track) bool {
	return zvukTrackID(track) != ""
}

// SetTrackFavorite likes or unlikes a track in the user's Sber Zvuk collection.
func (p *Provider) SetTrackFavorite(ctx context.Context, track playlist.Track, favorite bool) error {
	id := zvukTrackID(track)
	if id == "" {
		return fmt.Errorf("zvuk: track has no id")
	}
	if err := p.ensureAuth(ctx); err != nil {
		return err
	}
	if favorite {
		return p.api.likeTrack(ctx, id)
	}
	return p.api.unlikeTrack(ctx, id)
}

func (p *Provider) toPlaylistTracks(remote []track) []playlist.Track {
	tracks := make([]playlist.Track, 0, len(remote))
	for _, t := range remote {
		id := string(t.ID)
		if id == "" {
			continue
		}
		var albumTitle, artURL string
		var year int
		var genre string
		if t.Release != nil {
			albumTitle = strings.TrimSpace(t.Release.Title)
			year = provider.YearFromDate(t.Release.Date)
			artURL = imageURL(t.Release.Image)
			genre = joinGenres(t.Release.Genres)
		}
		unplayable := t.Availability != nil && *t.Availability <= 0
		tracks = append(tracks, playlist.Track{
			Path:         TrackURIPrefix + id,
			Title:        strings.TrimSpace(t.Title),
			Artist:       joinArtists(t.Artists),
			Album:        albumTitle,
			Genre:        genre,
			Year:         year,
			TrackNumber:  t.Position,
			AlbumArtURL:  artURL,
			DurationSecs: max(0, t.Duration),
			Unplayable:   unplayable,
			Stream:       true,
			ProviderMeta: map[string]string{provider.MetaZvukID: id},
		})
	}
	return tracks
}

func toAlbumInfo(r release) (provider.AlbumInfo, bool) {
	id := string(r.ID)
	name := strings.TrimSpace(r.Title)
	if id == "" || name == "" {
		return provider.AlbumInfo{}, false
	}
	var artistID string
	if len(r.Artists) > 0 {
		artistID = string(r.Artists[0].ID)
	}
	return provider.AlbumInfo{
		ID:         id,
		Name:       name,
		Artist:     joinArtists(r.Artists),
		ArtistID:   artistID,
		Year:       provider.YearFromDate(r.Date),
		TrackCount: len(r.Tracks),
		Genre:      joinGenres(r.Genres),
		Restricted: r.Availability != nil && *r.Availability <= 0,
	}, true
}

func zvukTrackID(track playlist.Track) string {
	if id := track.Meta(provider.MetaZvukID); id != "" {
		return id
	}
	if id := track.Meta("plugin.track"); id != "" {
		return id
	}
	if rest, ok := strings.CutPrefix(track.Path, pluginTrackPrefix); ok {
		id, err := url.PathUnescape(rest)
		if err != nil || id == "" || strings.ContainsAny(id, "/?#") {
			return ""
		}
		return id
	}
	if rest, ok := strings.CutPrefix(track.Path, TrackURIPrefix); ok && rest != "" && !strings.ContainsAny(rest, "/?#") {
		return rest
	}
	return ""
}

func playlistTitle(raw string) string {
	if name := strings.TrimSpace(raw); name != "" {
		return name
	}
	return "Untitled Playlist"
}

func playlistTrackCount(pl remotePlaylist) int {
	if pl.TrackCount > 0 {
		return pl.TrackCount
	}
	return len(pl.Tracks)
}

func joinArtists(artists []artist) string {
	names := make([]string, 0, len(artists))
	for _, a := range artists {
		if name := strings.TrimSpace(a.Title); name != "" {
			names = append(names, name)
		}
	}
	return strings.Join(names, ", ")
}

func joinGenres(genres []genre) string {
	names := make([]string, 0, len(genres))
	for _, g := range genres {
		if name := strings.TrimSpace(g.Name); name != "" {
			names = append(names, name)
		}
	}
	return strings.Join(names, ", ")
}

func imageURL(img *image) string {
	if img == nil {
		return ""
	}
	raw := strings.TrimSpace(img.Src)
	if raw == "" {
		return ""
	}
	raw = strings.ReplaceAll(raw, "{size}", "400x400")
	switch {
	case strings.HasPrefix(raw, "/"):
		raw = zvukOrigin + raw
	case strings.HasPrefix(raw, "//"):
		raw = "https:" + raw
	case strings.HasPrefix(raw, "http://"):
		raw = "https://" + strings.TrimPrefix(raw, "http://")
	case !strings.HasPrefix(raw, "https://"):
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	q := u.Query()
	if q.Get("size") == "" {
		q.Set("size", "400x400")
		u.RawQuery = q.Encode()
	}
	return u.String()
}

func mergeUniqueIDs(lists ...[]string) []string {
	seen := map[string]bool{}
	var out []string
	for _, l := range lists {
		for _, id := range l {
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func mapKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
