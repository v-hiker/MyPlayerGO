package service

import (
	"errors"
	"regexp"
	"strings"
	"sync"

	"github.com/egoist/mygo"

	"github.com/WhiteBr1ck/MyPlayerGO/internal/i18n"
	"github.com/WhiteBr1ck/MyPlayerGO/internal/store"
	"github.com/WhiteBr1ck/MyPlayerGO/internal/vfs"
	"github.com/WhiteBr1ck/MyPlayerGO/internal/winx"
)

var historyRemoteIDRe = regexp.MustCompile(`(?i)/(?:Videos|Audio)/([0-9a-f-]+)/`)

func (a *AppAPI) excludedMSViews(serverID string) map[string]bool {
	prefix := "ms:" + serverID + ":"
	var out map[string]bool
	for _, k := range a.store.Snapshot().Settings.HomeExcludeLibs {
		if strings.HasPrefix(k, prefix) {
			id := strings.TrimPrefix(k, prefix)
			if id != "" {
				if out == nil {
					out = make(map[string]bool)
				}
				out[id] = true
			}
		}
	}
	return out
}

func historyRemoteID(h store.HistoryEntry) string {
	if h.RemoteID != "" {
		return h.RemoteID
	}
	if m := historyRemoteIDRe.FindStringSubmatch(h.Path); len(m) == 2 {
		return m[1]
	}
	return ""
}

// The Jellyfin / Emby pages: home rows, libraries, series, user data.

func (a *AppAPI) mediaServer(id string) (store.MountServer, error) {
	srv, ok := a.serverByID(id)
	if !ok {
		return srv, errors.New(i18n.T("svc.err.serverNotFound"))
	}
	if !vfs.IsMediaServer(srv.Protocol) {
		return srv, errors.New(i18n.T("svc.err.notMediaServer"))
	}
	return srv, nil
}

// MSViews returns only a media server's library list (/Views), without home rows or counts.
func (a *AppAPI) MSViews(serverID string) ([]vfs.MSItem, error) {
	srv, err := a.mediaServer(serverID)
	if err != nil {
		return []vfs.MSItem{}, err
	}
	views, err := vfs.MediaServerViews(srv, a.gateway.BaseURL)
	if views == nil {
		views = []vfs.MSItem{}
	}
	return views, err
}

// MSHome returns a media server's home page.
func (a *AppAPI) MSHome(serverID string) (vfs.MSHome, error) {
	srv, err := a.mediaServer(serverID)
	if err != nil {
		return vfs.MSHome{}, err
	}
	h, err := vfs.MediaServerHomeFiltered(srv, a.gateway.BaseURL, a.excludedMSViews(serverID))
	a.markServer(serverID, err, -1, -1)
	return h, err
}

// MSContinue returns the home page's rows that change with playback.
func (a *AppAPI) MSContinue(serverID string) (vfs.MSContinue, error) {
	srv, err := a.mediaServer(serverID)
	if err != nil {
		return vfs.MSContinue{}, err
	}
	return vfs.MediaServerContinueFiltered(srv, a.gateway.BaseURL, a.excludedMSViews(serverID))
}

// MSLatest returns the newest items of the libraries ids, in their order.
func (a *AppAPI) MSLatest(serverID string, ids []string) ([][]vfs.MSItem, error) {
	srv, err := a.mediaServer(serverID)
	if err != nil {
		return nil, err
	}
	return vfs.MediaServerLatest(srv, a.gateway.BaseURL, ids)
}

// MSViewCounts returns how much each of the libraries views holds.
func (a *AppAPI) MSViewCounts(serverID string, views []vfs.MSViewCount) ([]vfs.MSViewCount, error) {
	srv, err := a.mediaServer(serverID)
	if err != nil {
		return nil, err
	}
	return vfs.MediaServerViewCounts(srv, views)
}

// MSCounts returns how much a media server holds (films, series, episodes).
func (a *AppAPI) MSCounts(serverID string) (vfs.MSCounts, error) {
	srv, err := a.mediaServer(serverID)
	if err != nil {
		return vfs.MSCounts{}, err
	}
	return vfs.MediaServerCounts(srv)
}

// MSUser returns the signed-in user of a media server (name and avatar).
func (a *AppAPI) MSUser(serverID string) (vfs.MSUser, error) {
	srv, err := a.mediaServer(serverID)
	if err != nil {
		return vfs.MSUser{}, err
	}
	return vfs.MediaServerUser(srv, a.gateway.BaseURL)
}

// MSItems runs a query against a media server.
func (a *AppAPI) MSItems(serverID string, q vfs.MSQuery) (vfs.MSPage, error) {
	srv, err := a.mediaServer(serverID)
	if err != nil {
		return vfs.MSPage{Items: []vfs.MSItem{}}, err
	}
	return vfs.MediaServerItemsFiltered(srv, a.gateway.BaseURL, q, a.excludedMSViews(serverID))
}

// ResolveHistoryLibraries backfills LibraryID on existing Emby/Jellyfin history
// entries for servers that have excluded libraries configured.
func (a *AppAPI) ResolveHistoryLibraries() ([]store.HistoryEntry, error) {
	snap := a.store.Snapshot()
	type task struct {
		serverID string
		itemID   string
		srv      store.MountServer
	}
	seen := make(map[string]struct{})
	var tasks []task
	for _, h := range snap.History {
		if h.LibraryID != "" {
			continue
		}
		if len(a.excludedMSViews(h.ServerID)) == 0 {
			continue
		}
		itemID := historyRemoteID(h)
		if itemID == "" {
			continue
		}
		srv, ok := a.serverByID(h.ServerID)
		if !ok || (srv.Protocol != "Emby" && srv.Protocol != "Jellyfin") {
			continue
		}
		key := h.ServerID + "|" + itemID
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		tasks = append(tasks, task{serverID: h.ServerID, itemID: itemID, srv: srv})
	}
	if len(tasks) == 0 {
		return snap.History, nil
	}
	resolved := make(map[string]string, len(tasks))
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, 6)
	for _, tk := range tasks {
		slots <- struct{}{}
		wg.Add(1)
		go func(t task) {
			defer func() { <-slots; wg.Done() }()
			libID, err := vfs.MediaServerItemLibrary(t.srv, t.itemID)
			if err == nil && libID != "" {
				mu.Lock()
				resolved[t.serverID+"|"+t.itemID] = libID
				mu.Unlock()
			}
		}(tk)
	}
	wg.Wait()
	if len(resolved) == 0 {
		return snap.History, nil
	}
	changed := false
	_ = a.store.Update(func(s *store.State) {
		for i := range s.History {
			if s.History[i].LibraryID != "" {
				continue
			}
			itemID := historyRemoteID(s.History[i])
			if libID, ok := resolved[s.History[i].ServerID+"|"+itemID]; ok && libID != "" {
				s.History[i].LibraryID = libID
				changed = true
			}
		}
	})
	out := a.store.Snapshot().History
	if changed {
		broadcastHistory(a, out)
	}
	return out, nil
}

// MSItem returns one item.
func (a *AppAPI) MSItem(serverID, id string) (vfs.MSItem, error) {
	srv, err := a.mediaServer(serverID)
	if err != nil {
		return vfs.MSItem{}, err
	}
	return vfs.MediaServerItem(srv, a.gateway.BaseURL, id)
}

// MSSeasons lists a series' seasons.
func (a *AppAPI) MSSeasons(serverID, seriesID string) ([]vfs.MSItem, error) {
	srv, err := a.mediaServer(serverID)
	if err != nil {
		return []vfs.MSItem{}, err
	}
	return vfs.MediaServerSeasons(srv, a.gateway.BaseURL, seriesID)
}

// MSEpisodes lists a season's episodes.
func (a *AppAPI) MSEpisodes(serverID, seriesID, seasonID string) ([]vfs.MSItem, error) {
	srv, err := a.mediaServer(serverID)
	if err != nil {
		return []vfs.MSItem{}, err
	}
	return vfs.MediaServerEpisodes(srv, a.gateway.BaseURL, seriesID, seasonID)
}

// MSNextUp is the next episode of a series, or null.
func (a *AppAPI) MSNextUp(serverID, seriesID string) (*vfs.MSItem, error) {
	srv, err := a.mediaServer(serverID)
	if err != nil {
		return nil, err
	}
	return vfs.MediaServerNextUp(srv, a.gateway.BaseURL, seriesID)
}

// MSSimilar lists items like this one.
func (a *AppAPI) MSSimilar(serverID, id string) ([]vfs.MSItem, error) {
	srv, err := a.mediaServer(serverID)
	if err != nil {
		return []vfs.MSItem{}, err
	}
	return vfs.MediaServerSimilar(srv, a.gateway.BaseURL, id)
}

// MSGenres lists a library's genres.
func (a *AppAPI) MSGenres(serverID, parentID string) ([]string, error) {
	srv, err := a.mediaServer(serverID)
	if err != nil {
		return []string{}, err
	}
	return vfs.MediaServerGenres(srv, parentID)
}

// OpenExternal opens a web page (an item's IMDb or TMDB page) in the
// browser; only http(s) addresses.
func (a *AppAPI) OpenExternal(url string) error {
	if !strings.HasPrefix(url, "https://") && !strings.HasPrefix(url, "http://") {
		return errors.New(i18n.T("svc.err.webUrlOnly"))
	}
	return mygo.Shell.OpenExternal(url)
}

// DolbyExtension reports whether Windows has the Dolby Vision Extensions.
func (a *AppAPI) DolbyExtension() bool { return winx.DolbyExtension() }

// GetDolbyExtension opens their page in the Microsoft Store (free), in the
// browser where the Store app is missing.
func (a *AppAPI) GetDolbyExtension() error {
	const id = "9PLTG1LWPHLF"
	if mygo.Shell.OpenExternal("ms-windows-store://pdp/?ProductId="+id) == nil {
		return nil
	}
	return mygo.Shell.OpenExternal("https://apps.microsoft.com/detail/" + id)
}

// SetCaptionDark draws the library window's caption buttons for a dark
// page (a film's page, whatever the app's theme), or for the app's theme.
func (a *AppAPI) SetCaptionDark(dark bool) {
	a.captionDark.Store(dark)
	a.mu.Lock()
	w := a.mainWin
	a.mu.Unlock()
	if w == nil || w.IsDestroyed() {
		return
	}
	captionTheme(w, mygo.ThemeSystem, dark)
}

// MSPerson returns an actor's or a director's page.
func (a *AppAPI) MSPerson(serverID, id string) (vfs.MSPerson, error) {
	srv, err := a.mediaServer(serverID)
	if err != nil {
		return vfs.MSPerson{Links: []vfs.MSLink{}}, err
	}
	return vfs.MediaServerPerson(srv, a.gateway.BaseURL, id)
}

// MSSetPlayed marks an item watched or unwatched on the server.
func (a *AppAPI) MSSetPlayed(serverID, id string, played bool) error {
	srv, err := a.mediaServer(serverID)
	if err != nil {
		return err
	}
	// The accounts it is told to are those of now, not of when it is done.
	to := a.outsideDirs()
	if err := vfs.MediaServerSetPlayed(srv, id, played); err != nil {
		return err
	}
	go a.markElsewhere(to, srv, id, played)
	return nil
}

// MSSetFavorite adds an item to the server's favourites or removes it.
func (a *AppAPI) MSSetFavorite(serverID, id string, fav bool) error {
	srv, err := a.mediaServer(serverID)
	if err != nil {
		return err
	}
	if srv.Protocol == "Plex" {
		return a.setPlexFavorite(serverID, id, fav)
	}
	return vfs.MediaServerSetFavorite(srv, id, fav)
}
