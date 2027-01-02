package mpv

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/WhiteBr1ck/MyPlayerGO/internal/i18n"
	"github.com/WhiteBr1ck/MyPlayerGO/internal/winx"
)

/*
 * 画质增强: Anime4K upscaling (GLSL shaders, a downloaded extension), SDR→HDR expansion
 * and HDR→SDR fine-tuning (libplacebo's own options, no extra shaders),
 * and the GPU vendors' video processors (NVIDIA RTX Video Super
 * Resolution / RTX Video HDR, Intel VSR) through mpv's d3d11vpp filter.
 *
 * The controller owns the shader list (syncShaders), the tone curve
 * (applyTone) and restarts mpv now and then, each of which can undo what
 * this file set. So the enhancement is kept per controller and a light
 * watcher puts it back: when the mpv connection changes (a new process),
 * when syncShaders sends a new list, and when applyTone sends its curve
 * again.
 */

// Enhance is the 画质增强 setup.
type Enhance struct {
	// Anime4K is the mode: "" (off), "a", "b", "c", "aa", "bb", "ca"
	// (Anime4K's own presets Mode A/B/C and A+A/B+B/C+A).
	Anime4K string `json:"anime4k"`
	// Anime4KHQ picks the HQ chains (VL/M networks) instead of the fast ones
	// (M/S networks), for strong GPUs.
	Anime4KHQ bool `json:"anime4kHq"`
	// SdrToHdr expands SDR films on an HDR output (libplacebo's inverse
	// tone mapping); SdrToHdrPeak caps the expanded highlights in nits
	// (0: the display's peak).
	SdrToHdr     bool `json:"sdrToHdr"`
	SdrToHdrPeak int  `json:"sdrToHdrPeak"`
	// HDR films on an SDR output: HdrCurve overrides the tone-mapping curve
	// ("" keeps the picture panel's, "bt.2446a", "spline", "st2094-40");
	// HdrContrast the highlight contrast recovery (0 keeps the panel's);
	// HdrHighlights the film-like highlight response ("" default, "keep"
	// keeps their colour, "film" whitens them); HdrSaturation adds
	// saturation (0..30).
	HdrCurve      string  `json:"hdrCurve"`
	HdrContrast   float64 `json:"hdrContrast"`
	HdrHighlights string  `json:"hdrHighlights"`
	HdrSaturation int     `json:"hdrSaturation"`
	// The GPU's video processor (d3d11vpp): NVIDIA RTX Video Super
	// Resolution, NVIDIA RTX Video HDR (SDR films on an HDR output), Intel
	// Video Super Resolution. The service clears what the GPU can't do.
	NvidiaVSR bool `json:"nvidiaVsr"`
	NvidiaHDR bool `json:"nvidiaHdr"`
	IntelVSR  bool `json:"intelVsr"`
	// Interp makes frames between the film's own: "" (off), "motion"
	// (mpv's motion-compensated interpolation in step with the display, any
	// GPU), "amd" (AMD's driver, twice the film's rate), "nvidia" (NVIDIA
	// Video Frame Generation, RTX 40 and 50; nvidia_vfg.go) or "xess"
	// (Intel's, twice the film's rate, most cards; xess_fg.go).
	Interp string `json:"interp"`
	// InterpRate is how many times the film's rate "nvidia" makes, and the
	// least "motion" does (motionMode): 2, 4 or InterpToDisplay.
	InterpRate int `json:"interpRate,omitempty"`
}

// InterpToDisplay (自动): as many frames as go evenly into the display's rate,
// a 24 fps film on 120 Hz is made 5 times, a 30 fps one 4 times.
const InterpToDisplay = 1

// Normalized drops unknown choices and clamps the numbers.
func (e Enhance) Normalized() Enhance {
	switch e.Anime4K {
	case "a", "b", "c", "aa", "bb", "ca":
	default:
		e.Anime4K = ""
		e.Anime4KHQ = false
	}
	if e.SdrToHdrPeak < 0 {
		e.SdrToHdrPeak = 0
	}
	if e.SdrToHdrPeak > 0 {
		e.SdrToHdrPeak = min(max(e.SdrToHdrPeak, 300), 4000)
	}
	if !e.SdrToHdr {
		e.SdrToHdrPeak = 0
	}
	switch e.HdrCurve {
	case "bt.2446a", "spline", "st2094-40":
	default:
		e.HdrCurve = ""
	}
	if e.HdrContrast <= 0 || math.IsNaN(e.HdrContrast) {
		e.HdrContrast = 0
	} else {
		e.HdrContrast = math.Min(e.HdrContrast, 1.5)
	}
	switch e.HdrHighlights {
	case "keep", "film":
	default:
		e.HdrHighlights = ""
	}
	e.HdrSaturation = min(max(e.HdrSaturation, 0), 30)
	if e.NvidiaVSR {
		e.IntelVSR = false
	}
	if e.Interp != "motion" && e.Interp != "amd" && e.Interp != "nvidia" && e.Interp != "xess" {
		e.Interp = ""
	}
	if e.Interp != "nvidia" && e.Interp != "motion" {
		e.InterpRate = 0
	} else if e.InterpRate != 4 && e.InterpRate != InterpToDisplay {
		e.InterpRate = 2
	}
	return e
}

func (e Enhance) isDefault() bool { return e == Enhance{} }

/* ---------- Anime4K ---------- */

// anime4kChain is the shader files of a mode, in Anime4K's own order (its
// mpv templates: GLSL_Windows_High-end / Low-end input.conf, v4.0.1).
func anime4kChain(mode string, hq bool) []string {
	big, small := "M", "S"
	if hq {
		big, small = "VL", "M"
	}
	f := func(s string) string { return "Anime4K_" + s + ".glsl" }
	clamp := f("Clamp_Highlights")
	down := []string{f("AutoDownscalePre_x2"), f("AutoDownscalePre_x4")}
	up := f("Upscale_CNN_x2_" + small)
	join := func(parts ...any) []string {
		var out []string
		for _, p := range parts {
			switch v := p.(type) {
			case string:
				out = append(out, v)
			case []string:
				out = append(out, v...)
			}
		}
		return out
	}
	switch mode {
	case "a":
		return join(clamp, f("Restore_CNN_"+big), f("Upscale_CNN_x2_"+big), down, up)
	case "b":
		return join(clamp, f("Restore_CNN_Soft_"+big), f("Upscale_CNN_x2_"+big), down, up)
	case "c":
		return join(clamp, f("Upscale_Denoise_CNN_x2_"+big), down, up)
	case "aa":
		return join(clamp, f("Restore_CNN_"+big), f("Upscale_CNN_x2_"+big), f("Restore_CNN_"+small), down, up)
	case "bb":
		return join(clamp, f("Restore_CNN_Soft_"+big), f("Upscale_CNN_x2_"+big), down, f("Restore_CNN_Soft_"+small), up)
	case "ca":
		return join(clamp, f("Upscale_Denoise_CNN_x2_"+big), down, f("Restore_CNN_"+small), up)
	}
	return nil
}

// Anime4KFiles are the shader files every mode's chain draws on, sorted:
// what the Anime4K extension installs.
func Anime4KFiles() []string {
	var out []string
	for _, hq := range []bool{false, true} {
		for _, m := range []string{"a", "b", "c", "aa", "bb", "ca"} {
			for _, f := range anime4kChain(m, hq) {
				if !slices.Contains(out, f) {
					out = append(out, f)
				}
			}
		}
	}
	slices.Sort(out)
	return out
}

// Anime4KDir is where the Anime4K extension keeps its shaders, in the
// data folder (data/extensions/anime4k of a portable folder).
func Anime4KDir(dataDir string) string {
	return filepath.Join(dataDir, "extensions", "anime4k")
}

// Anime4KInstalled says every shader the chains need is in place.
func Anime4KInstalled(dataDir string) bool {
	return filesPresent(Anime4KDir(dataDir), Anime4KFiles())
}

// Anime4KValid says dir holds every shader the chains need.
func Anime4KValid(dir string) bool { return filesPresent(dir, Anime4KFiles()) }

// Anime4K's official release (its zip carries no licence): the source the
// extension is packed from (build/tools/extpack) and downloaded from when the
// extension catalogue can't be read.
const (
	Anime4KUpstreamURL    = "https://github.com/bloc97/Anime4K/releases/download/v4.0.1/Anime4K_v4.0.zip"
	Anime4KUpstreamSHA256 = "139cd282086457c5adc79caf7b75b8b825091d71c9b54958c18745fea62d7ed7"
	Anime4KUpstreamSize   = 776303
)

// Anime4KLicense is Anime4K's licence, written beside the shaders.
const Anime4KLicense = `Anime4K v4.0.1 GLSL shaders
https://github.com/bloc97/Anime4K

MIT License

Copyright (c) 2019 bloc97

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
`

func filesPresent(dir string, names []string) bool {
	for _, n := range names {
		if fi, err := os.Stat(filepath.Join(dir, n)); err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
			return false
		}
	}
	return true
}

func (c *Controller) anime4kDir() string { return Anime4KDir(c.dataDir()) }

// Anime4KReady says the downloaded shaders are in place for mpv.
func (c *Controller) Anime4KReady() bool { return Anime4KInstalled(c.dataDir()) }

func (c *Controller) dataDir() string {
	if c.store != nil && c.store.DataDir != "" {
		return c.store.DataDir
	}
	return filepath.Join(c.portableRoot, "data")
}

// EnhanceShaders are the Anime4K shaders the current setup wants, in
// order (none when it is off). The controller's shader list may put them
// at its start so a list change doesn't drop them for a moment.
func (c *Controller) EnhanceShaders() []string {
	r := c.enhRun()
	r.mu.Lock()
	e := r.want
	r.mu.Unlock()
	return c.anime4kPaths(e)
}

const (
	// Native 4K (including scope 3840x1600 / 3840x2088 and 4:3 2880x2160):
	// Anime4K's unconditional Restore CNN + Clamp passes cost heavy GPU at 4K
	// with negligible benefit, so skip Anime4K automatically on native 4K.
	anime4kSkipMaxDim = 3000
	anime4kSkipMinDim = 1800
)

func anime4kSkipped(videoW, videoH int, speed float64) bool {
	if speed > workerMaxSpeed {
		return true
	}
	if videoW >= anime4kSkipMaxDim || videoH >= anime4kSkipMaxDim {
		return true
	}
	return videoW > 0 && videoH > 0 && min(videoW, videoH) >= anime4kSkipMinDim
}

func (c *Controller) anime4kPaths(e Enhance) []string {
	c.mu.Lock()
	w, h, spd := c.snap.VideoWidth, c.snap.VideoHeight, c.snap.Speed
	c.mu.Unlock()
	return c.anime4kPathsFor(e, w, h, spd)
}

func (c *Controller) anime4kPathsFor(e Enhance, videoW, videoH int, speed float64) []string {
	if c.VrEnabled() || anime4kSkipped(videoW, videoH, speed) {
		return nil
	}
	names := anime4kChain(e.Anime4K, e.Anime4KHQ)
	if len(names) == 0 {
		return nil
	}
	dir := c.anime4kDir()
	// Not downloaded (or removed while playing): no Anime4K.
	if !filesPresent(dir, names) {
		return nil
	}
	if bundled, ok := anime4kBundlePath(dir, e.Anime4K, e.Anime4KHQ, names); ok {
		return []string{bundled}
	}
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = filepath.Join(dir, n)
	}
	return out
}

const anime4kBundleHeader = "// MyPlayerGO Anime4K bundle v1\n"

var (
	anime4kConv2dRe      = regexp.MustCompile(`\bconv2d_`)
	anime4kClampReturnRe = regexp.MustCompile(`return\s+HOOKED_tex\(HOOKED_pos\)\s*-\s*\(current_luma\s*-\s*new_luma\)\s*;`)
	anime4kBundleMu      sync.Mutex
	anime4kBundleCache   = map[string]string{}
)

// splitClampHighlights separates Anime4K_Clamp_Highlights.glsl into its
// MAIN-hooked STATSMAX passes and its final clamping pass, rewriting the
// clamping pass from PREKERNEL to MAIN so it runs in the same RGB color space
// as STATSMAX (before libplacebo's linear-downscaling conversion).
func splitClampHighlights(src string) (stats, clamp string, ok bool) {
	src = strings.ReplaceAll(src, "\r\n", "\n")
	src = strings.ReplaceAll(src, "\r", "\n")
	preIdx := strings.Index(src, "//!HOOK PREKERNEL")
	if preIdx < 0 {
		return "", "", false
	}
	head := src[:preIdx]
	splitIdx := -1
	if idx := strings.LastIndex(head, "\n//!DESC"); idx >= 0 {
		splitIdx = idx + 1
	} else if strings.HasPrefix(head, "//!DESC") {
		splitIdx = 0
	} else if idx := strings.LastIndex(head, "\n//!HOOK"); idx >= 0 {
		splitIdx = idx + 1
	} else {
		return "", "", false
	}
	stats = strings.TrimRight(src[:splitIdx], "\n")
	clamp = strings.Replace(src[splitIdx:], "//!HOOK PREKERNEL", "//!HOOK MAIN", 1)
	clamp = anime4kClampReturnRe.ReplaceAllString(clamp, "vec4 col = HOOKED_tex(HOOKED_pos);\n\treturn vec4(max(col.rgb - (current_luma - new_luma), vec3(0.0)), col.a);")
	if !strings.Contains(stats, "//!SAVE STATSMAX") || !strings.Contains(clamp, "//!BIND STATSMAX") {
		return "", "", false
	}
	return stats, clamp, true
}

// anime4kBundlePath combines an Anime4K shader chain into a single cached
// .glsl file inside dir so STATSMAX remains visible to the final MAIN-hooked
// clamping pass and per-stage conv2d_ temporaries cannot collide.
func anime4kBundlePath(dir, mode string, hq bool, names []string) (string, bool) {
	if len(names) < 2 || names[0] != "Anime4K_Clamp_Highlights.glsl" {
		return "", false
	}
	var sig strings.Builder
	var maxMod time.Time
	for _, n := range names {
		fi, err := os.Stat(filepath.Join(dir, n))
		if err != nil {
			return "", false
		}
		if fi.ModTime().After(maxMod) {
			maxMod = fi.ModTime()
		}
		fmt.Fprintf(&sig, "%s|%d|%d;", n, fi.Size(), fi.ModTime().UnixNano())
	}
	srcSig := sig.String()
	tier := "fast"
	if hq {
		tier = "hq"
	}
	bundlePath := filepath.Join(dir, fmt.Sprintf(".chain-%s-%s.glsl", mode, tier))

	anime4kBundleMu.Lock()
	defer anime4kBundleMu.Unlock()

	if anime4kBundleCache[bundlePath] == srcSig {
		if fi, err := os.Stat(bundlePath); err == nil && fi.Mode().IsRegular() && fi.Size() > 0 {
			return bundlePath, true
		}
	}
	if fi, err := os.Stat(bundlePath); err == nil && fi.Mode().IsRegular() && fi.Size() > 0 && !fi.ModTime().Before(maxMod) {
		if f, err := os.Open(bundlePath); err == nil {
			buf := make([]byte, len(anime4kBundleHeader))
			n, _ := f.Read(buf)
			_ = f.Close()
			if n == len(anime4kBundleHeader) && string(buf) == anime4kBundleHeader {
				anime4kBundleCache[bundlePath] = srcSig
				return bundlePath, true
			}
		}
	}

	clampRaw, err := os.ReadFile(filepath.Join(dir, names[0]))
	if err != nil {
		return "", false
	}
	stats, clamp, ok := splitClampHighlights(string(clampRaw))
	if !ok {
		return "", false
	}

	var b strings.Builder
	b.WriteString(anime4kBundleHeader)
	b.WriteString(stats)
	b.WriteString("\n\n")
	for i := 1; i < len(names); i++ {
		raw, err := os.ReadFile(filepath.Join(dir, names[i]))
		if err != nil {
			return "", false
		}
		src := strings.ReplaceAll(string(raw), "\r\n", "\n")
		src = strings.ReplaceAll(src, "\r", "\n")
		src = anime4kConv2dRe.ReplaceAllString(src, fmt.Sprintf("s%d_conv2d_", i))
		b.WriteString(strings.TrimRight(src, "\n"))
		b.WriteString("\n\n")
	}
	b.WriteString(strings.TrimRight(clamp, "\n"))
	b.WriteString("\n")

	tmpPath := bundlePath + ".tmp"
	if err := os.WriteFile(tmpPath, []byte(b.String()), 0o644); err != nil {
		_ = os.Remove(tmpPath)
		return "", false
	}
	if err := os.Rename(tmpPath, bundlePath); err != nil {
		_ = os.Remove(tmpPath)
		return "", false
	}
	anime4kBundleCache[bundlePath] = srcSig
	return bundlePath, true
}

// isAnime4KPath tells the Anime4K entries of a glsl-shaders list: those in
// the extension's folder dir (a plugin's file may have the same name).
func isAnime4KPath(dir, p string) bool {
	return strings.EqualFold(filepath.Dir(filepath.Clean(p)), filepath.Clean(dir))
}

// withAnime4K is list with its Anime4K entries (those in dir) replaced by
// want (put in front); same says list already holds exactly want, in order.
func withAnime4K(dir string, list, want []string) (out []string, same bool) {
	var have, rest []string
	for _, p := range list {
		if isAnime4KPath(dir, p) {
			have = append(have, p)
		} else {
			rest = append(rest, p)
		}
	}
	same = len(have) == len(want)
	for i := 0; same && i < len(want); i++ {
		same = strings.EqualFold(filepath.Clean(have[i]), filepath.Clean(want[i]))
	}
	out = append(append([]string{}, want...), rest...)
	return out, same
}

/* ---------- SDR→HDR and HDR→SDR ---------- */

// enhanceProps are the mpv properties the setup wants for the film and the
// output: on an HDR output an SDR film is expanded with libplacebo's
// inverse tone mapping (only some curves can run backwards: spline and
// bt.2446a do, the controller's bt.2390 and clip don't, so the curve is
// switched to spline while it plays); on an SDR output an HDR film takes
// the chosen curve, contrast recovery, highlight response and saturation.
// Nothing is wanted in the other cases.
func enhanceProps(e Enhance, hdrFilm, targetHDR bool) map[string]any {
	m := map[string]any{}
	switch {
	case !hdrFilm && targetHDR && e.SdrToHdr:
		m["inverse-tone-mapping"] = true
		m["tone-mapping"] = "spline"
		if e.SdrToHdrPeak > 0 {
			m["target-peak"] = e.SdrToHdrPeak
		}
	case hdrFilm && !targetHDR:
		if e.HdrCurve != "" {
			m["tone-mapping"] = e.HdrCurve
		}
		if e.HdrContrast > 0 {
			m["hdr-contrast-recovery"] = e.HdrContrast
		}
		switch e.HdrHighlights {
		case "keep":
			m["hdr-film-strength"] = 0.0
		case "film":
			m["hdr-film-strength"] = 0.8
		}
		if e.HdrSaturation > 0 {
			m["saturation"] = e.HdrSaturation
		}
	}
	return m
}

// toneOwned are the properties applyTone sets: they are given back by
// running it again, and set again after it runs.
var toneOwned = map[string]bool{"tone-mapping": true, "hdr-contrast-recovery": true}

// enhanceRestore is what a property goes back to when the setup lets go
// of it (the toneOwned ones go back through applyTone instead).
func enhanceRestore(name string, basePeak int) any {
	switch name {
	case "inverse-tone-mapping":
		return false
	case "target-peak":
		if basePeak > 0 {
			return basePeak
		}
		return "auto"
	case "hdr-film-strength":
		return 0.3
	case "saturation":
		return 0
	}
	return nil
}

/* ---------- d3d11vpp ---------- */

// vsrScale is the video processor's scale for super resolution: the
// picture's height on screen over the film's, rounded up to a quarter
// (small window changes then don't rebuild the filter), at most 4. It is 1
// when the film isn't enlarged and 0 while either size is unknown.
func vsrScale(videoH, shownH float64) float64 {
	if videoH <= 0 || shownH <= 0 {
		return 0
	}
	r := shownH / videoH
	if r < 1.1 {
		return 1
	}
	return math.Min(4, math.Ceil(r*4-1e-6)/4)
}

// vppFilter is the labelled d3d11vpp entry for the setup ("" for none).
// RTX Video HDR only turns SDR into HDR, so it is asked for only with an
// SDR film on an HDR output.
func vppFilter(e Enhance, scale float64, sdrOnHDR bool) string {
	var parts []string
	mode := ""
	switch {
	case e.NvidiaVSR:
		mode = "nvidia"
	case e.IntelVSR:
		mode = "intel"
	}
	if mode != "" && scale > 1 {
		parts = append(parts, "scaling-mode="+mode, fmt.Sprintf("scale=%.2f", scale))
	}
	if e.NvidiaHDR && sdrOnHDR {
		parts = append(parts, "nvidia-true-hdr=yes")
	}
	if len(parts) == 0 {
		return ""
	}
	return "@mpgvpp:d3d11vpp=" + strings.Join(parts, ":")
}

/* ---------- 插帧 ---------- */

// interpMode is the interpolation for a film: AMD's drops Dolby Vision's
// metadata, and doubles a rate that is high already for nothing. NVIDIA's
// comes with its rate ("nvidia:2"), XeSS keeps to the same limits and has
// "motion"'s pace behind it ("xess:2/4@240").
func interpMode(e Enhance, dovi bool, fps, displayFps float64, hz, videoW, videoH int) string {
	switch e.Interp {
	case "motion":
		return motionMode(e.InterpRate, fps, hz)
	case "amd":
		if dovi || fps > 45 {
			return ""
		}
		return "amd"
	case "nvidia":
		if r := nvidiaInterpRate(e.InterpRate, videoW, videoH, fps, displayFps, dovi); r > 0 {
			return fmt.Sprintf("nvidia:%d", r)
		}
		return ""
	case "xess":
		if nvidiaInterpRate(2, videoW, videoH, fps, displayFps, dovi) == 0 {
			return ""
		}
		if _, pace, ok := strings.Cut(motionMode(2, fps, hz), ":"); ok {
			return "xess:2/" + pace
		}
		return "xess:2"
	}
	return e.Interp
}

// motionMode is "motion", with every how many refreshes of the display a
// frame is made and the display's rate ("motion:4@240"). A frame for every
// refresh kept the GPU of a fast display busy for nothing: the slowest rate
// that divides the display's and gives rate times the film's is enough.
// Direct3D waits for four refreshes at most.
//
// To the display's rate it is every refresh, or as many as still make 100
// frames a second.
func motionMode(rate int, fps float64, hz int) string {
	if rate == InterpToDisplay {
		if n := min(hz+1, 400) / 100; fps > 0 && n > 1 {
			return fmt.Sprintf("motion:%d@%d", n, hz)
		}
		return "motion"
	}
	if fps > 0 && hz > 0 {
		for n := 4; n > 1; n-- {
			// Windows says 143 for 143.98.
			if float64(hz+1)/float64(n) >= fps*float64(max(rate, 2)) {
				return fmt.Sprintf("motion:%d@%d", n, hz)
			}
		}
	}
	return "motion"
}

// motionEvery is every how many refreshes a mode shows a frame.
func motionEvery(mode string) int {
	n := 1
	mode = strings.TrimPrefix(mode, "xess:2/")
	_, _ = fmt.Sscanf(strings.TrimPrefix(mode, "motion:"), "%d@", &n)
	return n
}

func isMotion(mode string) bool { return strings.HasPrefix(mode, "motion") }

// inStep says a mode follows the display. XeSS does too: no frames are dropped
// that way, and a display with a variable refresh rate keeps a steady one.
func inStep(mode string) bool { return isMotion(mode) || isXess(mode) }

// interpChanges says whether mpv has to be told: off always goes through,
// a mode it refused isn't tried over and over.
func interpChanges(r *enhRun, in string, passthrough bool) bool {
	if in != "" && in == r.interpBad {
		return false
	}
	return in != r.interp || inStep(in) && passthrough != r.passed
}

const (
	// Above this playback speed (e.g. 2x, 2.5x hold, 3x quick speed), worker
	// frame generation is paused temporarily so fast-forward stays responsive
	// even on high-refresh displays.
	workerMaxSpeed = 1.5
	// After slowing back down, wait for the fast-forward audio buffer to drain
	// before re-attaching @mpgnvfg so avsync does not spike.
	interpResumeDelay = 600 * time.Millisecond
)

func workerPausedForSpeed(mode string, speed float64) bool {
	return madeByWorker(mode) && speed > workerMaxSpeed
}

func shouldDelayWorkerResume(force bool, curInterp, nextInterp string, copyHwdec bool, now, resumeAt time.Time) bool {
	return !force && !madeByWorker(curInterp) && madeByWorker(nextInterp) && copyHwdec && !resumeAt.IsZero() && now.Before(resumeAt)
}

// frcFilter is AMD's interpolation, searching at half size: integrated
// GPUs keep up, and the frames it makes hardly differ.
const frcFilter = "@mpgfrc:amf_frc=mv-search=performance"

// applyInterp moves mpv from one interpolation to another. Following the
// display needs mpv's display-synced timing, which nudges the audio's
// speed; bitstreamed audio can't be, so the video gives way then.
// displayHz is the display's exact rate, asked once no override hides it.
// wasCopy says whether mpv is already in copyHwdec mode for worker
// interpolation; keepCopy keeps copyHwdec during temporary pauses (e.g.
// high playback speed) so slowing back down does not rebuild the decoder.
func (c *Controller) applyInterp(call func(...any) error, from, to string, attempt int, passthrough, wasCopy, keepCopy bool, displayHz func() float64) (ok bool, nextCopy bool) {
	fromWorker, toWorker := madeByWorker(from), madeByWorker(to)
	nextCopy = wasCopy
	if motionEvery(from) > 1 {
		_ = call("set_property", "d3d11-sync-interval", 1)
		_ = call("set_property", "display-fps-override", 0)
	}
	if isMotion(from) && !isMotion(to) {
		_ = call("set_property", "interpolation", "no")
	}
	if inStep(from) && !inStep(to) {
		_ = call("set_property", "video-sync", "audio")
	}
	switch {
	case from == "amd":
		_ = call("vf", "remove", "@mpgfrc")
	case isXess(from) && isXess(to):
		// Another display or speed: the filter stays as it is.
	case fromWorker:
		_ = call("vf", "remove", "@mpgnvfg")
		if !toWorker && !keepCopy && nextCopy {
			_ = call("set_property", "hwdec", c.hwdecSetting())
			nextCopy = false
		}
	}
	follow := func() bool {
		sync := "display-resample"
		if passthrough {
			sync = "display-vdrop"
		}
		if call("set_property", "video-sync", sync) != nil {
			return false
		}
		if n := motionEvery(to); n > 1 {
			// mpv has to know the slower rate, or it plays too slowly.
			if hz := displayHz(); hz > 0 && call("set_property", "d3d11-sync-interval", n) == nil {
				_ = call("set_property", "display-fps-override", hz/float64(n))
			}
		}
		return true
	}
	switch {
	case isMotion(to):
		if call("set_property", "interpolation", "motion") != nil || !follow() {
			_ = call("set_property", "interpolation", "no")
			_ = call("set_property", "video-sync", "audio")
			return false, nextCopy
		}
	case to == "amd":
		return call("vf", "add", frcFilter) == nil, nextCopy
	case isXess(from) && isXess(to):
		_ = follow()
	case toWorker:
		if !nextCopy {
			_ = call("set_property", "hwdec", copyHwdec(c.hwdecSetting()))
			nextCopy = true
		}
		// First in the chain: RTX VSR and RTX HDR get its frames, at the
		// film's own size.
		if call("vf", "pre", workerFilter(c.dataDir(), to, attempt)) != nil {
			if !wasCopy || !keepCopy {
				_ = call("set_property", "hwdec", c.hwdecSetting())
				nextCopy = false
			}
			if inStep(from) {
				_ = call("set_property", "video-sync", "audio")
			}
			return false, nextCopy
		}
		if isXess(to) {
			_ = follow()
		}
	case !fromWorker && nextCopy && !keepCopy:
		_ = call("set_property", "hwdec", c.hwdecSetting())
		nextCopy = false
	}
	return true, nextCopy
}

/* ---------- Applying and keeping it applied ---------- */

// enhRun is a controller's enhancement and what of it mpv has now.
type enhRun struct {
	mu   sync.Mutex
	want Enhance
	// cc is the connection the state below belongs to (a new mpv process
	// starts from nothing).
	cc *cmdConn
	// a4k is the Anime4K list sent, shaderSeen the controller's shader
	// list key when it was checked.
	a4k        string
	shaderSeen string
	// sent are the properties set (name → value); toneSeen and hdrSeen the
	// controller's tone key and HDR look when they were last set.
	sent     map[string]string
	toneSeen string
	hdrSeen  string
	// vpp is the filter in place; vppNext a size change waiting a tick.
	vpp     string
	vppNext string
	// interp is the interpolation in place, passed whether it was set for
	// bitstreamed audio; interpBad one mpv refused (not asked again);
	// copyHwdec tracks whether mpv is currently in copyHwdec mode for worker
	// interpolation; interpResumeAt delays re-attaching @mpgnvfg after
	// slowing down from fast-forward.
	interp         string
	passed         bool
	interpBad      string
	copyHwdec      bool
	interpResumeAt time.Time
	resumeTimer    *time.Timer
	// watch follows XeSS in place, off is why it isn't although chosen;
	// attempt counts the choices.
	// xessPixels is the size it was found to have the memory for.
	watch      workerWatch
	xessPixels float64
	off        xessOff
	perf       enhancePerfWatch
	attempt    int
	watching   bool
}

const (
	perfWarmup      = 4 * time.Second
	perfSampleEvery = time.Second
	perfBadStreak   = 3
)

type enhancePerfWatch struct {
	film      string
	sig       string
	steadyAt  time.Time
	sampleAt  time.Time
	lastDrops int64
	badStreak int
	hintedKey string
}

// step evaluates one tick of playback performance while GPU-heavy
// enhancements are active. Returns (trigger, clear):
// - clear: clear any displayed hint (film/features changed or no heavy features)
// - trigger: sustained frame drops detected, emit EnhanceHint once for (film, sig)
func (w *enhancePerfWatch) step(
	now time.Time,
	film string,
	features []string,
	steady bool,
	baseFps, expectedFps, liveFps float64,
	readDrops func() (int64, bool),
) (trigger bool, clear bool) {
	sig := strings.Join(features, ",")
	if len(features) == 0 {
		had := w.sig != "" || w.hintedKey != ""
		*w = enhancePerfWatch{}
		return false, had
	}
	if film != w.film || sig != w.sig {
		w.film, w.sig = film, sig
		w.steadyAt, w.sampleAt = time.Time{}, time.Time{}
		w.lastDrops, w.badStreak = 0, 0
		return false, true
	}
	hintKey := film + "|" + sig
	if w.hintedKey == hintKey {
		return false, false
	}
	if !steady {
		w.steadyAt, w.sampleAt = time.Time{}, time.Time{}
		w.badStreak = 0
		return false, false
	}
	if w.steadyAt.IsZero() {
		w.steadyAt = now
		return false, false
	}
	if now.Sub(w.steadyAt) < perfWarmup {
		return false, false
	}
	if !w.sampleAt.IsZero() && now.Sub(w.sampleAt) < perfSampleEvery {
		return false, false
	}
	drops, ok := readDrops()
	if !ok {
		return false, false
	}
	if w.sampleAt.IsZero() || drops < w.lastDrops {
		w.sampleAt = now
		w.lastDrops = drops
		w.badStreak = 0
		return false, false
	}
	dt := now.Sub(w.sampleAt).Seconds()
	delta := drops - w.lastDrops
	w.sampleAt = now
	w.lastDrops = drops
	if dt <= 0 {
		return false, false
	}
	if expectedFps <= 0 {
		expectedFps = baseFps
	}
	if expectedFps <= 0 {
		expectedFps = 24
	}
	dropRate := float64(delta) / dt
	minDropRate := max(6.0, expectedFps*0.20)
	slowRender := baseFps >= 15 && liveFps > 0 && liveFps < baseFps*0.75 && delta >= 2
	if (delta > 0 && dropRate >= minDropRate) || slowRender {
		w.badStreak++
	} else {
		w.badStreak = 0
	}
	if w.badStreak >= perfBadStreak {
		w.hintedKey = hintKey
		return true, false
	}
	return false, false
}

func activeHeavyEnhance(r *enhRun) []string {
	var out []string
	if r.interp != "" {
		out = append(out, "interp")
	}
	if r.a4k != "" {
		out = append(out, "anime4k")
	}
	if strings.Contains(r.vpp, "scaling-mode=") {
		out = append(out, "vsr")
	}
	if strings.Contains(r.vpp, "nvidia-true-hdr=yes") {
		out = append(out, "rtxhdr")
	}
	return out
}

func expectedInterpFps(interp string, baseFps, displayFps float64) float64 {
	if interp == "" {
		return baseFps
	}
	if strings.HasPrefix(interp, "nvidia:") {
		n := 2
		_, _ = fmt.Sscanf(interp, "nvidia:%d", &n)
		out := baseFps * float64(max(n, 2))
		if displayFps > 0 && out > displayFps {
			return displayFps
		}
		return out
	}
	if isXess(interp) || interp == "amd" {
		out := baseFps * 2
		if displayFps > 0 && out > displayFps {
			return displayFps
		}
		return out
	}
	if strings.HasPrefix(interp, "motion") {
		if displayFps > 0 {
			return displayFps / float64(motionEvery(interp))
		}
		return baseFps * 2
	}
	return baseFps
}

func (c *Controller) setEnhanceHint(h *EnhanceHint) {
	c.mu.Lock()
	cur := c.snap.EnhanceHint
	same := (cur == nil && h == nil) || (cur != nil && h != nil && cur.Seq == h.Seq && slices.Equal(cur.Features, h.Features))
	if !same {
		c.snap.EnhanceHint = h
		c.dirty = true
	}
	c.mu.Unlock()
}

var enhRuns sync.Map // *Controller → *enhRun

func (c *Controller) enhRun() *enhRun {
	v, _ := enhRuns.LoadOrStore(c, &enhRun{sent: map[string]string{}})
	return v.(*enhRun)
}

// interpNow is the interpolation mpv has now ("motion", "motion:4@240", "amd",
// "nvidia:2", "xess:2", "xess:2/4@240", "").
func (c *Controller) interpNow() string {
	v, ok := enhRuns.Load(c)
	if !ok {
		return ""
	}
	r := v.(*enhRun)
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.interp
}

// EnhanceState is the enhancement in use.
func (c *Controller) EnhanceState() Enhance {
	r := c.enhRun()
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.want
}

// ApplyEnhance takes a new 画质增强 setup. It is kept through new files
// and new mpv processes until changed.
func (c *Controller) ApplyEnhance(e Enhance) error {
	e = e.Normalized()
	r := c.enhRun()
	r.mu.Lock()
	if e.Interp != r.want.Interp {
		r.off, r.attempt = xessOff{}, r.attempt+1 // chosen anew: tried again
	}
	if e != r.want {
		r.perf = enhancePerfWatch{}
		c.setEnhanceHint(nil)
	}
	r.want = e
	r.mu.Unlock()
	var err error
	if e.Anime4K != "" && !c.Anime4KReady() {
		err = fmt.Errorf("%s", i18n.T("mpv.err.anime4kMissing"))
	}
	c.syncEnhance(r, true)
	c.watchEnhance(r)
	return err
}

// beforeSpeed coordinates worker interpolation before a playback speed change.
// Raising speed above normal detaches @mpgnvfg immediately while keeping
// copyHwdec active; slowing back down schedules a short resume delay so the
// speed change itself takes effect without waiting for the worker filter.
func (c *Controller) beforeSpeed(speed float64) {
	v, ok := enhRuns.Load(c)
	if !ok {
		return
	}
	r := v.(*enhRun)
	r.mu.Lock()
	if r.cc == nil || (r.want.Interp == "" && r.interp == "" && !r.copyHwdec && r.want.Anime4K == "" && r.a4k == "") {
		r.mu.Unlock()
		return
	}
	if (madeByWorker(r.interp) && speed > 1) || (r.a4k != "" && speed > workerMaxSpeed) {
		if r.resumeTimer != nil {
			r.resumeTimer.Stop()
			r.resumeTimer = nil
		}
		r.interpResumeAt = time.Time{}
		r.mu.Unlock()
		c.syncEnhanceAt(r, false, speed)
		return
	}
	if !madeByWorker(r.interp) && r.copyHwdec && speed <= workerMaxSpeed && r.want.Interp != "" {
		r.interpResumeAt = time.Now().Add(interpResumeDelay)
	}
	r.mu.Unlock()
}

// afterSpeed schedules re-attaching paused worker interpolation once the
// fast-forward audio buffer drains, or refreshes motion pacing and Anime4K.
func (c *Controller) afterSpeed(speed float64) {
	v, ok := enhRuns.Load(c)
	if !ok {
		return
	}
	r := v.(*enhRun)
	r.mu.Lock()
	if r.cc == nil || (r.want.Interp == "" && r.want.Anime4K == "") {
		r.mu.Unlock()
		return
	}
	if !madeByWorker(r.interp) && r.copyHwdec && !r.interpResumeAt.IsZero() && speed <= workerMaxSpeed {
		if r.resumeTimer != nil {
			r.resumeTimer.Stop()
		}
		r.resumeTimer = time.AfterFunc(interpResumeDelay, func() {
			c.syncEnhance(r, false)
		})
		r.mu.Unlock()
		return
	}
	needSync := isMotion(r.interp) || r.want.Interp == "motion" || (r.want.Anime4K != "" && r.a4k == "" && speed <= workerMaxSpeed)
	r.mu.Unlock()
	if needSync {
		go c.syncEnhance(r, false)
	}
}

// syncEnhance brings mpv in line with the setup; it says whether there is
// anything left to watch.
func (c *Controller) syncEnhance(r *enhRun, force bool) bool {
	return c.syncEnhanceAt(r, force, 0)
}

func (c *Controller) syncEnhanceAt(r *enhRun, force bool, speedOverride float64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	c.mu.Lock()
	cc := c.cmdc
	curFilm := c.snap.Path
	shaderKey := c.shaderList
	toneKey := c.toneSent
	hdrKey := fmt.Sprintf("%+v", c.hdr)
	basePeak := c.hdr.TargetPeak
	passthrough := c.passthrough
	transfer := strings.ToLower(c.snap.Transfer)
	dovi := c.snap.DoviProfile > 0
	gamma := c.targetGamma
	videoW := c.snap.VideoWidth
	videoH := float64(c.snap.VideoHeight)
	snapSpeed := c.snap.Speed
	shownH := c.osd.H - c.osd.MT - c.osd.MB
	wid := c.wid
	c.mu.Unlock()

	if cc == nil {
		// No mpv: whatever was set went with it.
		r.cc = nil
		r.perf = enhancePerfWatch{}
		c.setEnhanceHint(nil)
		return !r.want.isDefault()
	}
	if cc != r.cc {
		// A new mpv: it has none of it.
		r.cc = cc
		r.a4k, r.shaderSeen, r.vpp, r.vppNext = "", "", "", ""
		r.interp, r.passed, r.interpBad = "", false, ""
		r.copyHwdec, r.interpResumeAt = false, time.Time{}
		r.perf = enhancePerfWatch{}
		c.setEnhanceHint(nil)
		if r.resumeTimer != nil {
			r.resumeTimer.Stop()
			r.resumeTimer = nil
		}
		r.sent = map[string]string{}
		r.toneSeen, r.hdrSeen = "", ""
		force = true
	}
	if force {
		r.interpResumeAt = time.Time{}
		if r.resumeTimer != nil {
			r.resumeTimer.Stop()
			r.resumeTimer = nil
		}
	}
	call := func(args ...any) error {
		wait := 2 * time.Second
		if args[0] == "vf" {
			// VapourSynth starts Python the first time.
			wait = 10 * time.Second
		}
		_, err := cc.call(wait, args...)
		return err
	}

	speed := 1.0
	if speedOverride > 0 {
		speed = speedOverride
	} else if (r.want.Interp != "" && r.want.Interp != "amd") || r.want.Anime4K != "" {
		if snapSpeed > 0 {
			speed = snapSpeed
		}
		if raw, err := cc.call(time.Second, "get_property", "speed"); err == nil {
			if v := rawFloat(raw); v > 0 {
				speed = v
			}
		}
	}

	// Anime4K: put back whenever the controller sent its own list; auto-skip
	// on native 4K sources and high playback speeds.
	want := c.anime4kPathsFor(r.want, videoW, int(videoH), speed)
	wantKey := strings.Join(want, "|")
	if force || wantKey != r.a4k || shaderKey != r.shaderSeen {
		var cur []string
		c.shMu.Lock()
		if raw, err := cc.call(time.Second, "get_property", "glsl-shaders"); err == nil {
			_ = json.Unmarshal(raw, &cur)
			if list, same := withAnime4K(c.anime4kDir(), cur, want); same || call("set_property", "glsl-shaders", list) == nil {
				r.a4k = wantKey
				r.shaderSeen = shaderKey
			}
		}
		c.shMu.Unlock()
	}

	// The tone properties wait until the film and the output are known.
	if transfer != "" && gamma != "" {
		hdrFilm := strings.Contains(transfer, "pq") || strings.Contains(transfer, "hlg") || dovi
		targetHDR := gamma == "pq" || gamma == "hlg"
		e := r.want
		if e.NvidiaHDR && !dovi && !hdrFilm && targetHDR {
			// RTX Video HDR does the expansion; the two don't stack.
			e.SdrToHdr = false
		}
		props := enhanceProps(e, hdrFilm, targetHDR)
		toneAgain := toneKey != r.toneSeen
		hdrAgain := hdrKey != r.hdrSeen
		retone := false
		for name := range r.sent {
			if _, keep := props[name]; keep {
				continue
			}
			delete(r.sent, name)
			if toneOwned[name] {
				retone = true
			} else {
				_ = call("set_property", name, enhanceRestore(name, basePeak))
			}
		}
		if retone {
			c.mu.Lock()
			c.toneSent = ""
			c.mu.Unlock()
			c.applyTone()
		}
		for name, v := range props {
			s := fmt.Sprint(v)
			again := force || (toneOwned[name] && toneAgain) || (name == "target-peak" && hdrAgain)
			if r.sent[name] == s && !again {
				continue
			}
			if call("set_property", name, v) == nil {
				r.sent[name] = s
			}
		}
		c.mu.Lock()
		r.toneSeen = c.toneSent
		c.mu.Unlock()
		r.hdrSeen = hdrKey

		baseFps, displayFps := 0.0, 0.0
		if r.want.Interp != "" {
			// The film's own rate: the one the player shows doubles too.
			if raw, err := cc.call(time.Second, "get_property", "container-fps"); err == nil {
				baseFps = rawFloat(raw)
			}
		}
		displayHz := func() float64 {
			raw, err := cc.call(time.Second, "get_property", "display-fps")
			if err != nil {
				return 0
			}
			return rawFloat(raw)
		}
		hz := 0
		switch r.want.Interp {
		case "nvidia", "xess":
			// Told a slower rate, mpv says that one.
			displayFps = displayHz() * float64(motionEvery(r.interp))
		}
		switch r.want.Interp {
		case "motion", "xess":
			hz = winx.WindowRefresh(wid)
		}
		effFps := baseFps
		if r.want.Interp != "" && r.want.Interp != "amd" {
			effFps = baseFps * max(1, speed)
		}
		if r.want.Interp != "nvidia" && r.want.Interp != "xess" || (videoW > 0 && videoH > 0) {
			baseIn := interpMode(r.want, dovi, baseFps, displayFps, hz, videoW, int(videoH))
			if madeByWorker(baseIn) && !workerReady(c.dataDir(), baseIn) {
				baseIn = ""
			}
			if isXess(baseIn) && (r.off.why(float64(videoW)*videoH*baseFps) != "" || (r.off.film == curFilm && curFilm != "")) {
				baseIn = ""
			}
			in := interpMode(r.want, dovi, effFps, displayFps, hz, videoW, int(videoH))
			if workerPausedForSpeed(in, speed) {
				in = ""
			}
			if madeByWorker(in) && !workerReady(c.dataDir(), in) {
				in = ""
			}
			why := ""
			if isXess(in) {
				in, why = c.watchXess(r, in, float64(videoW)*videoH, effFps)
				if in == "" && why != "" {
					baseIn = ""
				}
			}
			keepCopy := madeByWorker(baseIn)
			if shouldDelayWorkerResume(force, r.interp, in, r.copyHwdec, time.Now(), r.interpResumeAt) {
				in = ""
			}
			c.setInterpOff(why)
			if force {
				r.interpBad = ""
			}
			if interpChanges(r, in, passthrough) || (r.copyHwdec && !keepCopy && !madeByWorker(in)) {
				ok, nextCopy := c.applyInterp(call, r.interp, in, r.attempt, passthrough, r.copyHwdec, keepCopy, displayHz)
				r.copyHwdec = nextCopy
				if ok {
					r.interp, r.passed = in, passthrough
					r.watch = workerWatch{}
					if madeByWorker(in) {
						r.interpResumeAt = time.Time{}
						if r.resumeTimer != nil {
							r.resumeTimer.Stop()
							r.resumeTimer = nil
						}
					}
				} else {
					r.interp, r.interpBad = "", in
				}
			}
		}

		// The video processor (left out for Dolby Vision, whose metadata it
		// would drop).
		scale := vsrScale(videoH, shownH)
		vsr := r.want.NvidiaVSR || r.want.IntelVSR
		if !(vsr && scale == 0) {
			vf := ""
			if !dovi {
				vf = vppFilter(r.want, scale, !hdrFilm && targetHDR)
			}
			apply := vf != r.vpp
			// A size change waits one tick, so dragging the window doesn't
			// rebuild the filter on every step.
			if apply && !force && vf != "" && r.vpp != "" && vf != r.vppNext {
				r.vppNext = vf
				apply = false
			}
			if apply {
				if r.vpp != "" {
					_ = call("vf", "remove", "@mpgvpp")
				}
				ok := true
				if vf != "" {
					ok = call("vf", "add", vf) == nil
				}
				if ok {
					r.vpp = vf
				} else {
					r.vpp = ""
				}
				r.vppNext = ""
			}
		}

		heavy := activeHeavyEnhance(r)
		c.mu.Lock()
		s := &c.snap
		steady := s.Playing && !s.Seeking && !s.Loading && !s.Buffering && !s.EOF && !s.Audio && !s.Image && !s.Reverse && speed <= workerMaxSpeed
		liveFps := s.FPS
		c.mu.Unlock()
		if len(heavy) > 0 && steady && baseFps <= 0 {
			if raw, err := cc.call(time.Second, "get_property", "container-fps"); err == nil {
				baseFps = rawFloat(raw)
			}
		}
		readDrops := func() (int64, bool) {
			rawFrame, err1 := cc.call(400*time.Millisecond, "get_property", "frame-drop-count")
			rawDec, err2 := cc.call(400*time.Millisecond, "get_property", "decoder-frame-drop-count")
			if err1 != nil && err2 != nil {
				return 0, false
			}
			total := int64(rawFloat(rawFrame)) + int64(rawFloat(rawDec))
			if strings.HasPrefix(r.interp, "motion") {
				if rawDelayed, err3 := cc.call(400*time.Millisecond, "get_property", "vo-delayed-frame-count"); err3 == nil {
					total += int64(rawFloat(rawDelayed))
				}
			}
			return total, true
		}
		trigger, clearHint := r.perf.step(time.Now(), curFilm, heavy, steady, baseFps, expectedInterpFps(r.interp, baseFps, displayFps), liveFps, readDrops)
		if clearHint {
			c.setEnhanceHint(nil)
		}
		if trigger {
			c.setEnhanceHint(&EnhanceHint{Seq: time.Now().UnixMilli(), Features: slices.Clone(heavy)})
		}
	}
	return !r.want.isDefault() || r.a4k != "" || r.vpp != "" || r.interp != "" || r.copyHwdec || len(r.sent) > 0
}

// watchEnhance keeps the setup applied while anything of it is on.
func (c *Controller) watchEnhance(r *enhRun) {
	r.mu.Lock()
	if r.watching {
		r.mu.Unlock()
		return
	}
	r.watching = true
	r.mu.Unlock()
	go func() {
		t := time.NewTicker(500 * time.Millisecond)
		for range t.C {
			if !c.syncEnhance(r, false) {
				break
			}
		}
		t.Stop()
		r.mu.Lock()
		r.watching = false
		again := !r.want.isDefault()
		r.mu.Unlock()
		// Turned on again as it was leaving.
		if again {
			c.watchEnhance(r)
		}
	}()
}
