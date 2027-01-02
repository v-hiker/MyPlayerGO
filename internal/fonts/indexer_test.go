package fonts

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"testing"
	"unicode/utf16"

	"golang.org/x/image/font/sfnt"
)

func buildMinimalTTF(t *testing.T, names map[sfnt.NameID]string) []byte {
	t.Helper()

	encodeUTF16BE := func(s string) []byte {
		u := utf16.Encode([]rune(s))
		b := make([]byte, len(u)*2)
		for i, r := range u {
			binary.BigEndian.PutUint16(b[i*2:], r)
		}
		return b
	}

	// Build name table (format 0, platformID=3 Windows, encodingID=1 Unicode BMP, langID=0x0409 en-US)
	ids := make([]sfnt.NameID, 0, len(names))
	for id := range names {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	var nameBuf bytes.Buffer
	var strStorage bytes.Buffer
	binary.Write(&nameBuf, binary.BigEndian, uint16(0)) // format
	binary.Write(&nameBuf, binary.BigEndian, uint16(len(ids)))
	binary.Write(&nameBuf, binary.BigEndian, uint16(6+12*len(ids)))
	for _, id := range ids {
		enc := encodeUTF16BE(names[id])
		binary.Write(&nameBuf, binary.BigEndian, uint16(3)) // platformID
		binary.Write(&nameBuf, binary.BigEndian, uint16(1)) // encodingID
		binary.Write(&nameBuf, binary.BigEndian, uint16(0x0409))
		binary.Write(&nameBuf, binary.BigEndian, uint16(id))
		binary.Write(&nameBuf, binary.BigEndian, uint16(len(enc)))
		binary.Write(&nameBuf, binary.BigEndian, uint16(strStorage.Len()))
		strStorage.Write(enc)
	}
	nameBuf.Write(strStorage.Bytes())

	// Minimal cmap (format 4, single empty terminator segment)
	var cmapBuf bytes.Buffer
	binary.Write(&cmapBuf, binary.BigEndian, uint16(0)) // version
	binary.Write(&cmapBuf, binary.BigEndian, uint16(1)) // numTables
	binary.Write(&cmapBuf, binary.BigEndian, uint16(3)) // platformID
	binary.Write(&cmapBuf, binary.BigEndian, uint16(1)) // encodingID
	binary.Write(&cmapBuf, binary.BigEndian, uint32(12))
	// subtable format 4
	binary.Write(&cmapBuf, binary.BigEndian, uint16(4))  // format
	binary.Write(&cmapBuf, binary.BigEndian, uint16(32)) // length
	binary.Write(&cmapBuf, binary.BigEndian, uint16(0))  // language
	binary.Write(&cmapBuf, binary.BigEndian, uint16(2))  // segCountX2 (1 segment)
	binary.Write(&cmapBuf, binary.BigEndian, uint16(2))  // searchRange
	binary.Write(&cmapBuf, binary.BigEndian, uint16(0))  // entrySelector
	binary.Write(&cmapBuf, binary.BigEndian, uint16(0))  // rangeShift
	binary.Write(&cmapBuf, binary.BigEndian, uint16(0xFFFF))
	binary.Write(&cmapBuf, binary.BigEndian, uint16(0))
	binary.Write(&cmapBuf, binary.BigEndian, uint16(0xFFFF))
	binary.Write(&cmapBuf, binary.BigEndian, uint16(1))
	binary.Write(&cmapBuf, binary.BigEndian, uint16(0))

	// Minimal head (54 bytes)
	head := make([]byte, 54)
	binary.BigEndian.PutUint32(head[0:], 0x00010000) // majorVersion.minorVersion
	binary.BigEndian.PutUint32(head[12:], 0x5F0F3CF5)
	binary.BigEndian.PutUint16(head[18:], 1000) // unitsPerEm
	binary.BigEndian.PutUint16(head[50:], 0)    // indexToLocFormat (short)

	// Minimal hhea (36 bytes)
	hhea := make([]byte, 36)
	binary.BigEndian.PutUint32(hhea[0:], 0x00010000)
	binary.BigEndian.PutUint16(hhea[34:], 1) // numberOfHMetrics

	// Minimal hmtx (4 bytes for 1 glyph)
	hmtx := make([]byte, 4)

	// Minimal maxp (version 1.0, 32 bytes)
	maxp := make([]byte, 32)
	binary.BigEndian.PutUint32(maxp[0:], 0x00010000)
	binary.BigEndian.PutUint16(maxp[4:], 1) // numGlyphs

	// Minimal loca (short format, numGlyphs+1 = 2 uint16 entries)
	loca := make([]byte, 4)

	// Minimal glyf (empty)
	glyf := make([]byte, 4)

	// Minimal post (version 3.0, 32 bytes)
	post := make([]byte, 32)
	binary.BigEndian.PutUint32(post[0:], 0x00030000)

	// Tables sorted strictly by tag.
	tables := []struct {
		tag  string
		data []byte
	}{
		{"cmap", cmapBuf.Bytes()},
		{"glyf", glyf},
		{"head", head},
		{"hhea", hhea},
		{"hmtx", hmtx},
		{"loca", loca},
		{"maxp", maxp},
		{"name", nameBuf.Bytes()},
		{"post", post},
	}

	checksum := func(b []byte) uint32 {
		var sum uint32
		for i := 0; i < len(b); i += 4 {
			var chunk [4]byte
			copy(chunk[:], b[i:])
			sum += binary.BigEndian.Uint32(chunk[:])
		}
		return sum
	}

	var out bytes.Buffer
	numTables := uint16(len(tables))
	binary.Write(&out, binary.BigEndian, uint32(0x00010000)) // sfntVersion
	binary.Write(&out, binary.BigEndian, numTables)
	binary.Write(&out, binary.BigEndian, uint16(128))
	binary.Write(&out, binary.BigEndian, uint16(3))
	binary.Write(&out, binary.BigEndian, uint16(numTables*16-128))

	offset := uint32(12 + 16*len(tables))
	for _, tbl := range tables {
		out.WriteString(tbl.tag)
		binary.Write(&out, binary.BigEndian, checksum(tbl.data))
		binary.Write(&out, binary.BigEndian, offset)
		binary.Write(&out, binary.BigEndian, uint32(len(tbl.data)))
		padded := (len(tbl.data) + 3) &^ 3
		offset += uint32(padded)
	}
	for _, tbl := range tables {
		out.Write(tbl.data)
		for pad := (4 - len(tbl.data)%4) % 4; pad > 0; pad-- {
			out.WriteByte(0)
		}
	}

	data := out.Bytes()
	if _, err := sfnt.Parse(data); err != nil {
		t.Fatalf("generated minimal TTF failed sfnt.Parse: %v", err)
	}
	return data
}

func TestParseASSRequiredFonts(t *testing.T) {
	dir := t.TempDir()
	ass := filepath.Join(dir, "sample.ass")
	content := `[V4+ Styles]
Format: Name, Fontname, Fontsize
Style: Default,方正准圆_GBK,44
Style: Sign,@思源黑体 CN Medium,32

[Events]
Dialogue: 0,0:00:01.00,0:00:04.00,Default,,0,0,0,,{\fnHelvetica Neue}Hello
`
	if err := os.WriteFile(ass, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	got := ParseASSRequiredFonts(ass)
	want := map[string]bool{
		"方正准圆_GBK":       false,
		"思源黑体 CN Medium": false,
		"Helvetica Neue": false,
	}
	for _, g := range got {
		if _, ok := want[g]; ok {
			want[g] = true
		}
	}
	for k, seen := range want {
		if !seen {
			t.Fatalf("expected font %q in parsed ASS fonts, got %v", k, got)
		}
	}
}

func TestStageEmptyLibrary(t *testing.T) {
	idx := NewIndexer(t.TempDir())
	stageDir, matches := idx.StageForVideo(filepath.Join(t.TempDir(), "nonexistent.mkv"))
	if stageDir != "" {
		t.Fatalf("expected empty stageDir when no fonts indexed, got %q", stageDir)
	}
	if len(matches) != 0 {
		t.Fatalf("expected 0 matches, got %d", len(matches))
	}
}

func TestCanonicalFamilyAndAliases(t *testing.T) {
	fontDir := t.TempDir()
	stageDir := t.TempDir()
	lxgw := buildMinimalTTF(t, map[sfnt.NameID]string{
		sfnt.NameIDFamily:     "LXGW ZhenKai GB",
		sfnt.NameIDFull:       "LXGW ZhenKai GB",
		sfnt.NameIDPostScript: "LXGWZhenKaiGB",
	})
	if err := os.WriteFile(filepath.Join(fontDir, "LXGWZhenKaiGB-Regular.ttf"), lxgw, 0o644); err != nil {
		t.Fatal(err)
	}

	idx := NewIndexer(stageDir)
	cnt, fams, err := idx.ScanFolder("ff-1", fontDir)
	if err != nil {
		t.Fatal(err)
	}
	if cnt != 1 {
		t.Fatalf("expected 1 font file, got %d", cnt)
	}
	if !slices.Equal(fams, []string{"LXGW ZhenKai GB"}) {
		t.Fatalf("expected canonical families [LXGW ZhenKai GB], got %v", fams)
	}
	if got, ok := idx.FolderFamilies("ff-1"); !ok || !slices.Equal(got, []string{"LXGW ZhenKai GB"}) {
		t.Fatalf("FolderFamilies mismatch: ok=%v got=%v", ok, got)
	}
	for _, alias := range []string{"LXGWZhenKaiGB", "lxgwzhenkaigb", " LXGW ZhenKai GB "} {
		if got := idx.ResolveFamily(alias); got != "LXGW ZhenKai GB" {
			t.Fatalf("ResolveFamily(%q) = %q, want %q", alias, got, "LXGW ZhenKai GB")
		}
	}
	if got := idx.ResolveFamily("Microsoft YaHei"); got != "Microsoft YaHei" {
		t.Fatalf("ResolveFamily(unknown) = %q, want %q", got, "Microsoft YaHei")
	}

	// ASS lookup by PostScript name still matches and stages.
	videoDir := t.TempDir()
	assPath := filepath.Join(videoDir, "clip.ass")
	if err := os.WriteFile(assPath, []byte("[V4+ Styles]\nStyle: Default,LXGWZhenKaiGB,40\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	staged, matches := idx.StageForVideo(filepath.Join(videoDir, "clip.mkv"))
	if staged == "" || len(matches) != 1 || !matches[0].Matched {
		t.Fatalf("expected ASS PostScript alias to match and stage, got dir=%q matches=%+v", staged, matches)
	}
	if _, err := os.Stat(filepath.Join(staged, "LXGWZhenKaiGB-Regular.ttf")); err != nil {
		t.Fatalf("expected staged font file: %v", err)
	}

	// EnsureFontStaged reports added=true on first stage and false when already present.
	_ = os.RemoveAll(staged)
	dir, added := idx.EnsureFontStaged("LXGWZhenKaiGB")
	if dir == "" || !added {
		t.Fatalf("expected EnsureFontStaged first call added=true, got dir=%q added=%v", dir, added)
	}
	if _, added2 := idx.EnsureFontStaged("LXGW ZhenKai GB"); added2 {
		t.Fatalf("expected EnsureFontStaged second call added=false")
	}
}

func TestTypographicFamilyPrecedence(t *testing.T) {
	fontDir := t.TempDir()
	idx := NewIndexer(t.TempDir())
	data := buildMinimalTTF(t, map[sfnt.NameID]string{
		sfnt.NameIDTypographicFamily: "Source Han Sans SC",
		sfnt.NameIDFamily:            "Source Han Sans SC Medium",
		sfnt.NameIDFull:              "Source Han Sans SC Medium",
		sfnt.NameIDPostScript:        "SourceHanSansSC-Medium",
	})
	if err := os.WriteFile(filepath.Join(fontDir, "SourceHanSansSC-Medium.otf"), data, 0o644); err != nil {
		t.Fatal(err)
	}

	_, fams, err := idx.ScanFolder("ff-typo", fontDir)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(fams, []string{"Source Han Sans SC"}) {
		t.Fatalf("expected [Source Han Sans SC], got %v", fams)
	}
	for _, alias := range []string{"SourceHanSansSC-Medium", "Source Han Sans SC Medium"} {
		if got := idx.ResolveFamily(alias); got != "Source Han Sans SC" {
			t.Fatalf("ResolveFamily(%q) = %q, want %q", alias, got, "Source Han Sans SC")
		}
	}
}

func TestStageExtraFontsOverLimit(t *testing.T) {
	fontDir := t.TempDir()
	stageDir := t.TempDir()
	// Create 301 minimal font files so total > 300 skips bulk flattening.
	for i := 0; i < 301; i++ {
		fam := "DummyFont" + string(rune('A'+i%26)) + string(rune('a'+i/26))
		name := fam + ".ttf"
		if i == 300 {
			fam = "Target Custom Font"
			name = "target-custom.ttf"
		}
		data := buildMinimalTTF(t, map[sfnt.NameID]string{
			sfnt.NameIDFamily:     fam,
			sfnt.NameIDPostScript: fam + "-PS",
		})
		if err := os.WriteFile(filepath.Join(fontDir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	idx := NewIndexer(stageDir)
	if _, _, err := idx.ScanFolder("ff-big", fontDir); err != nil {
		t.Fatal(err)
	}
	staged, _ := idx.StageForVideo(filepath.Join(t.TempDir(), "movie.mkv"), "Target Custom Font")
	if staged == "" {
		t.Fatal("expected staged dir for extraFonts even when library > 300")
	}
	if _, err := os.Stat(filepath.Join(staged, "target-custom.ttf")); err != nil {
		t.Fatalf("expected target font staged: %v", err)
	}
	entries, err := os.ReadDir(staged)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected only 1 staged font file when library > 300, got %d", len(entries))
	}
}
