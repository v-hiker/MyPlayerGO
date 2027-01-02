package service

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/WhiteBr1ck/MyPlayerGO/internal/mpv"
	"github.com/WhiteBr1ck/MyPlayerGO/internal/store"
	"github.com/WhiteBr1ck/MyPlayerGO/internal/vfs"
)

func listOf(names ...string) []PlaylistItem {
	var out []PlaylistItem
	for _, n := range names {
		out = append(out, PlaylistItem{Title: n, Path: n})
	}
	return out
}

func walk(p *playlist, dir, n int) string {
	var out []string
	for range n {
		it, ok := p.take(dir)
		if !ok {
			out = append(out, "-")
			break
		}
		out = append(out, it.Title)
	}
	return strings.Join(out, " ")
}

func TestPlaylistSteps(t *testing.T) {
	p := &playlist{at: -1}
	if p.hasNext() || walk(p, 1, 1) != "-" {
		t.Fatal("an empty list has no next")
	}
	p.set("", listOf("a", "b", "c", "d"), 1)
	if got := walk(p, 1, 5); got != "c d -" {
		t.Fatal(got)
	}
	if got := walk(p, -1, 5); got != "c b a -" {
		t.Fatal(got)
	}
	// Files put next come first; the list goes on where it was.
	p.next = listOf("x", "y")
	if got := walk(p, 1, 3); got != "x y b" {
		t.Fatal(got)
	}
	p.next = listOf("z")
	if got := walk(p, 1, 1) + " " + walk(p, -1, 1); got != "z b" {
		t.Fatal("back from a file put next: " + got)
	}
	// Films never wrap or shuffle; songs do.
	p.repeat, p.shuffle = "all", true
	p.set("", listOf("a", "b"), 1)
	if got := walk(p, 1, 1); got != "-" {
		t.Fatal(got)
	}
	p.audio = true
	p.shuffle = false
	p.set("", listOf("a", "b", "c"), 2)
	if got := walk(p, 1, 4); got != "a b c a" {
		t.Fatal(got)
	}
	p.repeat, p.shuffle = "", true
	p.set("", listOf("a", "b", "c", "d", "e", "f"), 3)
	got := strings.Fields("d " + walk(p, 1, 9))
	if len(got) != 7 || got[6] != "-" {
		t.Fatalf("shuffled: %v", got)
	}
	seen := slices.Clone(got[:6])
	slices.Sort(seen)
	if strings.Join(seen, "") != "abcdef" {
		t.Fatalf("every song once: %v", got)
	}
}

func TestPlaylistOfFolder(t *testing.T) {
	a := newTestAPI(t)
	a.gateway = &vfs.Gateway{BaseURL: "http://127.0.0.1:1"}
	dir := filepath.Join(t.TempDir(), "Show S01")
	_ = os.MkdirAll(filepath.Join(dir, "sub"), 0o755)
	for _, n := range []string{"E10.mkv", "E2.mkv", "E1.mkv", "E1.srt", "disc.iso", "song.mp3", "cover.jpg", ".hidden.mkv"} {
		_ = os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o644)
	}
	at := func(n string) string { return filepath.Join(dir, n) }
	_ = a.store.Update(func(st *store.State) {
		st.Settings.RememberProgress = true
		st.History = []store.HistoryEntry{{Path: at("E2.mkv"), DurationSec: 1000, PositionSec: 400}, {Path: at("E1.mkv"), DurationSec: 1000, PositionSec: 1000}}
		st.Watched = []string{store.MediaID(at("E10.mkv"))}
	})
	title, items := a.playlistOf(mpv.PlayRequest{DisplayPath: at("E2.mkv"), ServerID: "local"}, false)
	var names []string
	for _, it := range items {
		names = append(names, it.Title)
	}
	if title != "Show S01" || strings.Join(names, " ") != "E1 E2 E10" {
		t.Fatalf("%q %v", title, names)
	}
	a.markPlayed(items)
	if !items[0].Watched || items[1].Watched || items[1].Progress != 0.4 || !items[2].Watched {
		t.Fatalf("%+v", items)
	}
	if got := a.resumePoint(items[1]); got != 400 {
		t.Fatalf("resumes at %v", got)
	}
	if got := a.resumePoint(items[0]); got != 0 {
		t.Fatalf("a finished film starts over, not at %v", got)
	}
	if _, songs := a.playlistOf(mpv.PlayRequest{DisplayPath: at("song.mp3"), ServerID: "local"}, true); len(songs) != 1 || songs[0].ThumbURL != "" {
		t.Fatalf("songs: %+v", songs)
	}
}

func TestPlaylistMediaServerFolderList(t *testing.T) {
	a := newTestAPI(t)
	_ = a.store.Update(func(st *store.State) {
		st.Servers = append(st.Servers, store.MountServer{ID: "srv-emby", Name: "Emby", Protocol: "Emby"})
	})
	req := mpv.PlayRequest{
		ServerID:     "srv-emby",
		DisplayPath:  "http://emby.local:8096/Videos/12345/stream?Static=true",
		ReportItemID: "12345",
		ListTitle:    "Folder A",
	}
	if got := a.folderTitle(req); got != "Folder A" {
		t.Fatalf("folderTitle with ListTitle = %q, want Folder A", got)
	}
	reqNoTitle := req
	reqNoTitle.ListTitle = ""
	if got := a.folderTitle(reqNoTitle); got != "" {
		t.Fatalf("folderTitle without ListTitle for Emby = %q, want empty", got)
	}

	given := []PlaylistItem{
		{Title: "First", Path: "http://emby.local:8096/Videos/12344/stream", ServerID: "srv-emby", MediaID: "srv-emby-12344", RemoteID: "12344"},
		{Title: "Second", Path: "http://emby.local:8096/Videos/12345/stream", ServerID: "srv-emby", MediaID: "srv-emby-12345", RemoteID: "12345"},
		{Title: "Third", Path: "http://emby.local:8096/Videos/12346/stream", ServerID: "srv-emby", MediaID: "srv-emby-12346", RemoteID: "12346"},
	}
	a.playlistFor(req, given)
	for i := 0; i < 50; i++ {
		st := a.playlistState()
		if !st.Loading {
			if st.Title != "Folder A" || st.Current != 1 || len(st.Items) != 3 || !st.HasPrev || !st.HasNext {
				t.Fatalf("unexpected playlist state: %+v", st)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("playlistFor timed out")
}
