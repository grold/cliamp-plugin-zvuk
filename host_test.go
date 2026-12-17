package main

import (
	"encoding/json"
	"os"
	"testing"
)

func TestPluginManifestAndSetup(t *testing.T) {
	data, err := os.ReadFile("plugin.json")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		ABI      int
		ID       string
		Name     string
		Provider *struct {
			Features []string
		}
	}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	if m.ABI != 1 || m.ID != "zvuk" || m.Name != "Sber Zvuk" || m.Provider == nil {
		t.Fatalf("unexpected manifest: %+v", m)
	}

	setupData, err := os.ReadFile("setup.json")
	if err != nil {
		t.Fatal(err)
	}
	var setup struct {
		Intro  string
		Needs  []string
		Next   string
		Fields map[string]struct {
			Help     string
			Required bool
			Default  string
			Choices  []string
		}
	}
	if err := json.Unmarshal(setupData, &setup); err != nil {
		t.Fatal(err)
	}
	if setup.Intro == "" || len(setup.Needs) == 0 || !setup.Fields["token"].Required {
		t.Fatalf("unexpected setup.json: %+v", setup)
	}
	if setup.Fields["quality"].Default != "flac" || len(setup.Fields["quality"].Choices) != 3 {
		t.Fatalf("unexpected quality setup: %+v", setup.Fields["quality"])
	}

	got, err := handle("command.check", json.RawMessage(`[]`))
	if err != nil || got != m.ID {
		t.Fatalf("command.check = (%v, %v), want %q", got, err, m.ID)
	}
	if _, err := handle("provider.tracks", json.RawMessage(`{}`)); err == nil {
		t.Fatal("expected an error without a cliamp host")
	}
}
