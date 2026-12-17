// Package main implements a playlist.Provider for Sber Zvuk (zvuk.com).
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/cliamp/provider-zvuk/internal/httpclient"
	"github.com/cliamp/provider-zvuk/playlist"
)

const (
	defaultGraphQLURL = "https://zvuk.com/api/v1/graphql"
	defaultTinyBase   = "https://zvuk.com/api/tiny"
	defaultUserAgent  = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/134.0.0.0 Safari/537.36"
	zvukOrigin        = "https://zvuk.com"
	apiTimeout        = 15 * time.Second
	maxResponseBody   = 20 << 20
)

var errBotBlocked = errors.New("zvuk: request blocked by anti-bot protection")

// streamURLGuard validates resolved CDN stream URLs before passing them to the
// player. Tests may override it to point at httptest servers.
var streamURLGuard = func(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("zvuk: refusing unparseable stream URL %q: %w", raw, err)
	}
	if u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return fmt.Errorf("zvuk: refusing untrusted stream URL %q", raw)
	}
	return nil
}

// client is a Zvuk Music API client authenticated via an X-Auth-Token header.
type client struct {
	http       *http.Client
	token      string
	graphqlURL string
	tinyBase   string
}

func newClient(token string) *client {
	return &client{
		http:       httpclient.NewAPI(apiTimeout),
		token:      token,
		graphqlURL: defaultGraphQLURL,
		tinyBase:   defaultTinyBase,
	}
}

func (c *client) setHeaders(req *http.Request) {
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Accept-Language", "ru-RU,ru;q=0.9,en-US;q=0.8,en;q=0.7")
	req.Header.Set("Origin", zvukOrigin)
	req.Header.Set("User-Agent", defaultUserAgent)
	if c.token != "" {
		req.Header.Set("X-Auth-Token", c.token)
	}
	if ref := urlWithoutQuery(req.URL); ref != "" {
		req.Header.Set("Referer", ref)
	}
}

// urlWithoutQuery strips query parameters and fragments from u so Referer
// headers satisfy ServicePipe without leaking IDs or query tokens.
func urlWithoutQuery(u *url.URL) string {
	if u == nil {
		return ""
	}
	clean := *u
	clean.RawQuery = ""
	clean.Fragment = ""
	return clean.String()
}

func (c *client) graphql(ctx context.Context, op, query string, vars map[string]any, out any) error {
	payload := map[string]any{
		"query":         query,
		"operationName": op,
		"variables":     vars,
	}
	if vars == nil {
		payload["variables"] = map[string]any{}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("zvuk: encode %s: %w", op, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.graphqlURL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("zvuk: build request %s: %w", op, err)
	}
	c.setHeaders(req)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("zvuk: %s: %w", op, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return fmt.Errorf("zvuk: unauthorized (%s): %w", strings.TrimSpace(string(msg)), playlist.ErrNeedsAuth)
	}
	if resp.StatusCode == http.StatusTeapot || resp.StatusCode == http.StatusTooManyRequests {
		return fmt.Errorf("zvuk: %s blocked or rate-limited (HTTP %d)", op, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return fmt.Errorf("zvuk: %s http status %s (%s)", op, resp.Status, strings.TrimSpace(string(msg)))
	}

	raw, err := httpclient.ReadBody(resp.Body, maxResponseBody)
	if err != nil {
		return fmt.Errorf("zvuk: decode %s: %w", op, err)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && trimmed[0] == '<' {
		return fmt.Errorf("zvuk: %s blocked by anti-bot protection", op)
	}
	var envelope struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(trimmed, &envelope); err != nil {
		return fmt.Errorf("zvuk: decode %s: %w", op, err)
	}
	if len(envelope.Errors) > 0 {
		msgs := make([]string, 0, len(envelope.Errors))
		unauth := false
		for _, e := range envelope.Errors {
			msgs = append(msgs, e.Message)
			low := strings.ToLower(e.Message)
			if strings.Contains(low, "unauth") || strings.Contains(low, "forbidden") || strings.Contains(low, "token") {
				unauth = true
			}
		}
		joined := strings.Join(msgs, "; ")
		if unauth {
			return fmt.Errorf("zvuk: %s: %s: %w", op, joined, playlist.ErrNeedsAuth)
		}
		return fmt.Errorf("zvuk: %s: %s", op, joined)
	}
	if out != nil && len(envelope.Data) > 0 && string(envelope.Data) != "null" {
		if err := json.Unmarshal(envelope.Data, out); err != nil {
			return fmt.Errorf("zvuk: decode %s data: %w", op, err)
		}
	}
	return nil
}

func (c *client) tinyGet(ctx context.Context, path string, params url.Values, out any) error {
	endpoint := c.tinyBase + path
	if len(params) > 0 {
		endpoint += "?" + params.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return fmt.Errorf("zvuk: build request %s: %w", path, err)
	}
	c.setHeaders(req)

	resp, err := c.http.Do(req)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "redirect") {
			return errBotBlocked
		}
		return fmt.Errorf("zvuk: GET %s: %w", path, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return fmt.Errorf("zvuk: unauthorized (%s): %w", strings.TrimSpace(string(msg)), playlist.ErrNeedsAuth)
	}
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTeapot || resp.StatusCode == http.StatusTooManyRequests {
		return errBotBlocked
	}
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return fmt.Errorf("zvuk: GET %s http status %s (%s)", path, resp.Status, strings.TrimSpace(string(msg)))
	}

	raw, err := httpclient.ReadBody(resp.Body, maxResponseBody)
	if err != nil {
		return fmt.Errorf("zvuk: read %s: %w", path, err)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && trimmed[0] == '<' {
		return errBotBlocked
	}
	var envelope struct {
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(trimmed, &envelope); err != nil {
		return fmt.Errorf("zvuk: decode %s: %w", path, err)
	}
	if out != nil && len(envelope.Result) > 0 && string(envelope.Result) != "null" {
		if err := json.Unmarshal(envelope.Result, out); err != nil {
			return fmt.Errorf("zvuk: decode %s result: %w", path, err)
		}
	}
	return nil
}

// verifyAuth checks token validity via GraphQL. Using GraphQL avoids
// /api/tiny/profile's ServicePipe 307 cookie redirect loop when the host HTTP
// transport does not persist cookies across redirects.
func (c *client) verifyAuth(ctx context.Context) (collectionIDs, error) {
	return c.collectionIDs(ctx)
}

type collectionIDs struct {
	Tracks    []string
	Playlists []string
	Artists   []string
	Releases  []string
}

func (c *client) collectionIDs(ctx context.Context) (collectionIDs, error) {
	var res struct {
		Collection struct {
			Tracks    []idOnly `json:"tracks"`
			Playlists []idOnly `json:"playlists"`
			Artists   []idOnly `json:"artists"`
			Releases  []idOnly `json:"releases"`
		} `json:"collection"`
	}
	if err := c.graphql(ctx, "getCollectionIds", queryGetCollectionIDs, nil, &res); err != nil {
		return collectionIDs{}, err
	}
	return collectionIDs{
		Tracks:    extractIDs(res.Collection.Tracks),
		Playlists: extractIDs(res.Collection.Playlists),
		Artists:   extractIDs(res.Collection.Artists),
		Releases:  extractIDs(res.Collection.Releases),
	}, nil
}

func extractIDs(items []idOnly) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		if id := string(it.ID); id != "" {
			out = append(out, id)
		}
	}
	return out
}

func (c *client) ownPlaylistIDs(ctx context.Context) (map[string]bool, error) {
	own := map[string]bool{}
	var cursor *string
	for range 20 {
		vars := map[string]any{"limit": 100}
		if cursor != nil {
			vars["offset"] = *cursor
		}
		var res struct {
			GetUserPlaylists struct {
				Paginated struct {
					Playlists []struct {
						ID flexString `json:"id"`
					} `json:"playlists"`
					Page struct {
						EndCursor   string `json:"endCursor"`
						HasNextPage bool   `json:"hasNextPage"`
					} `json:"page"`
				} `json:"paginated"`
			} `json:"getUserPlaylists"`
		}
		if err := c.graphql(ctx, "getUserPlaylist", queryGetUserPlaylist, vars, &res); err != nil {
			return nil, err
		}
		page := res.GetUserPlaylists.Paginated
		for _, pl := range page.Playlists {
			if id := string(pl.ID); id != "" {
				own[id] = true
			}
		}
		if !page.Page.HasNextPage || page.Page.EndCursor == "" || (cursor != nil && *cursor == page.Page.EndCursor) {
			break
		}
		next := page.Page.EndCursor
		cursor = &next
	}
	return own, nil
}

func (c *client) playlists(ctx context.Context, ids []string) ([]remotePlaylist, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var out []remotePlaylist
	for start := 0; start < len(ids); start += 25 {
		end := min(start+25, len(ids))
		var res struct {
			Playlists []remotePlaylist `json:"getPlaylists"`
		}
		if err := c.graphql(ctx, "getPlaylists", queryGetPlaylists, map[string]any{"ids": ids[start:end]}, &res); err != nil {
			return nil, err
		}
		for _, pl := range res.Playlists {
			if !pl.IsDeleted && string(pl.ID) != "" {
				out = append(out, pl)
			}
		}
	}
	return out, nil
}

func (c *client) playlistTracks(ctx context.Context, playlistID string) ([]track, error) {
	const pageSize = 100
	var out []track
	for offset := 0; offset < 5000; offset += pageSize {
		var res struct {
			Tracks []track `json:"playlistTracks"`
		}
		vars := map[string]any{
			"id":     playlistID,
			"limit":  pageSize,
			"offset": offset,
		}
		if err := c.graphql(ctx, "getPlaylistTracks", queryGetPlaylistTracks, vars, &res); err != nil {
			return nil, err
		}
		out = append(out, res.Tracks...)
		if len(res.Tracks) < pageSize {
			break
		}
	}
	return out, nil
}

func (c *client) likedTrackIDs(ctx context.Context) ([]string, error) {
	var res struct {
		Collection struct {
			Tracks []idOnly `json:"tracks"`
		} `json:"collection"`
	}
	vars := map[string]any{
		"orderBy":        "dateAdded",
		"orderDirection": "desc",
	}
	if err := c.graphql(ctx, "userTracks", queryUserTracks, vars, &res); err == nil {
		return extractIDs(res.Collection.Tracks), nil
	}
	ids, err := c.collectionIDs(ctx)
	if err != nil {
		return nil, err
	}
	return ids.Tracks, nil
}

func (c *client) tracks(ctx context.Context, ids []string) ([]track, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var out []track
	for start := 0; start < len(ids); start += 50 {
		end := min(start+50, len(ids))
		var res struct {
			Tracks []track `json:"getTracks"`
		}
		if err := c.graphql(ctx, "getFullTrack", queryGetFullTrack, map[string]any{"ids": ids[start:end]}, &res); err != nil {
			return nil, err
		}
		out = append(out, res.Tracks...)
	}
	return out, nil
}

func (c *client) personalWave(ctx context.Context, count int) ([]track, error) {
	if count <= 0 {
		count = 15
	}
	vars := map[string]any{
		"waveSrc": "AMAZME",
		"first":   count,
		"options": map[string]any{
			"mood": "energy:0.5,fun:0.5",
		},
	}
	var res struct {
		Tracks []track `json:"personalWaveContent"`
	}
	if err := c.graphql(ctx, "getPersonalWave", queryGetPersonalWave, vars, &res); err != nil {
		return nil, err
	}
	if len(res.Tracks) == 0 {
		return nil, fmt.Errorf("zvuk: personal wave returned no tracks")
	}
	return res.Tracks, nil
}

type recommendations struct {
	Artists   []artist
	Releases  []release
	Playlists []remotePlaylist
}

func (c *client) musicRecommendations(ctx context.Context) (recommendations, error) {
	vars := map[string]any{
		"contentType": "Music",
		"itemType":    []string{"Artist", "Release", "Playlist"},
		"pages":       []int{1},
	}
	var res struct {
		DynamicBlock struct {
			Pages []struct {
				Items []json.RawMessage `json:"items"`
			} `json:"pages"`
		} `json:"dynamicBlock"`
	}
	if err := c.graphql(ctx, "getMusicRecommendations", queryGetMusicRecommendations, vars, &res); err != nil {
		return recommendations{}, err
	}
	var out recommendations
	for _, page := range res.DynamicBlock.Pages {
		for _, raw := range page.Items {
			var probe struct {
				Typename string `json:"__typename"`
			}
			if err := json.Unmarshal(raw, &probe); err != nil {
				continue
			}
			switch probe.Typename {
			case "Artist":
				var a artist
				if json.Unmarshal(raw, &a) == nil && string(a.ID) != "" {
					out.Artists = append(out.Artists, a)
				}
			case "Release":
				var r release
				if json.Unmarshal(raw, &r) == nil && string(r.ID) != "" {
					out.Releases = append(out.Releases, r)
				}
			case "Playlist":
				var pl remotePlaylist
				if json.Unmarshal(raw, &pl) == nil && string(pl.ID) != "" {
					out.Playlists = append(out.Playlists, pl)
				}
			}
		}
	}
	return out, nil
}

type searchResults struct {
	Tracks   []track
	Releases []release
}

func (c *client) search(ctx context.Context, query string, limit int) (searchResults, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	vars := map[string]any{
		"query":    query,
		"limit":    limit,
		"tracks":   true,
		"releases": true,
	}
	var res struct {
		Search struct {
			Tracks struct {
				Items []track `json:"items"`
			} `json:"tracks"`
			Releases struct {
				Items []release `json:"items"`
			} `json:"releases"`
		} `json:"search"`
	}
	if err := c.graphql(ctx, "search", querySearch, vars, &res); err != nil {
		return searchResults{}, err
	}
	return searchResults{
		Tracks:   res.Search.Tracks.Items,
		Releases: res.Search.Releases.Items,
	}, nil
}

func (c *client) artists(ctx context.Context, ids []string) ([]artist, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var out []artist
	for start := 0; start < len(ids); start += 20 {
		end := min(start+20, len(ids))
		vars := map[string]any{
			"ids":            ids[start:end],
			"withReleases":   true,
			"releasesLimit":  20,
			"releasesOffset": 0,
		}
		var res struct {
			Artists []artist `json:"getArtists"`
		}
		if err := c.graphql(ctx, "getArtists", queryGetArtists, vars, &res); err != nil {
			return nil, err
		}
		out = append(out, res.Artists...)
	}
	return out, nil
}

func (c *client) artistReleases(ctx context.Context, artistID string) ([]release, error) {
	var out []release
	var cursor *string
	for range 10 {
		vars := map[string]any{
			"ids":   []string{artistID},
			"limit": 100,
		}
		if cursor != nil {
			vars["cursor"] = *cursor
		}
		var res struct {
			Artists []struct {
				ReleasesPage struct {
					PageInfo struct {
						EndCursor   string `json:"endCursor"`
						HasNextPage bool   `json:"hasNextPage"`
					} `json:"pageInfo"`
					Releases []release `json:"releases"`
				} `json:"releasesPage"`
			} `json:"getArtists"`
		}
		if err := c.graphql(ctx, "getArtistReleases", queryGetArtistReleases, vars, &res); err != nil {
			return nil, err
		}
		if len(res.Artists) == 0 {
			break
		}
		page := res.Artists[0].ReleasesPage
		out = append(out, page.Releases...)
		if !page.PageInfo.HasNextPage || page.PageInfo.EndCursor == "" || (cursor != nil && *cursor == page.PageInfo.EndCursor) {
			break
		}
		next := page.PageInfo.EndCursor
		cursor = &next
	}
	if len(out) > 0 {
		return out, nil
	}
	// Fallback to getArtists(withReleases: true) when cursor releases is empty.
	vars := map[string]any{
		"ids":           []string{artistID},
		"withReleases":  true,
		"releasesLimit": 500,
	}
	var res struct {
		Artists []artist `json:"getArtists"`
	}
	if err := c.graphql(ctx, "getArtists", queryGetArtists, vars, &res); err != nil {
		return nil, err
	}
	if len(res.Artists) == 0 {
		return nil, nil
	}
	return res.Artists[0].Releases, nil
}

func (c *client) releasesShort(ctx context.Context, ids []string) ([]release, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var out []release
	for start := 0; start < len(ids); start += 50 {
		end := min(start+50, len(ids))
		var res struct {
			Releases []release `json:"getReleases"`
		}
		if err := c.graphql(ctx, "getReleasesShortInfo", queryGetReleasesShortInfo, map[string]any{"ids": ids[start:end]}, &res); err != nil {
			return nil, err
		}
		out = append(out, res.Releases...)
	}
	return out, nil
}

func (c *client) releases(ctx context.Context, ids []string) ([]release, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var out []release
	for start := 0; start < len(ids); start += 10 {
		end := min(start+10, len(ids))
		var res struct {
			Releases []release `json:"getReleases"`
		}
		if err := c.graphql(ctx, "getReleases", queryGetReleases, map[string]any{"ids": ids[start:end]}, &res); err != nil {
			return nil, err
		}
		out = append(out, res.Releases...)
	}
	return out, nil
}

func qualityCandidates(preferred string) []string {
	switch strings.ToLower(strings.TrimSpace(preferred)) {
	case "mid":
		return []string{"mid"}
	case "high":
		return []string{"high", "mid"}
	default:
		return []string{"flac", "high", "mid"}
	}
}

func (c *client) streamURL(ctx context.Context, trackID, preferredQuality string) (string, error) {
	candidates := qualityCandidates(preferredQuality)

	// Use GraphQL getStream directly (never flacdrm) because Tiny API GETs
	// trigger ServicePipe cookie redirect loops on cookie-less transports.
	var res struct {
		MediaContents []struct {
			Stream struct {
				Flac string `json:"flac"`
				High string `json:"high"`
				Mid  string `json:"mid"`
			} `json:"stream"`
		} `json:"mediaContents"`
	}
	if err := c.graphql(ctx, "getStream", queryGetStream, map[string]any{"ids": []string{trackID}}, &res); err != nil {
		return "", err
	}
	if len(res.MediaContents) == 0 {
		return "", fmt.Errorf("zvuk: no stream info for track %s", trackID)
	}
	s := res.MediaContents[0].Stream
	for _, q := range candidates {
		var raw string
		switch q {
		case "flac":
			raw = s.Flac
		case "high":
			raw = s.High
		case "mid":
			raw = s.Mid
		}
		if raw == "" {
			continue
		}
		if err := streamURLGuard(raw); err != nil {
			return "", err
		}
		return raw, nil
	}
	return "", fmt.Errorf("zvuk: no playable stream URL for track %s", trackID)
}

func (c *client) lyrics(ctx context.Context, trackID string) (string, error) {
	var res struct {
		Lyrics string `json:"lyrics"`
	}
	err := c.tinyGet(ctx, "/lyrics", url.Values{"track_id": {trackID}}, &res)
	if err != nil {
		if errors.Is(err, errBotBlocked) || strings.Contains(err.Error(), "404") {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSpace(res.Lyrics), nil
}

func (c *client) likeTrack(ctx context.Context, trackID string) error {
	vars := map[string]any{"id": trackID, "type": "track"}
	return c.graphql(ctx, "addItemToCollection", mutationAddItemToCollection, vars, nil)
}

func (c *client) unlikeTrack(ctx context.Context, trackID string) error {
	vars := map[string]any{"id": trackID, "type": "track"}
	return c.graphql(ctx, "removeItemFromCollection", mutationRemoveItemFromCollection, vars, nil)
}

type idOnly struct {
	ID flexString `json:"id"`
}

type image struct {
	Src string `json:"src"`
}

type artist struct {
	ID       flexString `json:"id"`
	Title    string     `json:"title"`
	Image    *image     `json:"image"`
	Releases []release  `json:"releases"`
}

type genre struct {
	ID   flexString `json:"id"`
	Name string     `json:"name"`
}

type release struct {
	ID           flexString `json:"id"`
	Title        string     `json:"title"`
	Date         string     `json:"date"`
	Type         string     `json:"type"`
	Image        *image     `json:"image"`
	Artists      []artist   `json:"artists"`
	Genres       []genre    `json:"genres"`
	Tracks       []track    `json:"tracks"`
	Availability *int       `json:"availability"`
}

type track struct {
	ID           flexString `json:"id"`
	Title        string     `json:"title"`
	Duration     int        `json:"duration"`
	Position     int        `json:"position"`
	Availability *int       `json:"availability"`
	Artists      []artist   `json:"artists"`
	Release      *release   `json:"release"`
}

type remotePlaylist struct {
	ID         flexString `json:"id"`
	Title      string     `json:"title"`
	UserID     flexString `json:"userId"`
	Duration   int        `json:"duration"`
	TrackCount int        `json:"trackCount"`
	IsDeleted  bool       `json:"isDeleted"`
	Tracks     []idOnly   `json:"tracks"`
}

// flexString accepts JSON values that arrive as strings or numbers.
type flexString string

func (f *flexString) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || bytes.Equal(data, []byte("null")) {
		*f = ""
		return nil
	}
	if data[0] == '"' {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		*f = flexString(s)
		return nil
	}
	var n int64
	if err := json.Unmarshal(data, &n); err != nil {
		var fl float64
		if err := json.Unmarshal(data, &fl); err != nil {
			return err
		}
		*f = flexString(strconv.FormatInt(int64(fl), 10))
		return nil
	}
	*f = flexString(strconv.FormatInt(n, 10))
	return nil
}

const queryGetCollectionIDs = `query getCollectionIds {
  collection {
    playlists { id }
    releases { id }
    artists { id }
    tracks { id }
  }
}`

const queryGetUserPlaylist = `query getUserPlaylist($limit: Int = 100, $offset: String = null) {
  getUserPlaylists {
    paginated(pagination: {first: $limit, after: $offset}) {
      playlists {
        id
      }
      page {
        endCursor
        hasNextPage
      }
    }
  }
}`

const queryGetPlaylists = `query getPlaylists($ids: [ID!]!) {
  getPlaylists(ids: $ids) {
    id
    title
    description
    duration
    userId
    isDeleted
    tracks { id }
  }
}`

const queryGetPlaylistTracks = `query getPlaylistTracks($id: ID!, $limit: Int = 100, $offset: Int = 0) {
  playlistTracks(id: $id, limit: $limit, offset: $offset) {
    id
    title
    duration
    artists {
      id
      title
    }
    release {
      id
      title
      date
      type
      image { src }
      artists {
        id
        title
      }
    }
  }
}`

const queryUserTracks = `query userTracks($orderBy: TrackOrderByType, $orderDirection: OrderDirectionType) {
  collection {
    tracks(orderBy: $orderBy, orderDirection: $orderDirection) {
      id
    }
  }
}`

const queryGetFullTrack = `query getFullTrack($ids: [ID!]!) {
  getTracks(ids: $ids) {
    id
    title
    duration
    position
    availability
    artists {
      id
      title
    }
    release {
      id
      title
      date
      type
      image { src }
      artists {
        id
        title
      }
    }
  }
}`

const queryGetPersonalWave = `query getPersonalWave(
  $contentInput: PersonalWaveContentInput
  $first: PositiveInt! = 15
  $options: PersonalWaveOptions
  $waveInput: WaveInput
  $waveSrc: MagicSource
) {
  personalWaveContent(
    contentInput: $contentInput
    first: $first
    options: $options
    waveInput: $waveInput
    waveSrc: $waveSrc
  ) {
    id
    title
    duration
    availability
    artists {
      id
      title
    }
    release {
      id
      title
      image { src }
    }
  }
}`

const queryGetMusicRecommendations = `query getMusicRecommendations($contentType: DynamicBlockContentType!, $itemType: [DynamicBlockItemType!], $pages: [Int!]!) {
  dynamicBlock(contentType: $contentType, itemType: $itemType, pages: $pages) {
    totalPages
    pages {
      page
      items {
        ... on Artist {
          __typename
          id
          title
        }
        ... on Release {
          __typename
          id
          title
          artists {
            id
            title
          }
          image { src }
        }
        ... on Playlist {
          __typename
          id
          title
          duration
          trackCount
        }
      }
    }
  }
}`

const querySearch = `query search(
  $query: String
  $limit: Int = 20
  $tracks: Boolean = true
  $releases: Boolean = true
) {
  search(query: $query) {
    tracks(limit: $limit) @include(if: $tracks) {
      items {
        id
        title
        duration
        artists {
          id
          title
        }
        release {
          id
          title
          date
          type
          image { src }
          artists {
            id
            title
          }
        }
      }
    }
    releases(limit: $limit) @include(if: $releases) {
      items {
        id
        title
        date
        type
        image { src }
        artists {
          id
          title
        }
      }
    }
  }
}`

const queryGetArtists = `query getArtists($ids: [ID!]!, $withReleases: Boolean = false, $releasesOffset: Int = 0, $releasesLimit: Int = 100) {
  getArtists(ids: $ids) {
    id
    title
    releases(offset: $releasesOffset, limit: $releasesLimit) @include(if: $withReleases) {
      id
      title
      date
      type
      artists {
        id
        title
      }
    }
  }
}`

const queryGetArtistReleases = `query getArtistReleases($ids: [ID!]!, $limit: Int = 100, $cursor: String = null) {
  getArtists(ids: $ids) {
    releasesPage: getCursorReleases(limit: $limit, cursor: $cursor) {
      pageInfo: page_info {
        endCursor
        hasNextPage
      }
      releases {
        id
        title
        date
        type
        artists {
          id
          title
        }
      }
    }
  }
}`

const queryGetReleasesShortInfo = `query getReleasesShortInfo($ids: [ID!]!) {
  getReleases(ids: $ids) {
    id
    title
    date
    type
    availability
    artists {
      id
      title
    }
    genres {
      id
      name
    }
    tracks {
      id
    }
  }
}`

const queryGetReleases = `query getReleases($ids: [ID!]!) {
  getReleases(ids: $ids) {
    id
    title
    date
    type
    image { src }
    availability
    artists {
      id
      title
    }
    genres {
      id
      name
    }
    tracks {
      id
      title
      duration
      artists {
        id
        title
      }
      release {
        id
        title
        date
        type
        image { src }
        artists {
          id
          title
        }
      }
    }
  }
}`

const queryGetStream = `query getStream($ids: [ID!]!) {
  mediaContents(ids: $ids) {
    __typename
    ... on Track {
      stream {
        flac
        high
        mid
      }
    }
  }
}`

const mutationAddItemToCollection = `mutation addItemToCollection($id: ID, $type: CollectionItemType) {
  collection {
    addItemV1(id: $id, type: $type) {
      collectionSubtype
    }
  }
}`

const mutationRemoveItemFromCollection = `mutation removeItemFromCollection($id: ID, $type: CollectionItemType) {
  collection {
    removeItem(id: $id, type: $type)
  }
}`
