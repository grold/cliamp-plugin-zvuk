package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/cliamp/provider-zvuk/playlist"
	"github.com/cliamp/provider-zvuk/provider"
)

type gqlRequest struct {
	OperationName string         `json:"operationName"`
	Query         string         `json:"query"`
	Variables     map[string]any `json:"variables"`
}

type mockZvukServer struct {
	srv      *httptest.Server
	mu       sync.Mutex
	ops      []string
	tinyHits []string
	handler  func(op string, vars map[string]any) (any, int)
	tinyFn   func(r *http.Request) (int, any)
}

func newMockZvukServer(t *testing.T, gqlHandler func(op string, vars map[string]any) (any, int), tinyHandler func(r *http.Request) (int, any)) *mockZvukServer {
	t.Helper()
	m := &mockZvukServer{handler: gqlHandler, tinyFn: tinyHandler}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/graphql", func(w http.ResponseWriter, r *http.Request) {
		var req gqlRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.ops = append(m.ops, req.OperationName)
		m.mu.Unlock()
		data, status := m.handler(req.OperationName, req.Variables)
		if status == 0 {
			status = http.StatusOK
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if status == http.StatusOK {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
		} else {
			_, _ = w.Write([]byte(`{"error":"status"}`))
		}
	})
	mux.HandleFunc("/api/tiny/", func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		m.tinyHits = append(m.tinyHits, r.URL.Path+"?"+r.URL.RawQuery)
		m.mu.Unlock()
		if m.tinyFn == nil {
			if r.URL.Path == "/api/tiny/profile" {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"id": 100, "is_anonymous": false, "is_registered": true}})
				return
			}
			w.WriteHeader(http.StatusNotFound)
			return
		}
		status, res := m.tinyFn(r)
		if status == 0 {
			status = http.StatusOK
		}
		if status == http.StatusTemporaryRedirect || status == http.StatusFound {
			w.Header().Set("Location", r.URL.String())
		}
		w.WriteHeader(status)
		if raw, ok := res.(string); ok {
			_, _ = w.Write([]byte(raw))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if res != nil {
			_ = json.NewEncoder(w).Encode(map[string]any{"result": res})
		}
	})
	m.srv = httptest.NewServer(mux)
	t.Cleanup(m.srv.Close)
	return m
}

func newTestClientProvider(t *testing.T, token, quality string, srv *mockZvukServer) *Provider {
	t.Helper()
	p := New(token, quality)
	p.api.graphqlURL = srv.srv.URL + "/api/v1/graphql"
	p.api.tinyBase = srv.srv.URL + "/api/tiny"
	return p
}

func TestPlaylistsSectionsAndCaching(t *testing.T) {
	srv := newMockZvukServer(t, func(op string, vars map[string]any) (any, int) {
		switch op {
		case "getCollectionIds":
			return map[string]any{
				"collection": map[string]any{
					"tracks":    []map[string]any{{"id": "1"}, {"id": "2"}},
					"playlists": []map[string]any{{"id": "10"}, {"id": "20"}},
					"artists":   []any{},
					"releases":  []any{},
				},
			}, 0
		case "getUserPlaylist":
			return map[string]any{
				"getUserPlaylists": map[string]any{
					"paginated": map[string]any{
						"playlists": []map[string]any{{"id": "10"}},
						"page":      map[string]any{"endCursor": "", "hasNextPage": false},
					},
				},
			}, 0
		case "getMusicRecommendations":
			if vars["contentType"] != "Music" {
				return nil, http.StatusBadRequest
			}
			return map[string]any{
				"dynamicBlock": map[string]any{
					"totalPages": 1,
					"pages": []map[string]any{{
						"page": 1,
						"items": []map[string]any{
							{"__typename": "Playlist", "id": "30", "title": "Плейлист дня", "duration": 1800, "trackCount": 12},
						},
					}},
				},
			}, 0
		case "getPlaylists":
			return map[string]any{
				"getPlaylists": []map[string]any{
					{"id": "10", "title": "My Mix", "userId": 100, "duration": 600, "tracks": []map[string]any{{"id": "1"}, {"id": "2"}}},
					{"id": "20", "title": "Editorial Pick", "userId": 999, "duration": 900, "tracks": []map[string]any{{"id": "3"}}},
				},
			}, 0
		}
		return map[string]any{}, 0
	}, nil)

	p := newTestClientProvider(t, "tok", "flac", srv)
	infos, err := p.Playlists()
	if err != nil {
		t.Fatalf("Playlists() error = %v", err)
	}
	want := []struct {
		id, name, section string
	}{
		{"likes", "Liked Tracks", "My Music"},
		{"wave", "Сила Звука", "My Music"},
		{"pl:30", "Плейлист дня", "Плейлисты для вас"},
		{"pl:10", "My Mix", "My Playlists"},
		{"pl:20", "Editorial Pick", "Saved Playlists"},
	}
	if len(infos) != len(want) {
		t.Fatalf("len(infos) = %d, want %d: %+v", len(infos), len(want), infos)
	}
	for i, w := range want {
		if infos[i].ID != w.id || infos[i].Name != w.name || infos[i].Section != w.section {
			t.Errorf("infos[%d] = %+v, want (%q, %q, %q)", i, infos[i], w.id, w.name, w.section)
		}
	}

	if !p.CanRefreshPlaylist("wave") || p.CanRefreshPlaylist("likes") || p.CanRefreshPlaylist("pl:10") {
		t.Fatal("CanRefreshPlaylist should return true only for wave")
	}

	// Second call should hit cache without extra GraphQL requests.
	beforeOps := len(srv.ops)
	if _, err := p.Playlists(); err != nil {
		t.Fatalf("cached Playlists() error = %v", err)
	}
	if len(srv.ops) != beforeOps {
		t.Fatalf("expected cached Playlists() to make 0 requests, made %d", len(srv.ops)-beforeOps)
	}

	p.Refresh()
	if _, err := p.Playlists(); err != nil {
		t.Fatalf("post-Refresh Playlists() error = %v", err)
	}
	if len(srv.ops) == beforeOps {
		t.Fatal("expected Refresh() to clear playlist cache")
	}
}

func TestTracksAndMetadataNormalization(t *testing.T) {
	srv := newMockZvukServer(t, func(op string, vars map[string]any) (any, int) {
		switch op {
		case "userTracks":
			return map[string]any{
				"collection": map[string]any{
					"tracks": []map[string]any{{"id": 101}, {"id": "102"}},
				},
			}, 0
		case "getFullTrack":
			return map[string]any{
				"getTracks": []map[string]any{
					{
						"id":           101,
						"title":        "Track One",
						"duration":     215,
						"position":     3,
						"availability": 2,
						"artists":      []map[string]any{{"id": 1, "title": "Artist A"}},
						"release": map[string]any{
							"id":    50,
							"title": "Album A",
							"date":  "2023-05-10",
							"image": map[string]any{"src": "https://cdn-image.zvuk.com/pic?id=50&size={size}&type=release"},
						},
					},
					{
						"id":           "102",
						"title":        "Track Two",
						"duration":     180,
						"availability": 0,
						"artists":      []map[string]any{{"id": "2", "title": "Artist B"}},
						"release": map[string]any{
							"id":    "51",
							"title": "Album B",
							"date":  "2020",
							"image": map[string]any{"src": "/static/cover.jpg"},
						},
					},
				},
			}, 0
		}
		return map[string]any{}, 0
	}, nil)

	p := newTestClientProvider(t, "tok", "flac", srv)
	tracks, err := p.Tracks("likes")
	if err != nil {
		t.Fatalf("Tracks(likes) error = %v", err)
	}
	if len(tracks) != 2 {
		t.Fatalf("len(tracks) = %d, want 2", len(tracks))
	}
	if tracks[0].Path != "zvuk:track:101" || tracks[0].DurationSecs != 215 || tracks[0].Year != 2023 || tracks[0].TrackNumber != 3 || tracks[0].Unplayable {
		t.Fatalf("unexpected tracks[0]: %+v", tracks[0])
	}
	if tracks[0].AlbumArtURL != "https://cdn-image.zvuk.com/pic?id=50&size=400x400&type=release" {
		t.Fatalf("unexpected AlbumArtURL[0]: %q", tracks[0].AlbumArtURL)
	}
	if !tracks[1].Unplayable || tracks[1].Year != 2020 {
		t.Fatalf("unexpected tracks[1]: %+v", tracks[1])
	}
	if tracks[1].AlbumArtURL != "https://zvuk.com/static/cover.jpg?size=400x400" {
		t.Fatalf("unexpected AlbumArtURL[1]: %q", tracks[1].AlbumArtURL)
	}
}

func TestStreamResolutionFallbackAndGuard(t *testing.T) {
	origGuard := streamURLGuard
	streamURLGuard = func(raw string) error {
		if raw == "http://insecure.zvuk.com/track.mp3" {
			return errors.New("refusing http")
		}
		return origGuard(raw)
	}
	t.Cleanup(func() { streamURLGuard = origGuard })

	t.Run("prefers non-drm flac then falls back to high and caches", func(t *testing.T) {
		srv := newMockZvukServer(t, func(op string, vars map[string]any) (any, int) {
			if op == "getStream" {
				ids, _ := vars["ids"].([]any)
				if len(ids) > 0 && ids[0] == "123" {
					return map[string]any{
						"mediaContents": []map[string]any{{
							"stream": map[string]any{
								"flac":    "https://cdn1.zvuk.com/track/123/flac",
								"flacdrm": "https://cdn1.zvuk.com/track/123/flacdrm",
								"high":    "https://cdn1.zvuk.com/track/123/high",
								"mid":     "https://cdn1.zvuk.com/track/123/mid",
							},
						}},
					}, 0
				}
				return map[string]any{
					"mediaContents": []map[string]any{{
						"stream": map[string]any{
							"flac":    "",
							"flacdrm": "https://cdn1.zvuk.com/track/456/flacdrm",
							"high":    "https://cdn2.zvuk.com/high.mp3",
							"mid":     "https://cdn2.zvuk.com/mid.mp3",
						},
					}},
				}, 0
			}
			return map[string]any{}, 0
		}, nil)
		p := newTestClientProvider(t, "tok", "flac", srv)
		u, err := p.ResolveSource("zvuk:track:123")
		if err != nil {
			t.Fatalf("ResolveSource(123) error = %v", err)
		}
		if u != "https://cdn1.zvuk.com/track/123/flac" {
			t.Fatalf("got %q", u)
		}
		// Second resolve uses TTL cache.
		before := len(srv.ops)
		if u2, err := p.ResolveSource("zvuk:track:123"); err != nil || u2 != u {
			t.Fatalf("cached ResolveSource = (%q, %v)", u2, err)
		}
		if len(srv.ops) != before {
			t.Fatal("expected stream URL to be cached")
		}

		// When plain flac is missing (even if flacdrm is present), falls back to high.
		u456, err := p.ResolveSource("zvuk:track:456")
		if err != nil || u456 != "https://cdn2.zvuk.com/high.mp3" {
			t.Fatalf("ResolveSource(456) = (%q, %v), want high fallback", u456, err)
		}
	})

	t.Run("rejects unsafe stream url", func(t *testing.T) {
		srv := newMockZvukServer(t, func(op string, vars map[string]any) (any, int) {
			if op == "getStream" {
				return map[string]any{
					"mediaContents": []map[string]any{{
						"stream": map[string]any{"high": "http://insecure.zvuk.com/track.mp3"},
					}},
				}, 0
			}
			return map[string]any{}, 0
		}, nil)
		p := newTestClientProvider(t, "tok", "high", srv)
		if _, err := p.ResolveSource("zvuk:track:789"); err == nil {
			t.Fatal("expected error for insecure stream URL")
		}
	})
}

func TestSearchTracksAndExpandableAlbums(t *testing.T) {
	srv := newMockZvukServer(t, func(op string, vars map[string]any) (any, int) {
		if op == "search" {
			for _, unused := range []string{"artists", "playlists", "profiles", "books", "episodes", "podcasts"} {
				if _, exists := vars[unused]; exists {
					return nil, http.StatusBadRequest
				}
			}
			return map[string]any{
				"search": map[string]any{
					"tracks": map[string]any{
						"items": []map[string]any{{
							"id":       "11",
							"title":    "Song",
							"duration": 200,
							"artists":  []map[string]any{{"id": "1", "title": "Band"}},
						}},
					},
					"releases": map[string]any{
						"items": []map[string]any{{
							"id":      "22",
							"title":   "LP",
							"date":    "2021-01-01",
							"artists": []map[string]any{{"id": "1", "title": "Band"}},
						}},
					},
				},
			}, 0
		}
		return map[string]any{}, 0
	}, nil)

	p := newTestClientProvider(t, "tok", "flac", srv)
	results, err := p.SearchTracks(context.Background(), "band", 10)
	if err != nil {
		t.Fatalf("SearchTracks() error = %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("len(results) = %d, want 2", len(results))
	}
	if results[0].Path != "zvuk:track:11" || results[0].IsAlbum() {
		t.Fatalf("unexpected track result: %+v", results[0])
	}
	if !results[1].IsAlbum() || results[1].AlbumID() != "22" || results[1].Path != "" {
		t.Fatalf("unexpected album placeholder: %+v", results[1])
	}
}

func TestLyricsAndRedirectFallback(t *testing.T) {
	srv := newMockZvukServer(t, func(op string, vars map[string]any) (any, int) {
		if op == "getCollectionIds" {
			return map[string]any{"collection": map[string]any{}}, 0
		}
		return map[string]any{}, 0
	}, func(r *http.Request) (int, any) {
		switch r.URL.Path {
		case "/api/tiny/lyrics":
			switch r.URL.Query().Get("track_id") {
			case "1":
				return http.StatusOK, map[string]any{"lyrics": "[00:10.00]Hello"}
			case "3":
				return http.StatusTemporaryRedirect, ""
			}
			return http.StatusNotFound, nil
		}
		return http.StatusNotFound, nil
	})

	p := newTestClientProvider(t, "tok", "flac", srv)
	if err := p.ensureAuth(context.Background()); err != nil {
		t.Fatalf("expected GraphQL auth to succeed even if tiny is blocked, got %v", err)
	}

	got, err := p.Lyrics(context.Background(), playlist.Track{ProviderMeta: map[string]string{provider.MetaZvukID: "1"}})
	if err != nil || got != "[00:10.00]Hello" {
		t.Fatalf("Lyrics(1) = (%q, %v)", got, err)
	}
	missing, err := p.Lyrics(context.Background(), playlist.Track{ProviderMeta: map[string]string{provider.MetaZvukID: "2"}})
	if err != nil || missing != "" {
		t.Fatalf("Lyrics(2) = (%q, %v), want empty", missing, err)
	}
	redirected, err := p.Lyrics(context.Background(), playlist.Track{ProviderMeta: map[string]string{provider.MetaZvukID: "3"}})
	if err != nil || redirected != "" {
		t.Fatalf("Lyrics(3) redirect loop = (%q, %v), want empty without error", redirected, err)
	}
}

func TestUnauthorizedMapsToErrNeedsAuth(t *testing.T) {
	srv := newMockZvukServer(t, func(op string, vars map[string]any) (any, int) {
		return nil, http.StatusUnauthorized
	}, nil)
	p := newTestClientProvider(t, "expired", "flac", srv)
	_, err := p.Playlists()
	if !errors.Is(err, playlist.ErrNeedsAuth) {
		t.Fatalf("Playlists() error = %v, want ErrNeedsAuth", err)
	}
}
