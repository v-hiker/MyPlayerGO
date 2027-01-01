package vfs

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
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
