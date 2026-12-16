package main

import (
	"context"
	"testing"

	"github.com/cliamp/provider-zvuk/playlist"
	"github.com/cliamp/provider-zvuk/provider"
)

func TestCanFavoriteTrack(t *testing.T) {
	p := New("test-token")
	tests := []struct {
		name  string
		track playlist.Track
		want  bool
	}{
		{
			name:  "zvuk meta id",
			track: playlist.Track{Path: "zvuk:track:123", ProviderMeta: map[string]string{provider.MetaZvukID: "123"}},
			want:  true,
		},
		{
			name:  "plugin.track meta id",
			track: playlist.Track{Path: "plugin://zvuk/123", ProviderMeta: map[string]string{"plugin.track": "123"}},
			want:  true,
		},
		{
			name:  "plugin URI without meta",
			track: playlist.Track{Path: "plugin://zvuk/456"},
			want:  true,
		},
		{
			name:  "local track",
			track: playlist.Track{Path: "/music/song.mp3"},
			want:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := p.CanFavoriteTrack(tt.track); got != tt.want {
				t.Errorf("CanFavoriteTrack() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestSetTrackFavorite(t *testing.T) {
	var lastOp string
	var lastVars map[string]any
	srv := newMockZvukServer(t, func(op string, vars map[string]any) (any, int) {
		lastOp = op
		lastVars = vars
		switch op {
		case "getCollectionIds":
			return map[string]any{"collection": map[string]any{}}, 0
		case "addItemToCollection":
			return map[string]any{"collection": map[string]any{"addItemV1": map[string]any{"collectionSubtype": "tracks"}}}, 0
		case "removeItemFromCollection":
			return map[string]any{"collection": map[string]any{"removeItem": true}}, 0
		}
		return map[string]any{}, 0
	}, nil)

	p := newTestClientProvider(t, "tok", "flac", srv)
	tr := playlist.Track{ProviderMeta: map[string]string{provider.MetaZvukID: "99"}}

	if err := p.SetTrackFavorite(context.Background(), tr, true); err != nil {
		t.Fatalf("like error = %v", err)
	}
	if lastOp != "addItemToCollection" || lastVars["id"] != "99" || lastVars["type"] != "track" {
		t.Fatalf("unexpected like call: op=%q vars=%v", lastOp, lastVars)
	}

	if err := p.SetTrackFavorite(context.Background(), tr, false); err != nil {
		t.Fatalf("unlike error = %v", err)
	}
	if lastOp != "removeItemFromCollection" || lastVars["id"] != "99" || lastVars["type"] != "track" {
		t.Fatalf("unexpected unlike call: op=%q vars=%v", lastOp, lastVars)
	}

	if err := p.SetTrackFavorite(context.Background(), playlist.Track{Path: "/local.mp3"}, true); err == nil {
		t.Fatal("expected error for non-zvuk track")
	}
}
