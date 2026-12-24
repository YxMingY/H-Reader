package syncer

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"hreader/services/config"
	"hreader/services/database"
	"hreader/services/exchange"
)

func TestPairedPromptSync(t *testing.T) {
	ar, br := makePreviewFixtureProfiles(t, false)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	t.Cleanup(cancel)
	a, b := startPreviewFixture(t, ctx, ar, "HREADER_SYNC_QA_RUNTIME=1"), startPreviewFixture(t, ctx, br, "HREADER_SYNC_QA_RUNTIME=1")
	pa, _ := connectWriteFixtures(t, ctx, a, b)
	sync := func(choices map[string]exchange.Choice) {
		t.Helper()
		p := a.ask(t, fixtureRequest{Action: "preview", ID: pa}).Preview
		if len(p.ChoiceProfiles) != len(choices) {
			t.Fatal(p.ChoiceProfiles)
		}
		if choices != nil {
			d := p.ChoiceDetails[config.SidebarPromptID]
			if d.LocalName != "side A" || d.RemoteName != "side B" {
				t.Fatal(d)
			}
		}
		a.ask(t, fixtureRequest{Action: "confirm", ID: pa, Token: p.Confirmation, Choices: choices, EnableDefault: p.DefaultSyncAvailable})
	}
	check := func(root, side, inline string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(root, database.PromptFile))
		if err != nil {
			t.Fatal(err)
		}
		var p config.PromptSettings
		if json.Unmarshal(data, &p) != nil || p.Sidebar != side || p.Inline != inline || p.Version != 1 {
			t.Fatal(p)
		}
	}
	sync(nil)
	a.ask(t, fixtureRequest{Action: "legacy-prompts", Token: "side A", Signal: "inline A"})
	b.ask(t, fixtureRequest{Action: "legacy-prompts", Token: "side B", Signal: "inline B"})
	if n := a.ask(t, fixtureRequest{Action: "auto", ID: pa}).Write.Pending; n != 2 {
		t.Fatal(n)
	}
	check(ar, "side A", "inline A")
	check(br, "side B", "inline B")
	sync(map[string]exchange.Choice{config.SidebarPromptID: exchange.Local, config.InlinePromptID: exchange.Other})
	for _, root := range []string{ar, br} {
		check(root, "side A", "inline B")
	}
	a.ask(t, fixtureRequest{Action: "save-prompt", ID: "sidebar"})
	b.ask(t, fixtureRequest{Action: "save-prompt", ID: "inline", Token: "new inline"})
	sync(nil)
	sync(nil)
	for _, root := range []string{ar, br} {
		check(root, "", "new inline")
	}
	a.ask(t, fixtureRequest{Action: "save-prompt", ID: "sidebar", Token: "automatic sidebar"})
	if n := a.ask(t, fixtureRequest{Action: "auto", ID: pa}).Write.Pending; n != 0 {
		t.Fatal(n)
	}
	check(br, "automatic sidebar", "new inline")
}
