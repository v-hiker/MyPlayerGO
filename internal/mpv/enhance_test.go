package mpv

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAnime4KChainsUseInstalledFiles(t *testing.T) {
	files := Anime4KFiles()
	if len(files) != 14 {
		t.Fatalf("Anime4KFiles = %d files: %v", len(files), files)
	}
	for _, hq := range []bool{false, true} {
		for _, m := range []string{"a", "b", "c", "aa", "bb", "ca"} {
			chain := anime4kChain(m, hq)
			if len(chain) < 5 {
				t.Fatalf("mode %s hq=%v: short chain %v", m, hq, chain)
			}
			for _, f := range chain {
				if !slices.Contains(files, f) {
					t.Errorf("mode %s hq=%v: %s not in Anime4KFiles", m, hq, f)
				}
			}
		}
	}
	if anime4kChain("", false) != nil || anime4kChain("x", true) != nil {
		t.Fatal("off / unknown mode should have no shaders")
	}
}

func TestAnime4KPathsNeedInstall(t *testing.T) {
	root := t.TempDir()
	c := &Controller{portableRoot: root}
	// Without a store the data folder is the portable one.
	data := filepath.Join(root, "data")
	e := Enhance{Anime4K: "a"}
	if Anime4KInstalled(data) || c.anime4kPaths(e) != nil {
		t.Fatal("nothing downloaded: no Anime4K")
	}
	dir := Anime4KDir(data)
	if want := filepath.Join(root, "data", "extensions", "anime4k"); dir != want {
		t.Fatalf("dir %s", dir)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range anime4kChain("a", false) {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("//!HOOK MAIN"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Mode A's files are there, the full set isn't yet.
	if Anime4KInstalled(data) {
		t.Fatal("partial set should not count as installed")
	}
	p := c.anime4kPaths(e)
	if len(p) != 6 || p[0] != filepath.Join(dir, "Anime4K_Clamp_Highlights.glsl") {
		t.Fatalf("paths %v", p)
	}
	if c.anime4kPaths(Enhance{Anime4K: "a", Anime4KHQ: true}) != nil {
		t.Fatal("HQ files missing: no chain")
	}
	for _, f := range Anime4KFiles() {
		_ = os.WriteFile(filepath.Join(dir, f), []byte("//!HOOK MAIN"), 0o644)
	}
	if !Anime4KInstalled(data) || !c.Anime4KReady() {
		t.Fatal("full set should be installed")
	}
}

func TestAnime4KChainMatchesOfficialPresets(t *testing.T) {
	// GLSL_Windows_High-end input.conf, CTRL+4 (Mode A+A HQ).
	want := "Clamp_Highlights Restore_CNN_VL Upscale_CNN_x2_VL Restore_CNN_M AutoDownscalePre_x2 AutoDownscalePre_x4 Upscale_CNN_x2_M"
	var got []string
	for _, f := range anime4kChain("aa", true) {
		got = append(got, strings.TrimSuffix(strings.TrimPrefix(f, "Anime4K_"), ".glsl"))
	}
	if strings.Join(got, " ") != want {
		t.Fatalf("A+A HQ = %v", got)
	}
	// GLSL_Windows_Low-end input.conf, CTRL+6 (Mode C+A Fast).
	want = "Clamp_Highlights Upscale_Denoise_CNN_x2_M AutoDownscalePre_x2 AutoDownscalePre_x4 Restore_CNN_S Upscale_CNN_x2_S"
	got = nil
	for _, f := range anime4kChain("ca", false) {
		got = append(got, strings.TrimSuffix(strings.TrimPrefix(f, "Anime4K_"), ".glsl"))
	}
	if strings.Join(got, " ") != want {
		t.Fatalf("C+A fast = %v", got)
	}
}

func TestWithAnime4K(t *testing.T) {
	root := t.TempDir()
	base := []string{
		filepath.Join(root, "runtime", "shaders", "tone-adjust.glsl"),
		filepath.Join(root, "runtime", "shaders", "island-blur.glsl"),
	}
	a := []string{
		filepath.Join(root, "runtime", "shaders", "anime4k", "Anime4K_Clamp_Highlights.glsl"),
		filepath.Join(root, "runtime", "shaders", "anime4k", "Anime4K_Upscale_CNN_x2_S.glsl"),
	}
	dir := filepath.Dir(a[0])
	// A plugin's file of such a name is not Anime4K's.
	base = append(base, filepath.Join(root, "plugins", "x.y", "Anime4K_Clamp_Highlights.glsl"))
	out, same := withAnime4K(dir, base, a)
	if same || len(out) != 5 || out[0] != a[0] || out[3] != base[1] {
		t.Fatalf("add: %v %v", out, same)
	}
	if _, same := withAnime4K(dir, out, a); !same {
		t.Fatal("already there should be same")
	}
	// Elsewhere in the list but in order still counts as there.
	moved := []string{base[0], a[0], a[1], base[1]}
	if _, same := withAnime4K(dir, moved, a); !same {
		t.Fatal("moved but ordered should be same")
	}
	off, same := withAnime4K(dir, out, nil)
	if same || len(off) != 3 || off[0] != base[0] {
		t.Fatalf("remove: %v %v", off, same)
	}
}

func TestEnhanceProps(t *testing.T) {
	e := Enhance{SdrToHdr: true, SdrToHdrPeak: 600, HdrCurve: "bt.2446a", HdrContrast: 0.6, HdrHighlights: "keep", HdrSaturation: 10}.Normalized()
	// SDR film, HDR output: inverse tone mapping with a curve that can.
	p := enhanceProps(e, false, true)
	if p["inverse-tone-mapping"] != true || p["tone-mapping"] != "spline" || p["target-peak"] != 600 || len(p) != 3 {
		t.Fatalf("sdr→hdr: %v", p)
	}
	// HDR film, SDR output: the HDR→SDR adjustments only.
	p = enhanceProps(e, true, false)
	if p["tone-mapping"] != "bt.2446a" || p["hdr-contrast-recovery"] != 0.6 || p["hdr-film-strength"] != 0.0 || p["saturation"] != 10 || p["inverse-tone-mapping"] != nil {
		t.Fatalf("hdr→sdr: %v", p)
	}
	// HDR on HDR and SDR on SDR: nothing.
	if len(enhanceProps(e, true, true)) != 0 || len(enhanceProps(e, false, false)) != 0 {
		t.Fatal("pass-through cases should want nothing")
	}
	// Peak 0 follows the display: target-peak is left alone.
	if _, ok := enhanceProps(Enhance{SdrToHdr: true}, false, true)["target-peak"]; ok {
		t.Fatal("display peak should not set target-peak")
	}
}

func TestNormalized(t *testing.T) {
	e := Enhance{Anime4K: "zz", Anime4KHQ: true, SdrToHdrPeak: 50, HdrCurve: "hable", HdrContrast: 9, HdrHighlights: "x", HdrSaturation: 99, NvidiaVSR: true, IntelVSR: true}.Normalized()
	if e.Anime4K != "" || e.Anime4KHQ || e.SdrToHdrPeak != 0 || e.HdrCurve != "" || e.HdrContrast != 1.5 || e.HdrHighlights != "" || e.HdrSaturation != 30 || e.IntelVSR {
		t.Fatalf("%+v", e)
	}
	if (Enhance{SdrToHdr: true, SdrToHdrPeak: 50}).Normalized().SdrToHdrPeak != 300 {
		t.Fatal("peak should clamp to 300")
	}
	if !(Enhance{}).Normalized().isDefault() {
		t.Fatal("zero should stay default")
	}
}

func TestVsrScaleAndFilter(t *testing.T) {
	cases := []struct{ v, s, want float64 }{
		{0, 1080, 0}, {1080, 0, 0}, {1080, 1080, 1}, {1080, 1150, 1}, {720, 1080, 1.5}, {1080, 1440, 1.5}, {1080, 2160, 2}, {480, 2160, 4}, {360, 2160, 4},
	}
	for _, c := range cases {
		if got := vsrScale(c.v, c.s); got != c.want {
			t.Errorf("vsrScale(%v,%v)=%v want %v", c.v, c.s, got, c.want)
		}
	}
	if f := vppFilter(Enhance{NvidiaVSR: true}, 2, false); f != "@mpgvpp:d3d11vpp=scaling-mode=nvidia:scale=2.00" {
		t.Fatal(f)
	}
	if f := vppFilter(Enhance{IntelVSR: true}, 1.5, true); f != "@mpgvpp:d3d11vpp=scaling-mode=intel:scale=1.50" {
		t.Fatal(f)
	}
	if f := vppFilter(Enhance{NvidiaVSR: true, NvidiaHDR: true}, 1, true); f != "@mpgvpp:d3d11vpp=nvidia-true-hdr=yes" {
		t.Fatal(f)
	}
	if f := vppFilter(Enhance{NvidiaHDR: true}, 2, false); f != "" {
		t.Fatal("RTX HDR without an SDR film on HDR output:", f)
	}
	if f := vppFilter(Enhance{NvidiaVSR: true}, 1, false); f != "" {
		t.Fatal("no enlargement should need no filter:", f)
	}
}

func TestInterp(t *testing.T) {
	for _, c := range []struct {
		want string
		dovi bool
		fps  float64
		got  string
	}{{"", false, 24, ""}, {"motion", true, 60, "motion"}, {"amd", false, 23.976, "amd"}, {"amd", true, 23.976, ""}, {"amd", false, 59.94, ""}} {
		if g := interpMode(Enhance{Interp: c.want}, c.dovi, c.fps, 0, 0, 0, 0); g != c.got {
			t.Errorf("%+v: %q", c, g)
		}
	}
	if (Enhance{Interp: "x"}).Normalized().Interp != "" {
		t.Error("an unknown mode was kept")
	}

	ctl := &Controller{}
	r := &enhRun{}
	var sent []string
	refuse := false
	call := func(a ...any) error {
		sent = append(sent, fmt.Sprint(a...))
		if refuse {
			return errors.New("no")
		}
		return nil
	}
	step := func(in string, pass bool) string {
		sent = nil
		if interpChanges(r, in, pass) {
			ok, nextCopy := ctl.applyInterp(call, r.interp, in, 0, pass, r.copyHwdec, false, func() float64 { return 239.76 })
			r.copyHwdec = nextCopy
			if ok {
				r.interp, r.passed = in, pass
			} else {
				r.interp, r.interpBad = "", in
			}
		}
		return strings.Join(sent, "; ")
	}
	has := func(s string, parts ...string) {
		t.Helper()
		for _, p := range parts {
			if !strings.Contains(s, p) {
				t.Errorf("%q lacks %q", s, p)
			}
		}
	}
	has(step("motion", false), "display-resample", "motion")
	if s := step("motion", false); s != "" {
		t.Errorf("sent again: %s", s)
	}
	has(step("motion", true), "display-vdrop")
	has(step("amd", true), "interpolation", "amf_frc")
	has(step("", true), "remove")
	refuse = true
	has(step("amd", false), "amf_frc")
	if s := step("amd", false); s != "" {
		t.Errorf("a refused mode was tried again: %s", s)
	}
	refuse = false
	has(step("motion", false), "motion")
	has(step("", false), "interpolation", "audio")

	// Not a frame for every refresh of a fast display.
	has(step("motion:4@240", false), "interpolationmotion", "d3d11-sync-interval4", "display-fps-override59.94")
	if s := step("motion:2@240", false); !strings.Contains(s, "d3d11-sync-interval2") || !strings.Contains(s, "display-fps-override119.88") || strings.Contains(s, "interpolationno") {
		t.Errorf("another rate: %q", s)
	}
	has(step("", false), "d3d11-sync-interval1", "display-fps-override0", "interpolationno")

	// NVIDIA's takes its frames from memory and gives the decoder back.
	has(step("nvidia:2", false), "hwdecd3d11va-copy", "vfpre@mpgnvfg:", "user-data=2")
	if s := step("nvidia:4", false); !strings.Contains(s, "user-data=4") || strings.Contains(s, "hwdec") {
		t.Errorf("another rate: %q", s)
	}
	has(step("", false), "vfremove@mpgnvfg", "hwdecauto")

	// XeSS shows its frames in step with the display; its filter stays when
	// only the pace changes.
	has(step("xess:2/4@240", false), "hwdecd3d11va-copy", "vfpre@mpgnvfg:", "display-resample", "d3d11-sync-interval4", "display-fps-override59.94")
	if s := step("xess:2", false); !strings.Contains(s, "d3d11-sync-interval1") || !strings.Contains(s, "display-resample") || strings.Contains(s, "vf") || strings.Contains(s, "hwdec") {
		t.Errorf("another pace: %q", s)
	}
	has(step("xess:2", true), "display-vdrop")
	if s := step("motion", true); !strings.Contains(s, "vfremove@mpgnvfg") || !strings.Contains(s, "interpolationmotion") || strings.Contains(s, "video-syncaudio") {
		t.Errorf("from XeSS to motion: %q", s)
	}
	has(step("xess:2", false), "interpolationno", "vfpre", "display-resample")
	has(step("nvidia:2", false), "video-syncaudio", "vfpre")
	has(step("xess:2", false), "vfpre", "display-resample")
	has(step("", false), "video-syncaudio", "vfremove@mpgnvfg", "hwdecauto")

	refuse = true
	has(step("nvidia:2", false), "vfpre", "hwdecauto")
}

func TestInterpSpeedKeepHwdecAndResumeDelay(t *testing.T) {
	if workerPausedForSpeed("nvidia:2", 1.5) {
		t.Fatal("1.5x should not pause worker interpolation")
	}
	if !workerPausedForSpeed("nvidia:2", 3.0) {
		t.Fatal("3.0x should pause nvidia worker interpolation")
	}
	if !workerPausedForSpeed("xess:2", 2.0) {
		t.Fatal("2.0x should pause xess worker interpolation")
	}
	if workerPausedForSpeed("motion", 3.0) {
		t.Fatal("motion interpolation should not be gated by workerPausedForSpeed")
	}

	now := time.Now()
	if !shouldDelayWorkerResume(false, "", "nvidia:2", true, now, now.Add(300*time.Millisecond)) {
		t.Fatal("expected resume to be delayed inside debounce window")
	}
	if shouldDelayWorkerResume(false, "", "nvidia:2", true, now.Add(interpResumeDelay), now) {
		t.Fatal("expected resume to proceed after debounce window")
	}
	if shouldDelayWorkerResume(true, "", "nvidia:2", true, now, now.Add(300*time.Millisecond)) {
		t.Fatal("expected force=true to bypass resume delay")
	}

	ctl := &Controller{}
	r := &enhRun{}
	var sent []string
	call := func(a ...any) error {
		sent = append(sent, fmt.Sprint(a...))
		return nil
	}
	step := func(in string, keepCopy bool) string {
		sent = nil
		ok, nextCopy := ctl.applyInterp(call, r.interp, in, 0, false, r.copyHwdec, keepCopy, func() float64 { return 120 })
		r.copyHwdec = nextCopy
		if ok {
			r.interp = in
		}
		return strings.Join(sent, "; ")
	}

	// 1) Enable NVIDIA interpolation: switches to copyHwdec and adds @mpgnvfg.
	s := step("nvidia:2", true)
	if !strings.Contains(s, "hwdecd3d11va-copy") || !strings.Contains(s, "vfpre@mpgnvfg:") || !r.copyHwdec {
		t.Fatalf("enable nvidia: %q copyHwdec=%v", s, r.copyHwdec)
	}
	// 2) Temporary pause at 3x (keepCopy=true): removes @mpgnvfg, keeps copyHwdec!
	s = step("", true)
	if !strings.Contains(s, "vfremove@mpgnvfg") || strings.Contains(s, "hwdec") || !r.copyHwdec {
		t.Fatalf("pause at 3x should keep copyHwdec: %q copyHwdec=%v", s, r.copyHwdec)
	}
	// 3) Resume at 1x (wasCopy=true, keepCopy=true): adds @mpgnvfg without touching hwdec!
	s = step("nvidia:2", true)
	if !strings.Contains(s, "vfpre@mpgnvfg:") || strings.Contains(s, "hwdec") || !r.copyHwdec {
		t.Fatalf("resume at 1x should not touch hwdec: %q copyHwdec=%v", s, r.copyHwdec)
	}
	// 4) Pause at 3x again, then user disables interpolation completely (keepCopy=false): restores hwdec!
	_ = step("", true)
	s = step("", false)
	if !strings.Contains(s, "hwdecauto") || r.copyHwdec {
		t.Fatalf("disabling interp while paused should restore hwdec: %q copyHwdec=%v", s, r.copyHwdec)
	}
	// 5) XeSS behaves the same way.
	s = step("xess:2", true)
	if !strings.Contains(s, "hwdecd3d11va-copy") || !strings.Contains(s, "vfpre@mpgnvfg:") || !r.copyHwdec {
		t.Fatalf("enable xess: %q copyHwdec=%v", s, r.copyHwdec)
	}
	s = step("", true)
	if !strings.Contains(s, "vfremove@mpgnvfg") || strings.Contains(s, "hwdec") || !r.copyHwdec {
		t.Fatalf("pause xess should keep copyHwdec: %q copyHwdec=%v", s, r.copyHwdec)
	}
	s = step("", false)
	if !strings.Contains(s, "hwdecauto") || r.copyHwdec {
		t.Fatalf("disabling xess while paused should restore hwdec: %q copyHwdec=%v", s, r.copyHwdec)
	}
}

func TestMotionMode(t *testing.T) {
	for _, c := range []struct {
		rate int
		fps  float64
		hz   int
		want string
	}{
		{2, 23.976, 60, "motion"}, {2, 23.976, 59, "motion"},
		{2, 23.976, 120, "motion:2@120"}, {2, 24, 143, "motion:3@143"},
		{2, 23.976, 240, "motion:4@240"}, {4, 23.976, 240, "motion:2@240"},
		{4, 23.976, 120, "motion"}, {2, 29.97, 119, "motion:2@119"},
		{2, 59.94, 120, "motion"}, {2, 59.94, 240, "motion:2@240"},
		{0, 23.976, 165, "motion:3@165"}, {2, 0, 240, "motion"}, {2, 24, 0, "motion"},
	} {
		if g := motionMode(c.rate, c.fps, c.hz); g != c.want {
			t.Errorf("%d× of %v on %d Hz: %q, want %q", c.rate, c.fps, c.hz, g, c.want)
		}
	}
}

func TestNvidiaInterpRate(t *testing.T) {
	for _, c := range []struct {
		want, w, h, fps, display int
		dovi                     bool
		rate                     int
	}{
		{2, 1920, 1080, 24, 240, false, 2},
		{4, 1920, 1080, 24, 240, false, 4},
		{4, 1920, 1088, 24, 240, false, 4},
		{4, 1080, 1920, 24, 240, false, 4},
		{4, 2560, 1440, 24, 240, false, 2},
		{4, 3840, 2160, 24, 240, false, 2},
		{2, 7680, 4320, 24, 240, false, 0},
		{4, 1920, 1080, 24, 60, false, 2},
		{2, 1920, 1080, 30, 60, false, 2},
		{2, 1920, 1080, 50, 60, false, 0},
		{2, 1920, 1080, 24, 240, true, 0},
		{2, 1920, 1080, 0, 0, false, 2},
	} {
		if g := nvidiaInterpRate(c.want, c.w, c.h, float64(c.fps), float64(c.display), c.dovi); g != c.rate {
			t.Errorf("%+v: %d", c, g)
		}
	}
	if g := nvidiaInterpRate(4, 1920, 1080, 24000.0/1001, 95, false); g != 2 {
		t.Error("over the display's rate:", g)
	}
}

// One PATH, with what was in it; VapourSynth by its place once an extension
// is there, by name until then.
func TestVapourEnv(t *testing.T) {
	root := t.TempDir()
	check := func(vs, path string) {
		t.Helper()
		was := []string{"Path=C:\\java", "A=1"}
		n := 0
		for _, kv := range mergeEnv(was, vapourEnv(root, was)) {
			k, v, _ := strings.Cut(kv, "=")
			if strings.EqualFold(k, "PATH") {
				if n++; v != path {
					t.Error(kv)
				}
			} else if k == "VSSCRIPT_PATH" && v != vs {
				t.Error(kv)
			}
		}
		if n != 1 {
			t.Error(n, "PATHs")
		}
	}
	nv, xe := filepath.Join(NvidiaInterpDir(root), vapourDir), filepath.Join(XessInterpDir(root), vapourDir)
	check("vsscript.dll", nv+";"+xe+";C:\\java")
	for _, n := range vapourFiles {
		p := filepath.Join(XessInterpDir(root), n)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, []byte("x"), 0o644)
	}
	check(filepath.Join(xe, "vsscript.dll"), "C:\\java;"+xe)
}

// To the display's rate: evenly into it where that can be.
func TestInterpToDisplay(t *testing.T) {
	for _, c := range []struct {
		w, h         int
		fps, display float64
		rate         int
	}{
		{1920, 1080, 24000.0 / 1001, 119.88, 5}, {1920, 1080, 24, 120, 5}, {1920, 1080, 24000.0 / 1001, 120, 5}, {1920, 1080, 24, 119.88, 5},
		{1920, 1080, 30000.0 / 1001, 119.88, 4}, {1920, 1080, 30, 120, 4}, {1920, 1080, 60, 120, 2}, {1920, 1080, 25, 120, 4},
		{1920, 1080, 24, 144, 3}, {1920, 1080, 24, 240, 5}, {1920, 1080, 24, 60, 2}, {1920, 1080, 30, 60, 2}, {1920, 1080, 24, 165, 5},
		{1920, 1080, 50, 60, 0}, {3840, 2160, 24, 120, 2}, {1920, 1080, 0, 120, 2}, {1920, 1080, 120, 240, 2},
	} {
		if g := nvidiaInterpRate(InterpToDisplay, c.w, c.h, c.fps, c.display, false); g != c.rate {
			t.Errorf("%dx%d %.3f on %.2f Hz: %d, want %d", c.w, c.h, c.fps, c.display, g, c.rate)
		}
	}
	for hz, want := range map[int]string{0: "motion", 60: "motion", 119: "motion", 120: "motion", 144: "motion", 199: "motion:2@199", 240: "motion:2@240", 360: "motion:3@360", 480: "motion:4@480"} {
		if g := motionMode(InterpToDisplay, 24, hz); g != want {
			t.Errorf("%d Hz: %s, want %s", hz, g, want)
		}
	}
	e := Enhance{Interp: "nvidia", InterpRate: InterpToDisplay}.Normalized()
	if e.InterpRate != InterpToDisplay || !strings.HasSuffix(workerFilter("C:/d", "nvidia:5", 0), ":user-data=5") {
		t.Error(e.InterpRate, workerFilter("C:/d", "nvidia:5", 0))
	}
}

func TestAnime4KBundleMainHookClamp(t *testing.T) {
	root := t.TempDir()
	c := &Controller{portableRoot: root}
	dir := c.anime4kDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	clampSrc := strings.Join([]string{
		"//!DESC Anime4K-v4.0-De-Ring-Compute-Statistics",
		"//!HOOK MAIN",
		"//!BIND HOOKED",
		"//!SAVE STATSMAX",
		"vec4 hook() { return vec4(1.0); }",
		"",
		"//!DESC Anime4K-v4.0-De-Ring-Clamp",
		"//!HOOK PREKERNEL",
		"//!BIND HOOKED",
		"//!BIND STATSMAX",
		"vec4 hook() {",
		"\tfloat current_luma = 0.5;",
		"\tfloat new_luma = 0.5;",
		"    return HOOKED_tex(HOOKED_pos) - (current_luma - new_luma); ",
		"}",
	}, "\r\n")
	if err := os.WriteFile(filepath.Join(dir, "Anime4K_Clamp_Highlights.glsl"), []byte(clampSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	names := anime4kChain("a", false)
	for i := 1; i < len(names); i++ {
		body := fmt.Sprintf("//!DESC stage-%d\n//!HOOK MAIN\n//!BIND MAIN\n//!SAVE conv2d_tf\nvec4 hook() { return conv2d_tf_texOff(vec2(0)); }\n", i)
		if err := os.WriteFile(filepath.Join(dir, names[i]), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	paths := c.anime4kPaths(Enhance{Anime4K: "a"})
	wantPath := filepath.Join(dir, ".chain-a-fast.glsl")
	if len(paths) != 1 || paths[0] != wantPath {
		t.Fatalf("anime4kPaths = %v, want [%s]", paths, wantPath)
	}
	if !isAnime4KPath(dir, paths[0]) {
		t.Fatalf("bundle path should be recognized as Anime4K path: %s", paths[0])
	}
	base := []string{filepath.Join(root, "runtime", "shaders", "tone-adjust.glsl")}
	merged, same := withAnime4K(dir, base, paths)
	if same || len(merged) != 2 || merged[0] != wantPath {
		t.Fatalf("withAnime4K add: %v %v", merged, same)
	}
	if _, same := withAnime4K(dir, merged, paths); !same {
		t.Fatal("withAnime4K should report same when bundle already present")
	}
	removed, same := withAnime4K(dir, merged, nil)
	if same || len(removed) != 1 || removed[0] != base[0] {
		t.Fatalf("withAnime4K remove: %v %v", removed, same)
	}

	raw, err := os.ReadFile(wantPath)
	if err != nil {
		t.Fatal(err)
	}
	got := string(raw)
	if !strings.HasPrefix(got, anime4kBundleHeader) {
		t.Fatalf("bundle missing header: %q", got[:min(len(got), 60)])
	}
	if strings.Contains(got, "//!HOOK PREKERNEL") {
		t.Fatal("bundle must not contain //!HOOK PREKERNEL")
	}
	if strings.Contains(got, "\r") {
		t.Fatal("bundle should normalize CRLF to LF")
	}
	iStats := strings.Index(got, "//!SAVE STATSMAX")
	iS1 := strings.Index(got, "s1_conv2d_tf")
	iS2 := strings.Index(got, "s2_conv2d_tf")
	iClamp := strings.Index(got, "//!DESC Anime4K-v4.0-De-Ring-Clamp")
	if iStats < 0 || iS1 < 0 || iS2 < 0 || iClamp < 0 || !(iStats < iS1 && iS1 < iS2 && iS2 < iClamp) {
		t.Fatalf("unexpected bundle order: stats=%d s1=%d s2=%d clamp=%d", iStats, iS1, iS2, iClamp)
	}
	if !strings.Contains(got[iClamp:], "//!HOOK MAIN") {
		t.Fatal("clamping pass should hook MAIN")
	}
	if !strings.Contains(got, "max(col.rgb - (current_luma - new_luma), vec3(0.0))") || !strings.Contains(got, ", col.a)") {
		t.Fatal("clamping pass should clamp rgb >= 0 and preserve alpha")
	}
	if anime4kConv2dRe.MatchString(got) {
		t.Fatal("unexpected unprefixed conv2d_ reference")
	}

	// Modify a source shader with a newer mtime and verify bundle regenerates.
	updatedPath := filepath.Join(dir, names[1])
	updated := "//!DESC updated-stage-1\n//!HOOK MAIN\n//!BIND MAIN\n//!SAVE conv2d_tf\nvec4 hook() { return conv2d_tf_texOff(vec2(0)); }\n"
	if err := os.WriteFile(updatedPath, []byte(updated), 0o644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(updatedPath, future, future); err != nil {
		t.Fatal(err)
	}
	paths2 := c.anime4kPaths(Enhance{Anime4K: "a"})
	if len(paths2) != 1 || paths2[0] != wantPath {
		t.Fatalf("anime4kPaths after update = %v", paths2)
	}
	raw2, err := os.ReadFile(wantPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw2), "updated-stage-1") {
		t.Fatal("bundle was not regenerated after source shader changed")
	}
}

func TestAnime4KAutoSkip4KAndSpeed(t *testing.T) {
	cases := []struct {
		w, h  int
		speed float64
		skip  bool
	}{
		{1920, 1080, 1.0, false},
		{1920, 1080, 1.5, false},
		{1280, 720, 1.0, false},
		{2560, 1440, 1.0, false},
		{0, 360, 1.0, false},
		{3840, 2160, 1.0, true},
		{3840, 2088, 1.0, true},
		{3840, 1600, 1.0, true},
		{4096, 2160, 1.0, true},
		{2160, 3840, 1.0, true},
		{2880, 2160, 1.0, true},
		{1920, 1080, 2.0, true},
		{1920, 1080, 2.5, true},
		{1280, 720, 3.0, true},
	}
	for _, tc := range cases {
		if got := anime4kSkipped(tc.w, tc.h, tc.speed); got != tc.skip {
			t.Errorf("anime4kSkipped(%d, %d, %.1f) = %v, want %v", tc.w, tc.h, tc.speed, got, tc.skip)
		}
	}

	root := t.TempDir()
	c := &Controller{portableRoot: root}
	dir := c.anime4kDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range Anime4KFiles() {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("//!HOOK MAIN\nvec4 hook() { return vec4(1.0); }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e := Enhance{Anime4K: "a"}
	if len(c.anime4kPathsFor(e, 1920, 1080, 1.0)) == 0 {
		t.Fatal("expected Anime4K active on 1080p @ 1.0x")
	}
	if got := c.anime4kPathsFor(e, 3840, 2088, 1.0); got != nil {
		t.Fatalf("expected Anime4K skipped on native 4K, got %v", got)
	}
	if got := c.anime4kPathsFor(e, 1920, 1080, 3.0); got != nil {
		t.Fatalf("expected Anime4K skipped at 3.0x speed, got %v", got)
	}
	if len(c.anime4kPathsFor(e, 1920, 1080, 1.0)) == 0 {
		t.Fatal("expected Anime4K restored on 1080p @ 1.0x")
	}
	c.snap.VideoWidth, c.snap.VideoHeight, c.snap.Speed = 3840, 2088, 1.0
	if got := c.anime4kPaths(e); got != nil {
		t.Fatalf("expected anime4kPaths to respect controller snap 4K, got %v", got)
	}
}

func TestEnhancePerfWatch(t *testing.T) {
	var w enhancePerfWatch
	t0 := time.Unix(1000, 0)
	drops := int64(0)
	reads := 0
	read := func() (int64, bool) {
		reads++
		return drops, true
	}
	feats := []string{"interp", "rtxhdr"}

	// First call sets film/sig and clears any stale hint.
	trig, clr := w.step(t0, "a.mkv", feats, true, 60, 120, 60, read)
	if trig || !clr || reads != 0 {
		t.Fatalf("init step: trig=%v clr=%v reads=%d", trig, clr, reads)
	}
	// Starts steady warmup clock at t0+1s.
	if trig, clr := w.step(t0.Add(1*time.Second), "a.mkv", feats, true, 60, 120, 60, read); trig || clr || reads != 0 {
		t.Fatalf("steady start: trig=%v clr=%v reads=%d", trig, clr, reads)
	}
	// Warmup ignores drops (and does not poll mpv).
	drops = 500
	trig, clr = w.step(t0.Add(4*time.Second), "a.mkv", feats, true, 60, 120, 15, read)
	if trig || clr || reads != 0 {
		t.Fatalf("warmup should not trigger or read: trig=%v clr=%v reads=%d", trig, clr, reads)
	}
	// First sample after warmup (t0+5s - t0+1s = 4s) only establishes baseline.
	trig, _ = w.step(t0.Add(5*time.Second), "a.mkv", feats, true, 60, 120, 60, read)
	if trig || reads != 1 {
		t.Fatalf("baseline: trig=%v reads=%d", trig, reads)
	}
	// Brief 2s drop spike followed by recovery must not trigger.
	drops += 30
	if trig, _ := w.step(t0.Add(6*time.Second), "a.mkv", feats, true, 60, 120, 60, read); trig {
		t.Fatal("1st bad window must not trigger")
	}
	drops += 30
	if trig, _ := w.step(t0.Add(7*time.Second), "a.mkv", feats, true, 60, 120, 60, read); trig {
		t.Fatal("2nd bad window must not trigger")
	}
	// Recovery resets streak.
	drops += 2
	if trig, _ := w.step(t0.Add(8*time.Second), "a.mkv", feats, true, 60, 120, 60, read); trig {
		t.Fatal("recovery must not trigger")
	}
	// Non-steady resets streak.
	drops += 30
	_, _ = w.step(t0.Add(9*time.Second), "a.mkv", feats, true, 60, 120, 60, read)
	_, _ = w.step(t0.Add(10*time.Second), "a.mkv", feats, false, 60, 120, 60, read)
	// Needs a fresh warmup after steady resumes.
	drops += 100
	if trig, _ := w.step(t0.Add(11*time.Second), "a.mkv", feats, true, 60, 120, 15, read); trig {
		t.Fatal("re-warmup must not trigger")
	}
	// Baseline after re-warmup.
	if trig, _ := w.step(t0.Add(16*time.Second), "a.mkv", feats, true, 60, 120, 15, read); trig {
		t.Fatal("post-rewarmup baseline must not trigger")
	}
	// 3 consecutive slow-render windows trigger once.
	drops += 3
	if trig, _ := w.step(t0.Add(17*time.Second), "a.mkv", feats, true, 60, 120, 15, read); trig {
		t.Fatal("slow render 1 must not trigger")
	}
	drops += 3
	if trig, _ := w.step(t0.Add(18*time.Second), "a.mkv", feats, true, 60, 120, 15, read); trig {
		t.Fatal("slow render 2 must not trigger")
	}
	drops += 3
	if trig, _ := w.step(t0.Add(19*time.Second), "a.mkv", feats, true, 60, 120, 15, read); !trig {
		t.Fatal("slow render 3 should trigger")
	}
	// Never re-triggers for same (film, sig).
	drops += 100
	if trig, _ := w.step(t0.Add(20*time.Second), "a.mkv", feats, true, 60, 120, 15, read); trig {
		t.Fatal("should not re-trigger for same film/sig")
	}
	// Changing features clears hint and allows re-evaluation.
	trig, clr = w.step(t0.Add(21*time.Second), "a.mkv", []string{"rtxhdr"}, true, 60, 60, 60, read)
	if trig || !clr {
		t.Fatalf("changing features should clear: trig=%v clr=%v", trig, clr)
	}
	// Empty features clears immediately without calling readDrops.
	readsBefore := reads
	trig, clr = w.step(t0.Add(22*time.Second), "a.mkv", nil, true, 60, 60, 60, read)
	if trig || !clr || reads != readsBefore {
		t.Fatalf("empty features: trig=%v clr=%v reads delta=%d", trig, clr, reads-readsBefore)
	}
}
