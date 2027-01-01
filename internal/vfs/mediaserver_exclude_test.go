package vfs

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestMediaServerHomeFilteredAndAncestors(t *testing.T) {
	var ancestorCalls atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/Users/AuthenticateByName", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"AccessToken": "tok-excl", "User": map[string]string{"Id": "u1"}})
	})
	mux.HandleFunc("/Users/u1", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"Id": "u1", "Name": "alice"})
	})
	mux.HandleFunc("/Users/u1/Views", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"Items": []map[string]any{
			{"Id": "lib-movies", "Name": "Movies", "CollectionType": "movies", "IsFolder": true},
			{"Id": "lib-secret", "Name": "Private", "CollectionType": "homevideos", "IsFolder": true},
			{"Id": "lib-tv", "Name": "TV", "CollectionType": "tvshows", "IsFolder": true},
		}})
	})
	mux.HandleFunc("/Users/u1/Items/Latest", func(w http.ResponseWriter, r *http.Request) {
		pid := r.URL.Query().Get("ParentId")
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"Id": "latest-" + pid, "Name": "Latest " + pid, "Type": "Movie"},
		})
	})
	mux.HandleFunc("/Users/u1/Items/Resume", func(w http.ResponseWriter, r *http.Request) {
		pid := r.URL.Query().Get("ParentId")
		if pid == "" {
			t.Errorf("Resume should be scoped by ParentId when excludeViews is set")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"Items": []map[string]any{
			{"Id": "res-" + pid, "Name": "Res " + pid, "Type": "Movie", "UserData": map[string]any{"LastPlayedDate": "2027-01-01T00:00:00Z"}},
		}})
	})
	mux.HandleFunc("/Shows/NextUp", func(w http.ResponseWriter, r *http.Request) {
		pid := r.URL.Query().Get("ParentId")
		if pid == "" {
			t.Errorf("NextUp should be scoped by ParentId when excludeViews is set")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"Items": []map[string]any{
			{"Id": "nu-" + pid, "Name": "NU " + pid, "Type": "Episode"},
		}})
	})
	mux.HandleFunc("/Users/u1/Items", func(w http.ResponseWriter, r *http.Request) {
		pid := r.URL.Query().Get("ParentId")
		if pid == "" {
			t.Errorf("Scoped Items query should include ParentId")
		}
		if strings.Contains(r.URL.Query().Get("Filters"), "IsFavorite") {
			_ = json.NewEncoder(w).Encode(map[string]any{"Items": []map[string]any{
				{"Id": "fav-" + pid, "Name": "Fav " + pid, "Type": "Movie", "UserData": map[string]any{"IsFavorite": true}},
			}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"Items": []map[string]any{
			{"Id": "feat-" + pid, "Name": "Feat " + pid, "Type": "Movie", "BackdropImageTags": []string{"b1"}},
		}})
	})
	mux.HandleFunc("/Items/item-99/Ancestors", func(w http.ResponseWriter, r *http.Request) {
		ancestorCalls.Add(1)
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"Id": "folder-1", "Type": "Folder"},
			{"Id": "lib-secret", "Type": "CollectionFolder"},
		})
	})

	ts := httptest.NewServer(mux)
	defer ts.Close()
	srv := serverFor("Emby", ts.URL)
	srv.ID = "s-exclude-test"
	srv.Username, srv.Password = "alice", "secret"

	msViewsCache.Delete(srv.ID)
	msItemLibCache.Delete(srv.ID + "|item-99")

	exclude := map[string]bool{"lib-secret": true}
	h, err := MediaServerHomeFiltered(srv, "http://gw", exclude)
	if err != nil {
		t.Fatalf("MediaServerHomeFiltered: %v", err)
	}
	// All views must remain visible so the Libraries tab and picker still show them.
	if len(h.Views) != 3 {
		t.Fatalf("expected 3 views kept intact, got %d", len(h.Views))
	}
	for _, sh := range h.Latest {
		if sh.View.ID == "lib-secret" {
			t.Fatalf("excluded library leaked into Latest")
		}
	}
	for _, p := range h.Pending {
		if p == "lib-secret" {
			t.Fatalf("excluded library leaked into Pending")
		}
	}
	for _, list := range [][]MSItem{h.Resume, h.NextUp, h.Featured, h.Favorites} {
		for _, it := range list {
			if strings.Contains(it.ID, "lib-secret") {
				t.Fatalf("excluded library leaked into home row: %s", it.ID)
			}
		}
	}
	if len(h.NextUp) != 1 || h.NextUp[0].ID != "nu-lib-tv" {
		t.Fatalf("unexpected NextUp: %+v", h.NextUp)
	}

	cont, err := MediaServerContinueFiltered(srv, "http://gw", exclude)
	if err != nil {
		t.Fatalf("MediaServerContinueFiltered: %v", err)
	}
	for _, it := range append(cont.Resume, cont.NextUp...) {
		if strings.Contains(it.ID, "lib-secret") {
			t.Fatalf("excluded library leaked into continue: %s", it.ID)
		}
	}

	libID, err := MediaServerItemLibrary(srv, "item-99")
	if err != nil || libID != "lib-secret" {
		t.Fatalf("MediaServerItemLibrary: got %q err=%v", libID, err)
	}
	// Second lookup must hit cache.
	libID2, err := MediaServerItemLibrary(srv, "item-99")
	if err != nil || libID2 != "lib-secret" || ancestorCalls.Load() != 1 {
		t.Fatalf("expected cached lookup (calls=%d): got %q err=%v", ancestorCalls.Load(), libID2, err)
	}
}

func TestMediaServerViewsLightweight(t *testing.T) {
	var viewCalls atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/Users/AuthenticateByName", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"AccessToken": "tok-views", "User": map[string]string{"Id": "u1"}})
	})
	mux.HandleFunc("/Users/u1/Views", func(w http.ResponseWriter, r *http.Request) {
		viewCalls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"Items": []map[string]any{
			{"Id": "v1", "Name": "Movies", "CollectionType": "movies", "IsFolder": true},
			{"Id": "v2", "Name": "TV", "CollectionType": "tvshows", "IsFolder": true},
		}})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected extra request: %s", r.URL.Path)
		w.WriteHeader(404)
	})

	ts := httptest.NewServer(mux)
	defer ts.Close()
	srv := serverFor("Emby", ts.URL)
	srv.ID = "s-views-only-test"
	srv.Username, srv.Password = "alice", "secret"
	msViewsCache.Delete(srv.ID)

	views, err := MediaServerViews(srv, "http://gw")
	if err != nil || len(views) != 2 {
		t.Fatalf("MediaServerViews: got %d err=%v", len(views), err)
	}
	views2, err := MediaServerViews(srv, "http://gw")
	if err != nil || len(views2) != 2 || viewCalls.Load() != 1 {
		t.Fatalf("expected cached MediaServerViews (calls=%d): got %d err=%v", viewCalls.Load(), len(views2), err)
	}
}
