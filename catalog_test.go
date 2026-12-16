package main

import (
	"testing"
)

func TestArtistsAndArtistAlbums(t *testing.T) {
	srv := newMockZvukServer(t, func(op string, vars map[string]any) (any, int) {
		switch op {
		case "getCollectionIds":
			return map[string]any{
				"collection": map[string]any{
					"artists":   []map[string]any{{"id": "1"}},
					"tracks":    []map[string]any{{"id": "10"}},
					"playlists": []map[string]any{{"id": "50"}},
				},
			}, 0
		case "getArtists":
			ids, _ := vars["ids"].([]any)
			if len(ids) > 0 && ids[0] == "99" {
				// ArtistAlbums fallback path
				return map[string]any{
					"getArtists": []map[string]any{{
						"id":    "99",
						"title": "Fallback Artist",
						"releases": []map[string]any{
							{"id": "501", "title": "Early LP", "date": "1999-01-01", "artists": []map[string]any{{"id": "99", "title": "Fallback Artist"}}},
						},
					}},
				}, 0
			}
			return map[string]any{
				"getArtists": []map[string]any{{
					"id":       "1",
					"title":    "Saved Artist",
					"releases": []map[string]any{{"id": "101"}, {"id": "102"}},
				}},
			}, 0
		case "getFullTrack":
			return map[string]any{
				"getTracks": []map[string]any{{
					"id":      "10",
					"title":   "Liked Song",
					"artists": []map[string]any{{"id": "2", "title": "Liked Track Artist"}},
				}},
			}, 0
		case "getPlaylistTracks":
			return map[string]any{
				"playlistTracks": []map[string]any{{
					"id":      "20",
					"title":   "Playlist Song",
					"artists": []map[string]any{{"id": "3", "title": "Playlist Artist"}},
				}},
			}, 0
		case "getMusicRecommendations":
			return map[string]any{
				"dynamicBlock": map[string]any{
					"pages": []map[string]any{{
						"page": 1,
						"items": []map[string]any{
							{"__typename": "Artist", "id": "4", "title": "Recommended Artist"},
							{"__typename": "Artist", "id": "1", "title": "Saved Artist"}, // duplicate should be skipped
						},
					}},
				},
			}, 0
		case "getArtistReleases":
			ids, _ := vars["ids"].([]any)
			if len(ids) > 0 && ids[0] == "99" {
				return map[string]any{"getArtists": []map[string]any{{"releasesPage": map[string]any{"releases": []any{}}}}}, 0
			}
			return map[string]any{
				"getArtists": []map[string]any{{
					"releasesPage": map[string]any{
						"pageInfo": map[string]any{"hasNextPage": false, "endCursor": ""},
						"releases": []map[string]any{
							{"id": "301", "title": "Debut", "date": "2020-03-01", "artists": []map[string]any{{"id": "1", "title": "Saved Artist"}}},
						},
					},
				}},
			}, 0
		}
		return map[string]any{}, 0
	}, nil)

	p := newTestClientProvider(t, "tok", "flac", srv)
	artists, err := p.Artists()
	if err != nil {
		t.Fatalf("Artists() error = %v", err)
	}
	if len(artists) != 4 {
		t.Fatalf("len(artists) = %d, want 4: %+v", len(artists), artists)
	}
	if artists[0].ID != "1" || artists[0].AlbumCount != 2 {
		t.Fatalf("unexpected artists[0]: %+v", artists[0])
	}
	if artists[1].ID != "2" || artists[2].ID != "3" || artists[3].ID != "4" {
		t.Fatalf("unexpected supplemented artists: %+v", artists)
	}

	albums, err := p.ArtistAlbums("1")
	if err != nil || len(albums) != 1 || albums[0].ID != "301" || albums[0].Year != 2020 {
		t.Fatalf("ArtistAlbums(1) = (%+v, %v)", albums, err)
	}

	fb, err := p.ArtistAlbums("99")
	if err != nil || len(fb) != 1 || fb[0].ID != "501" || fb[0].Year != 1999 {
		t.Fatalf("ArtistAlbums(99) fallback = (%+v, %v)", fb, err)
	}
}

func TestAlbumListSortingPaginationAndTracks(t *testing.T) {
	srv := newMockZvukServer(t, func(op string, vars map[string]any) (any, int) {
		switch op {
		case "getCollectionIds":
			return map[string]any{
				"collection": map[string]any{
					"releases":  []map[string]any{{"id": "201"}},
					"tracks":    []map[string]any{{"id": "11"}},
					"playlists": []any{},
				},
			}, 0
		case "getFullTrack":
			return map[string]any{
				"getTracks": []map[string]any{{
					"id":      "11",
					"title":   "Liked",
					"release": map[string]any{"id": "202", "title": "Alpha", "date": "2019-01-01"},
				}},
			}, 0
		case "getMusicRecommendations":
			return map[string]any{
				"dynamicBlock": map[string]any{
					"pages": []map[string]any{{
						"page": 1,
						"items": []map[string]any{
							{"__typename": "Release", "id": "203", "title": "Mid"},
						},
					}},
				},
			}, 0
		case "getReleasesShortInfo":
			return map[string]any{
				"getReleases": []map[string]any{
					{"id": "201", "title": "Zebra", "date": "2024-02-02", "tracks": []map[string]any{{"id": "1"}}},
				},
			}, 0
		case "getReleases":
			return map[string]any{
				"getReleases": []map[string]any{{
					"id":     "201",
					"title":  "Zebra",
					"date":   "2024-02-02",
					"image":  map[string]any{"src": "/static/z.jpg"},
					"genres": []map[string]any{{"id": "1", "name": "Rock"}},
					"tracks": []map[string]any{
						{"id": "901", "title": "Opening", "duration": 120, "artists": []map[string]any{{"id": "1", "title": "Band"}}},
						{"id": "902", "title": "Second", "duration": 150, "artists": []map[string]any{{"id": "1", "title": "Band"}}},
					},
				}},
			}, 0
		}
		return map[string]any{}, 0
	}, nil)

	p := newTestClientProvider(t, "tok", "flac", srv)

	byName, err := p.AlbumList("name", 0, 10)
	if err != nil {
		t.Fatalf("AlbumList(name) error = %v", err)
	}
	if len(byName) != 3 || byName[0].Name != "Alpha" || byName[1].Name != "Mid" || byName[2].Name != "Zebra" {
		t.Fatalf("unexpected name order: %+v", byName)
	}

	newest, err := p.AlbumList("newest", 0, 2)
	if err != nil {
		t.Fatalf("AlbumList(newest) error = %v", err)
	}
	if len(newest) != 2 || newest[0].Name != "Zebra" || newest[1].Name != "Alpha" {
		t.Fatalf("unexpected newest page: %+v", newest)
	}

	tracks, err := p.AlbumTracks("201")
	if err != nil {
		t.Fatalf("AlbumTracks(201) error = %v", err)
	}
	if len(tracks) != 2 || tracks[0].TrackNumber != 1 || tracks[1].TrackNumber != 2 {
		t.Fatalf("unexpected track numbers: %+v", tracks)
	}
	if tracks[0].Album != "Zebra" || tracks[0].Year != 2024 || tracks[0].Genre != "Rock" || tracks[0].AlbumArtURL == "" {
		t.Fatalf("expected parent release metadata propagated to track: %+v", tracks[0])
	}
}
