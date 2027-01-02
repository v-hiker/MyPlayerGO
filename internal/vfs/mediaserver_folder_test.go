package vfs

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

func TestMediaServerItemsFolderSort(t *testing.T) {
	var got []url.Values
	mux := http.NewServeMux()
	mux.HandleFunc("/Users/AuthenticateByName", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"AccessToken": "tok-folder", "User": map[string]string{"Id": "u1"}})
	})
	mux.HandleFunc("/Users/u1/Items", func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.URL.Query())
		_ = json.NewEncoder(w).Encode(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0})
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()

	srv := serverFor("Emby", ts.URL)
	srv.ID = "s-folder-test"
	srv.Username, srv.Password = "alice", "secret"

	// Folder mode ascending: omits Recursive and IncludeItemTypes, puts folders first.
	if _, err := MediaServerItems(srv, "http://gw", MSQuery{
		ParentID:  "lib-1",
		Recursive: false,
		SortBy:    "name",
		SortOrder: "asc",
	}); err != nil {
		t.Fatalf("asc folder query: %v", err)
	}
	// Folder mode descending: must not prepend IsFolder, because single SortOrder=Descending flips folders to the bottom.
	if _, err := MediaServerItems(srv, "http://gw", MSQuery{
		ParentID:  "lib-1",
		Recursive: false,
		SortBy:    "name",
		SortOrder: "desc",
	}); err != nil {
		t.Fatalf("desc folder query: %v", err)
	}

	if len(got) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(got))
	}
	asc := got[0]
	if asc.Get("Recursive") != "" || asc.Get("IncludeItemTypes") != "" {
		t.Fatalf("asc folder query should omit Recursive/IncludeItemTypes: %v", asc)
	}
	if asc.Get("SortBy") != "IsFolder,SortName" || asc.Get("SortOrder") != "Ascending" {
		t.Fatalf("asc sort mismatch: SortBy=%q SortOrder=%q", asc.Get("SortBy"), asc.Get("SortOrder"))
	}
	desc := got[1]
	if desc.Get("SortBy") != "SortName" || desc.Get("SortOrder") != "Descending" {
		t.Fatalf("desc sort should not prepend IsFolder: SortBy=%q SortOrder=%q", desc.Get("SortBy"), desc.Get("SortOrder"))
	}
}

func TestMediaServerItemsFolderPreviewFallback(t *testing.T) {
	resetCache := func() {
		msFolderCoverMu.Lock()
		clear(msFolderCoverCache)
		msFolderCoverMu.Unlock()
	}
	resetCache()
	t.Cleanup(resetCache)

	var mu sync.Mutex
	childQueries := map[string]int{}
	mux := http.NewServeMux()
	mux.HandleFunc("/Users/AuthenticateByName", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"AccessToken": "tok-preview", "User": map[string]string{"Id": "u1"}})
	})
	mux.HandleFunc("/Users/u1/Items", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		parent := q.Get("ParentId")
		if parent == "lib-preview" {
			items := []map[string]any{
				{"Id": "f-own-primary", "Name": "OwnPrimary", "Type": "Folder", "IsFolder": true, "ImageTags": map[string]string{"Primary": "p-own"}},
				{"Id": "f-own-thumb", "Name": "OwnThumb", "Type": "Folder", "IsFolder": true, "ImageTags": map[string]string{"Thumb": "t-own"}},
				{"Id": "f-child-primary", "Name": "ChildPrimary", "Type": "Folder", "IsFolder": true},
				{"Id": "f-child-ep", "Name": "ChildEp", "Type": "Folder", "IsFolder": true},
				{"Id": "f-child-adult", "Name": "ChildAdult", "Type": "Folder", "IsFolder": true},
				{"Id": "f-child-thumb", "Name": "ChildThumb", "Type": "Folder", "IsFolder": true},
				{"Id": "f-child-backdrop", "Name": "ChildBackdrop", "Type": "Folder", "IsFolder": true},
				{"Id": "f-empty", "Name": "Empty", "Type": "Folder", "IsFolder": true},
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"Items": items, "TotalRecordCount": len(items)})
			return
		}
		mu.Lock()
		childQueries[parent]++
		mu.Unlock()
		var children []map[string]any
		switch parent {
		case "f-child-primary":
			children = []map[string]any{
				{"Id": "ep-no-series", "Type": "Episode", "ImageTags": map[string]string{"Primary": "ep-img"}},
				{"Id": "mv-1", "Type": "Movie", "ImageTags": map[string]string{"Primary": "mv-tag"}},
			}
		case "f-child-ep":
			children = []map[string]any{
				{"Id": "ep-1", "Type": "Episode", "SeriesId": "ser-1", "SeriesPrimaryImageTag": "ser-tag", "ImageTags": map[string]string{"Primary": "ep-thumb"}},
			}
		case "f-child-adult":
			children = []map[string]any{
				{"Id": "ad-1", "Type": "Movie", "OfficialRating": "JP-18+", "ImageTags": map[string]string{"Primary": "ad-tag"}},
			}
		case "f-child-thumb":
			children = []map[string]any{
				{"Id": "th-1", "Type": "Video", "ImageTags": map[string]string{"Thumb": "th-tag"}},
			}
		case "f-child-backdrop":
			children = []map[string]any{
				{"Id": "bd-1", "Type": "Video", "BackdropImageTags": []string{"bd-tag"}},
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"Items": children, "TotalRecordCount": len(children)})
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()

	srv := serverFor("Emby", ts.URL)
	srv.ID = "s-folder-preview"
	srv.Username, srv.Password = "alice", "secret"

	page, err := MediaServerItems(srv, "http://gw", MSQuery{
		ParentID:  "lib-preview",
		Recursive: false,
		SortBy:    "name",
		SortOrder: "asc",
	})
	if err != nil {
		t.Fatalf("first folder preview query: %v", err)
	}
	byID := map[string]MSItem{}
	for _, it := range page.Items {
		byID[it.ID] = it
	}

	checks := []struct {
		id   string
		want []string
		deny []string
	}{
		{"f-own-primary", []string{"/f-own-primary?", "type=Primary", "tag=p-own"}, nil},
		{"f-own-thumb", []string{"/f-own-thumb?", "type=Thumb", "tag=t-own", "w=640"}, nil},
		{"f-child-primary", []string{"/mv-1?", "type=Primary", "tag=mv-tag"}, nil},
		{"f-child-ep", []string{"/ser-1?", "type=Primary", "tag=ser-tag"}, nil},
		{"f-child-adult", []string{"/ad-1?", "type=Primary", "tag=ad-tag", "adult=1"}, nil},
		{"f-child-thumb", []string{"/th-1?", "type=Thumb", "tag=th-tag", "w=640"}, nil},
		{"f-child-backdrop", []string{"/bd-1?", "type=Backdrop", "tag=bd-tag", "w=640"}, nil},
	}
	for _, tc := range checks {
		got := byID[tc.id].PosterURL
		for _, sub := range tc.want {
			if !strings.Contains(got, sub) {
				t.Errorf("%s PosterURL=%q missing %q", tc.id, got, sub)
			}
		}
		for _, sub := range tc.deny {
			if strings.Contains(got, sub) {
				t.Errorf("%s PosterURL=%q unexpectedly contains %q", tc.id, got, sub)
			}
		}
	}
	if byID["f-empty"].PosterURL != "" {
		t.Fatalf("empty folder should have empty PosterURL, got %q", byID["f-empty"].PosterURL)
	}

	mu.Lock()
	if childQueries["f-own-primary"] != 0 || childQueries["f-own-thumb"] != 0 {
		mu.Unlock()
		t.Fatalf("folders with own images should not query children: %v", childQueries)
	}
	firstSnapshot := map[string]int{}
	for k, v := range childQueries {
		firstSnapshot[k] = v
	}
	mu.Unlock()

	if _, err := MediaServerItems(srv, "http://gw", MSQuery{
		ParentID:  "lib-preview",
		Recursive: false,
		SortBy:    "name",
		SortOrder: "asc",
	}); err != nil {
		t.Fatalf("second folder preview query: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	for k, v := range childQueries {
		if v != firstSnapshot[k] {
			t.Fatalf("expected cache hit for %s: before=%d after=%d", k, firstSnapshot[k], v)
		}
	}
}
