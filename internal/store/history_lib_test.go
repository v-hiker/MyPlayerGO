package store

import (
	"path/filepath"
	"testing"
)

func TestUpsertHistoryPreservesLibraryID(t *testing.T) {
	m := NewManager(filepath.Join(t.TempDir(), "state.json"))
	m.UpsertHistory(HistoryEntry{
		MediaID:   "m1",
		Title:     "Item",
		Path:      "http://host/Videos/abc/stream",
		ServerID:  "s1",
		LibraryID: "lib-1",
		PlayedAt:  1000,
	})
	got := m.UpsertHistory(HistoryEntry{
		MediaID:  "m1",
		Title:    "Item",
		Path:     "http://host/Videos/abc/stream",
		ServerID: "s1",
		PlayedAt: 2000,
	})
	if len(got) != 1 || got[0].LibraryID != "lib-1" {
		t.Fatalf("expected preserved LibraryID lib-1, got %+v", got)
	}
}
