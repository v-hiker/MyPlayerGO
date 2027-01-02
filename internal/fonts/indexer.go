package fonts

import (
	"bufio"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"golang.org/x/image/font/sfnt"

	"github.com/WhiteBr1ck/MyPlayerGO/internal/store"
)

type FontMatch struct {
	Name    string `json:"name"`
	Matched bool   `json:"matched"`
	Path    string `json:"path,omitempty"`
}

type Indexer struct {
	mu       sync.RWMutex
	stageDir string
	// normalized font name -> file paths
	byName map[string][]string
	// normalized alias -> canonical font family name
	aliasToFamily map[string]string
	// folderID -> file paths
	byFolder map[string][]string
	// folderID -> sorted canonical font families
	familiesByFolder map[string][]string
	// film are the fonts that came with the film playing (AddFilmFonts).
	film []string
}

func NewIndexer(stageDir string) *Indexer {
	_ = os.MkdirAll(stageDir, 0o755)
	return &Indexer{
		stageDir:         stageDir,
		byName:           make(map[string][]string),
		aliasToFamily:    make(map[string]string),
		byFolder:         make(map[string][]string),
		familiesByFolder: make(map[string][]string),
	}
}

func normalizeFontName(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "@")
	return strings.ToLower(s)
}

type parsedFace struct {
	family string   // canonical family name: TypographicFamily, falling back to Family
	names  []string // all ASS lookup aliases
}

func extractFaceFromSFNT(f *sfnt.Font) parsedFace {
	var buf sfnt.Buffer
	family := ""
	for _, id := range []sfnt.NameID{sfnt.NameIDTypographicFamily, sfnt.NameIDFamily} {
		if v, err := f.Name(&buf, id); err == nil {
			if v = strings.TrimSpace(v); v != "" {
				family = v
				break
			}
		}
	}
	ids := []sfnt.NameID{
		sfnt.NameIDFamily,
		sfnt.NameIDFull,
		sfnt.NameIDPostScript,
		sfnt.NameIDTypographicFamily,
	}
	seen := map[string]struct{}{}
	var names []string
	for _, id := range ids {
		if v, err := f.Name(&buf, id); err == nil && strings.TrimSpace(v) != "" {
			v = strings.TrimSpace(v)
			if _, ok := seen[v]; !ok {
				seen[v] = struct{}{}
				names = append(names, v)
			}
		}
	}
	if family == "" && len(names) > 0 {
		family = names[0]
	}
	return parsedFace{family: family, names: names}
}

func parseFontFaces(path string) []parsedFace {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	ext := strings.ToLower(filepath.Ext(path))
	var faces []parsedFace
	if ext == ".ttc" || ext == ".otc" {
		if col, err := sfnt.ParseCollection(data); err == nil {
			for i := 0; i < col.NumFonts(); i++ {
				if f, err := col.Font(i); err == nil {
					if face := extractFaceFromSFNT(f); len(face.names) > 0 {
						faces = append(faces, face)
					}
				}
			}
		}
	} else {
		if f, err := sfnt.Parse(data); err == nil {
			if face := extractFaceFromSFNT(f); len(face.names) > 0 {
				faces = append(faces, face)
			}
		}
	}
	// Fallback to base file stem if binary parsing yielded nothing
	if len(faces) == 0 {
		stem := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		if stem != "" {
			faces = append(faces, parsedFace{family: stem, names: []string{stem}})
		}
	}
	return faces
}

// ScanFolder recursively walks a user directory, extracts canonical font
// family names for pickers and full aliases for ASS/libass matching without
// requiring OS font installation.
func (idx *Indexer) ScanFolder(folderID, rootPath string) (count int, families []string, err error) {
	info, err := os.Stat(rootPath)
	if err != nil || !info.IsDir() {
		return 0, nil, err
	}

	famSet := map[string]struct{}{}
	var files []string
	localMap := map[string][]string{}
	localAlias := map[string]string{}

	_ = filepath.WalkDir(rootPath, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(p))
		if ext != ".ttf" && ext != ".otf" && ext != ".ttc" && ext != ".otc" {
			return nil
		}
		files = append(files, p)
		for _, face := range parseFontFaces(p) {
			if face.family != "" {
				famSet[face.family] = struct{}{}
			}
			famKey := normalizeFontName(face.family)
			for _, n := range face.names {
				key := normalizeFontName(n)
				if !slices.Contains(localMap[key], p) {
					localMap[key] = append(localMap[key], p)
				}
				if face.family != "" {
					if key == famKey || localAlias[key] == "" {
						localAlias[key] = face.family
					}
				}
			}
		}
		return nil
	})

	for fam := range famSet {
		families = append(families, fam)
	}
	sort.Strings(families)

	idx.mu.Lock()
	idx.byFolder[folderID] = files
	idx.familiesByFolder[folderID] = slices.Clone(families)
	for k, v := range localMap {
		for _, p := range v {
			if !slices.Contains(idx.byName[k], p) {
				idx.byName[k] = append(idx.byName[k], p)
			}
		}
	}
	for k, fam := range localAlias {
		if cur := idx.aliasToFamily[k]; cur == "" || (k == normalizeFontName(fam) && k != normalizeFontName(cur)) {
			idx.aliasToFamily[k] = fam
		}
	}
	idx.mu.Unlock()

	return len(files), families, nil
}

// RebuildAll indexes all currently enabled font folders from state.
func (idx *Indexer) RebuildAll(folders []store.FontFolder) {
	idx.mu.Lock()
	idx.byName = make(map[string][]string)
	idx.aliasToFamily = make(map[string]string)
	idx.byFolder = make(map[string][]string)
	idx.familiesByFolder = make(map[string][]string)
	idx.mu.Unlock()

	for _, f := range folders {
		if f.Enabled {
			_, _, _ = idx.ScanFolder(f.ID, f.Path)
		}
	}
}

// ResolveFamily maps any indexed alias (such as a PostScript or full name)
// back to the font's canonical family name, or returns the trimmed name as-is.
func (idx *Indexer) ResolveFamily(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return ""
	}
	idx.mu.RLock()
	fam := idx.aliasToFamily[normalizeFontName(trimmed)]
	idx.mu.RUnlock()
	if fam != "" {
		return fam
	}
	return trimmed
}

// FolderFamilies returns a copy of the canonical font families indexed for folderID.
func (idx *Indexer) FolderFamilies(folderID string) ([]string, bool) {
	idx.mu.RLock()
	fams, ok := idx.familiesByFolder[folderID]
	if !ok {
		idx.mu.RUnlock()
		return nil, false
	}
	out := slices.Clone(fams)
	idx.mu.RUnlock()
	return out, true
}

// EnsureFontStaged copies or links the files matching fontName into the active
// staging folder. added is true when at least one new file was placed there.
func (idx *Indexer) EnsureFontStaged(fontName string) (stageDir string, added bool) {
	key := normalizeFontName(fontName)
	if key == "" {
		return "", false
	}
	idx.mu.RLock()
	paths := slices.Clone(idx.byName[key])
	idx.mu.RUnlock()
	if len(paths) == 0 {
		return "", false
	}
	dir := filepath.Join(idx.stageDir, "active")
	_ = os.MkdirAll(dir, 0o755)
	for _, p := range paths {
		dst := filepath.Join(dir, filepath.Base(p))
		_, err := os.Stat(dst)
		existed := err == nil
		if linkOrCopy(p, dst) == nil && !existed {
			added = true
		}
	}
	return dir, added
}

var fnOverrideRe = regexp.MustCompile(`\\fn([^\\}]+)`)

// ParseASSRequiredFonts scans an .ass/.ssa file and extracts all font family names referenced
// in [V4+ Styles] and inline {\fn...} dialogue overrides.
func ParseASSRequiredFonts(assPath string) []string {
	f, err := os.Open(assPath)
	if err != nil {
		return nil
	}
	defer f.Close()

	seen := map[string]struct{}{}
	var out []string
	add := func(name string) {
		name = strings.TrimSpace(strings.TrimPrefix(name, "@"))
		if name == "" {
			return
		}
		if _, ok := seen[name]; !ok {
			seen[name] = struct{}{}
			out = append(out, name)
		}
	}

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "Style:") {
			rest := strings.TrimPrefix(line, "Style:")
			parts := strings.Split(rest, ",")
			if len(parts) >= 2 {
				add(parts[1])
			}
		} else if strings.HasPrefix(line, "Dialogue:") && strings.Contains(line, `\fn`) {
			matches := fnOverrideRe.FindAllStringSubmatch(line, -1)
			for _, m := range matches {
				if len(m) >= 2 {
					add(m[1])
				}
			}
		}
	}
	return out
}

// FindSiblingASS finds external .ass/.ssa subtitle files matching the video's stem in the same folder.
func FindSiblingASS(videoPath string) []string {
	dir := filepath.Dir(videoPath)
	base := strings.ToLower(strings.TrimSuffix(filepath.Base(videoPath), filepath.Ext(videoPath)))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if ext != ".ass" && ext != ".ssa" {
			continue
		}
		nameLower := strings.ToLower(e.Name())
		if strings.HasPrefix(nameLower, base) || len(entries) < 20 {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

func linkOrCopy(src, dst string) error {
	if _, err := os.Stat(dst); err == nil {
		return nil
	}
	if err := os.Link(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

// AddFilmFonts puts fonts of the film playing beside the staged ones and
// returns the folder.
func (idx *Indexer) AddFilmFonts(files []string) string {
	dir := filepath.Join(idx.stageDir, "active")
	_ = os.MkdirAll(dir, 0o755)
	idx.mu.Lock()
	defer idx.mu.Unlock()
	for _, f := range files {
		if !slices.Contains(idx.film, f) {
			idx.film = append(idx.film, f)
			_ = linkOrCopy(f, filepath.Join(dir, filepath.Base(f)))
		}
	}
	return dir
}

// DropFilmFonts forgets them: another film begins.
func (idx *Indexer) DropFilmFonts() {
	idx.mu.Lock()
	idx.film = nil
	idx.mu.Unlock()
}

// StageForVideo prepares a clean flat --sub-fonts-dir folder for MPV.
//   - If external .ass files exist, it matches exact required fonts and links/copies them.
//   - Any extraFonts requested by the caller (e.g. chosen subtitle/fallback font) are always staged.
//   - If total indexed external fonts <= 300, it also flattens them into the session folder so
//     even internal MKV-muxed ASS tracks automatically resolve fonts without OS installation.
func (idx *Indexer) StageForVideo(videoPath string, extraFonts ...string) (stageDir string, matches []FontMatch) {
	sessionDir := filepath.Join(idx.stageDir, "active")
	_ = os.RemoveAll(sessionDir)
	_ = os.MkdirAll(sessionDir, 0o755)

	idx.mu.RLock()
	defer idx.mu.RUnlock()

	stagedFiles := map[string]struct{}{}
	stageOne := func(src string) {
		if _, ok := stagedFiles[src]; ok {
			return
		}
		stagedFiles[src] = struct{}{}
		dst := filepath.Join(sessionDir, filepath.Base(src))
		_ = linkOrCopy(src, dst)
	}

	// 1. Parse sibling .ass subtitles for explicit diagnostics & targeted staging
	if !strings.HasPrefix(videoPath, "http://") && !strings.HasPrefix(videoPath, "https://") {
		assFiles := FindSiblingASS(videoPath)
		reqSeen := map[string]struct{}{}
		for _, ass := range assFiles {
			for _, fontName := range ParseASSRequiredFonts(ass) {
				if _, dup := reqSeen[fontName]; dup {
					continue
				}
				reqSeen[fontName] = struct{}{}
				key := normalizeFontName(fontName)
				paths := idx.byName[key]
				if len(paths) > 0 {
					for _, p := range paths {
						stageOne(p)
					}
					matches = append(matches, FontMatch{
						Name:    fontName,
						Matched: true,
						Path:    paths[0],
					})
				} else {
					matches = append(matches, FontMatch{
						Name:    fontName,
						Matched: false,
					})
				}
			}
		}
	}

	for _, p := range idx.film {
		stageOne(p)
	}

	for _, name := range extraFonts {
		if key := normalizeFontName(name); key != "" {
			for _, p := range idx.byName[key] {
				stageOne(p)
			}
		}
	}

	// 2. Also stage flattened font library (up to 300 files) so muxed internal MKV ASS subtitles resolve seamlessly
	total := 0
	for _, list := range idx.byFolder {
		total += len(list)
	}
	if total > 0 && total <= 300 {
		for _, list := range idx.byFolder {
			for _, p := range list {
				stageOne(p)
			}
		}
	}

	if len(stagedFiles) == 0 {
		return "", matches
	}
	return sessionDir, matches
}
