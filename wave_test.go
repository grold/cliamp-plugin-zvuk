package main

import (
	"encoding/json"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/cliamp/provider-zvuk/playlist"
	"github.com/cliamp/provider-zvuk/provider"
	cliamp "github.com/cliamp/provider-zvuk/sdk"
)

func installMockHost(t *testing.T, queue []string, hasNext bool) *[]string {
	t.Helper()
	var mu sync.Mutex
	var added []string
	orig := cliamp.Call
	cliamp.Call = func(op string, params, result any) error {
		switch op {
		case "queue.get":
			b, _ := json.Marshal(map[string]any{"has_next": hasNext})
			return json.Unmarshal(b, result)
		case "queue.list":
			rows := make([]map[string]any, 0, len(queue))
			for _, id := range queue {
				rows = append(rows, map[string]any{"path": pluginTrackPrefix + url.PathEscape(id)})
			}
			b, _ := json.Marshal(rows)
			return json.Unmarshal(b, result)
		case "queue.add":
			m := params.(map[string]any)["track"].(map[string]any)
			mu.Lock()
			added = append(added, m["path"].(string))
			mu.Unlock()
			return nil
		}
		return nil
	}
	t.Cleanup(func() { cliamp.Call = orig })
	return &added
}

func TestWaveLoadAndExtend(t *testing.T) {
	var callIdx int
	var mu sync.Mutex
	avail := func(n int) *int { return &n }

	batches := [][]map[string]any{
		{
			{"id": "1", "title": "W1", "duration": 180, "availability": avail(2)},
			{"id": "2", "title": "W2", "duration": 180, "availability": avail(2)},
		},
		{
			{"id": "3", "title": "W3", "duration": 180, "availability": avail(2)},
		},
		{
			// Duplicate "2" + unplayable "4" + playable "5"
			{"id": "2", "title": "W2-dup", "duration": 180, "availability": avail(2)},
			{"id": "4", "title": "W4-unplayable", "duration": 180, "availability": avail(0)},
			{"id": "5", "title": "W5", "duration": 180, "availability": avail(2)},
		},
	}

	srv := newMockZvukServer(t, func(op string, vars map[string]any) (any, int) {
		if op == "getPersonalWave" {
			mu.Lock()
			idx := callIdx
			callIdx++
			mu.Unlock()
			if idx >= len(batches) {
				return map[string]any{"personalWaveContent": []any{}}, 0
			}
			return map[string]any{"personalWaveContent": batches[idx]}, 0
		}
		return map[string]any{}, 0
	}, nil)

	p := newTestClientProvider(t, "tok", "flac", srv)
	tracks, err := p.Tracks(wavePlaylistID)
	if err != nil {
		t.Fatalf("Tracks(wave) error = %v", err)
	}
	if len(tracks) != 3 {
		t.Fatalf("len(tracks) = %d, want 3", len(tracks))
	}

	// Queue still has next track -> should not extend.
	added := installMockHost(t, []string{"1", "2", "3"}, true)
	if err := p.ReportNowPlaying(tracks[0], 0, true); err != nil {
		t.Fatalf("ReportNowPlaying() error = %v", err)
	}
	if len(*added) != 0 {
		t.Fatalf("expected no extension while has_next=true, got %v", *added)
	}

	// Queue at tail -> should extend with batch 2, skipping duplicate "2" and unplayable "4".
	added = installMockHost(t, []string{"1", "2", "3"}, false)
	last := playlist.Track{
		Path:         pluginTrackPrefix + "3",
		ProviderMeta: map[string]string{provider.MetaZvukID: "3"},
	}
	if err := p.ReportNowPlaying(last, 0, true); err != nil {
		t.Fatalf("ReportNowPlaying(last) error = %v", err)
	}
	if len(*added) != 1 || (*added)[0] != pluginTrackPrefix+"5" {
		t.Fatalf("added = %v, want [%s5]", *added, pluginTrackPrefix)
	}

	// Refresh clears wave state.
	p.Refresh()
	if p.wave != nil {
		t.Fatal("expected Refresh to clear wave state")
	}
	_ = time.Second
}
