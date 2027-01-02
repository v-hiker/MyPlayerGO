package service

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

	"github.com/WhiteBr1ck/MyPlayerGO/internal/fonts"
	"github.com/WhiteBr1ck/MyPlayerGO/internal/mpv"
	"github.com/WhiteBr1ck/MyPlayerGO/internal/store"
)

func buildServiceTestTTF(t *testing.T, names map[sfnt.NameID]string) []byte {
	t.Helper()

	encodeUTF16BE := func(s string) []byte {
		u := utf16.Encode([]rune(s))
		b := make([]byte, len(u)*2)
		for i, r := range u {
			binary.BigEndian.PutUint16(b[i*2:], r)
		}
		return b
	}

	ids := make([]sfnt.NameID, 0, len(names))
	for id := range names {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	var nameBuf bytes.Buffer
	var strStorage bytes.Buffer
	binary.Write(&nameBuf, binary.BigEndian, uint16(0))
	binary.Write(&nameBuf, binary.BigEndian, uint16(len(ids)))
	binary.Write(&nameBuf, binary.BigEndian, uint16(6+12*len(ids)))
	for _, id := range ids {
		enc := encodeUTF16BE(names[id])
		binary.Write(&nameBuf, binary.BigEndian, uint16(3))
		binary.Write(&nameBuf, binary.BigEndian, uint16(1))
		binary.Write(&nameBuf, binary.BigEndian, uint16(0x0409))
		binary.Write(&nameBuf, binary.BigEndian, uint16(id))
		binary.Write(&nameBuf, binary.BigEndian, uint16(len(enc)))
		binary.Write(&nameBuf, binary.BigEndian, uint16(strStorage.Len()))
		strStorage.Write(enc)
	}
	nameBuf.Write(strStorage.Bytes())

	var cmapBuf bytes.Buffer
	binary.Write(&cmapBuf, binary.BigEndian, uint16(0))
	binary.Write(&cmapBuf, binary.BigEndian, uint16(1))
	binary.Write(&cmapBuf, binary.BigEndian, uint16(3))
	binary.Write(&cmapBuf, binary.BigEndian, uint16(1))
	binary.Write(&cmapBuf, binary.BigEndian, uint32(12))
	binary.Write(&cmapBuf, binary.BigEndian, uint16(4))
	binary.Write(&cmapBuf, binary.BigEndian, uint16(32))
	binary.Write(&cmapBuf, binary.BigEndian, uint16(0))
	binary.Write(&cmapBuf, binary.BigEndian, uint16(2))
	binary.Write(&cmapBuf, binary.BigEndian, uint16(2))
	binary.Write(&cmapBuf, binary.BigEndian, uint16(0))
	binary.Write(&cmapBuf, binary.BigEndian, uint16(0))
	binary.Write(&cmapBuf, binary.BigEndian, uint16(0xFFFF))
	binary.Write(&cmapBuf, binary.BigEndian, uint16(0))
	binary.Write(&cmapBuf, binary.BigEndian, uint16(0xFFFF))
	binary.Write(&cmapBuf, binary.BigEndian, uint16(1))
	binary.Write(&cmapBuf, binary.BigEndian, uint16(0))

	head := make([]byte, 54)
	binary.BigEndian.PutUint32(head[0:], 0x00010000)
	binary.BigEndian.PutUint32(head[12:], 0x5F0F3CF5)
	binary.BigEndian.PutUint16(head[18:], 1000)

	hhea := make([]byte, 36)
	binary.BigEndian.PutUint32(hhea[0:], 0x00010000)
	binary.BigEndian.PutUint16(hhea[34:], 1)

	hmtx := make([]byte, 4)

	maxp := make([]byte, 32)
	binary.BigEndian.PutUint32(maxp[0:], 0x00010000)
	binary.BigEndian.PutUint16(maxp[4:], 1)

	loca := make([]byte, 4)
	glyf := make([]byte, 4)

	post := make([]byte, 32)
	binary.BigEndian.PutUint32(post[0:], 0x00030000)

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
	binary.Write(&out, binary.BigEndian, uint32(0x00010000))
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
		offset += uint32((len(tbl.data) + 3) &^ 3)
	}
	for _, tbl := range tables {
		out.Write(tbl.data)
		for pad := (4 - len(tbl.data)%4) % 4; pad > 0; pad-- {
			out.WriteByte(0)
		}
	}

	data := out.Bytes()
	if _, err := sfnt.Parse(data); err != nil {
		t.Fatalf("generated test TTF failed sfnt.Parse: %v", err)
	}
	return data
}

func TestSyncFontIndexAndSubtitleFontsMigration(t *testing.T) {
	dir := t.TempDir()
	fontDir := filepath.Join(dir, "fonts")
	if err := os.MkdirAll(fontDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ttf := buildServiceTestTTF(t, map[sfnt.NameID]string{
		sfnt.NameIDFamily:     "LXGW ZhenKai GB",
		sfnt.NameIDFull:       "LXGW ZhenKai GB",
		sfnt.NameIDPostScript: "LXGWZhenKaiGB",
	})
	if err := os.WriteFile(filepath.Join(fontDir, "LXGWZhenKaiGB-Regular.ttf"), ttf, 0o644); err != nil {
		t.Fatal(err)
	}

	st := store.NewManagerAt(dir, dir)
	if err := st.Update(func(s *store.State) {
		s.FontFolders = []store.FontFolder{
			{
				ID:        "ff-1",
				Path:      fontDir,
				Enabled:   true,
				Recursive: true,
				FontCount: 1,
				Status:    "indexed",
				Families:  []string{"LXGW ZhenKai GB", "LXGWZhenKaiGB"},
			},
		}
		s.DefaultSubtitleStyle.FontFamily = "LXGWZhenKaiGB"
	}); err != nil {
		t.Fatal(err)
	}

	fi := fonts.NewIndexer(filepath.Join(dir, "font-stage"))
	api := &AppAPI{
		store: st,
		fonts: fi,
		mpv:   mpv.NewController(dir, st, fi),
	}

	api.SyncFontIndex()

	snap := st.Snapshot()
	if !slices.Equal(snap.FontFolders[0].Families, []string{"LXGW ZhenKai GB"}) {
		t.Fatalf("expected migrated folder families [LXGW ZhenKai GB], got %v", snap.FontFolders[0].Families)
	}
	if snap.DefaultSubtitleStyle.FontFamily != "LXGW ZhenKai GB" {
		t.Fatalf("expected migrated defaultSubtitleStyle.FontFamily = %q, got %q", "LXGW ZhenKai GB", snap.DefaultSubtitleStyle.FontFamily)
	}

	offered := api.SubtitleFonts()
	hasCanonical, hasPS := false, false
	for _, f := range offered {
		if f.Family == "LXGW ZhenKai GB" {
			hasCanonical = true
		}
		if f.Family == "LXGWZhenKaiGB" {
			hasPS = true
		}
	}
	if !hasCanonical || hasPS {
		t.Fatalf("SubtitleFonts mismatch: hasCanonical=%v hasPS=%v list=%+v", hasCanonical, hasPS, offered)
	}

	style := snap.DefaultSubtitleStyle
	style.FontFamily = "LXGWZhenKaiGB"
	if err := api.SaveSubtitleDefaults(style); err != nil {
		t.Fatal(err)
	}
	if got := st.Snapshot().DefaultSubtitleStyle.FontFamily; got != "LXGW ZhenKai GB" {
		t.Fatalf("SaveSubtitleDefaults should normalize alias, got %q", got)
	}
}
