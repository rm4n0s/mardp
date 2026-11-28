//go:build darwin && mardp_freerdp

package main

// The color proof with a real client (SPEC §15.3): scripts/colors.swift
// covers the Mac's screen with patches of known sRGB colors, mardp
// -headless serves it, and xfreerdp shows it on each of its picture paths;
// the middle of each patch in the client's screenshot is compared with the
// color it was drawn in. The screenshots go to $MARDP_FREERDP_LOGS.

import (
	"bufio"
	"context"
	"fmt"
	"image"
	"image/png"
	"io"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rm4n0s/mardp/internal/config"
)

// colorPatches are the colors of scripts/colors.swift, left to right and
// top to bottom, four across and three down.
var colorPatches = []struct {
	name    string
	r, g, b int
}{
	{"red", 255, 0, 0}, {"green", 0, 255, 0}, {"blue", 0, 0, 255}, {"yellow", 255, 255, 0},
	{"cyan", 0, 255, 255}, {"magenta", 255, 0, 255}, {"orange", 255, 128, 0}, {"purple", 128, 0, 255},
	{"white", 255, 255, 255}, {"grey", 128, 128, 128}, {"black", 0, 0, 0}, {"skin", 230, 180, 150},
}

// colorTolerance is how far a channel of a patch may be from its color.
const colorTolerance = 10

// patchColors returns the mean color of the middle of each patch of the
// picture at path, whose top aspect (width over height) is the session's.
func patchColors(t *testing.T, path string, aspect float64) [][3]int {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }() // read only
	img, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	b := img.Bounds()
	b.Max.Y = b.Min.Y + min(b.Dy(), int(float64(b.Dx())/aspect))
	w, h := b.Dx()/4, b.Dy()/3
	var out [][3]int
	for i := range colorPatches {
		cx, cy := b.Min.X+(i%4)*w+w/2, b.Min.Y+(i/4)*h+h/2
		var sum [3]int
		n := 0
		for y := cy - h/8; y < cy+h/8; y++ {
			for x := cx - w/8; x < cx+w/8; x++ {
				r, g, bl, _ := img.At(x, y).RGBA()
				sum[0], sum[1], sum[2] = sum[0]+int(r>>8), sum[1]+int(g>>8), sum[2]+int(bl>>8)
				n++
			}
		}
		out = append(out, [3]int{sum[0] / n, sum[1] / n, sum[2] / n})
	}
	return out
}

func TestFreeRDPColors(t *testing.T) {
	addr := requireVM(t)
	dir := logDir(t)
	l, err := net.Listen("tcp", net.JoinHostPort(addr, "0"))
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	h := newHome(t, func(s *config.Settings) { s.Address, s.Port, s.Sound = addr, port, config.SoundOff })
	logPath := startApp(t, h.dir, dir)

	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	colors := filepath.Join(t.TempDir(), "colors")
	command(t, ctx, "swiftc", "-O", "-o", colors, filepath.Join(root, "scripts", "colors.swift"))
	paths := []struct{ name, args string }{
		{"default", ""}, // what FreeRDP picks by itself
		{"avc420", "/gfx:AVC420"},
		{"avc444", "/gfx:AVC444"},
		{"bitmaps", "-gfx"},
	}
	cmd := exec.CommandContext(ctx, colors, "patches", fmt.Sprint(len(paths)*40))
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }) // ends it early
	sw, sh := screenSize(t, out)

	for _, p := range paths {
		t.Run(p.name, func(t *testing.T) {
			out, err := vm(ctx, "sh", shotScript(addr, port, p.args))
			shot := filepath.Join(dir, p.name+".png")
			if _, perr := vm(ctx, "pull", guestDir+"/shot.png", shot); perr != nil {
				b, _ := os.ReadFile(logPath)
				t.Fatalf("no screenshot (%v): %v\n%s\nmardp's log:\n%s", perr, err, out, b)
			}
			if _, perr := vm(ctx, "pull", guestDir+"/freerdp.log", filepath.Join(dir, p.name+"-freerdp.log")); perr != nil {
				t.Logf("pulling freerdp.log: %v", perr)
			}
			var bad []string
			for i, c := range patchColors(t, shot, float64(sw)/float64(sh)) {
				want := colorPatches[i]
				d := max(abs(c[0]-want.r), abs(c[1]-want.g), abs(c[2]-want.b))
				t.Logf("%-8s want %3d %3d %3d, got %3d %3d %3d (%d off)", want.name, want.r, want.g, want.b, c[0], c[1], c[2], d)
				if d > colorTolerance {
					bad = append(bad, want.name)
				}
			}
			if len(bad) > 0 {
				t.Errorf("patches off by more than %d: %v; the screenshot is %s", colorTolerance, bad, shot)
			}
		})
	}
	b, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	for l := range strings.Lines(string(b)) {
		if strings.Contains(l, "path=") || strings.Contains(l, "H.264 encoder") || strings.Contains(l, "codec") {
			t.Logf("mardp: %s", strings.TrimSpace(l))
		}
	}
}

// screenSize reads "screen WxH scale S" from scripts/colors.swift, which
// prints it once its window is up.
func screenSize(t *testing.T, out io.Reader) (int, int) {
	t.Helper()
	line, err := bufio.NewReader(out).ReadString('\n')
	var w, h int
	var scale float64
	if _, serr := fmt.Sscanf(line, "screen %dx%d scale %g", &w, &h, &scale); serr != nil || w <= 0 || h <= 0 {
		t.Fatalf("colors printed %q: %v %v", line, err, serr)
	}
	t.Logf("colors: %s", strings.TrimSpace(line))
	return w, h
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// detailRegions are the bands of the detail picture of scripts/colors.swift,
// as fractions of its height.
var detailRegions = []struct {
	name     string
	top, end float64
}{
	{"text on white", 0, 0.25}, {"text on black", 0.25, 0.5}, {"1 px lines", 0.5, 0.625},
	{"hue gradient", 0.625, 0.75}, {"colored noise", 0.75, 1},
}

// detailDir is the guest's folder of TestFreeRDPDetail.
const detailDir = "/tmp/mardp-detail"

// detailScript runs xfreerdp in the guest at w by h with args against addr
// and takes screenshots of its window after each of the seconds, as
// shot-N.png; it prints "window W" and xfreerdp's exit status.
func detailScript(addr string, port, w, h int, args string, seconds []int) string {
	shots := ""
	last := 0
	for _, s := range seconds {
		shots += fmt.Sprintf("\tsleep %d; timeout 20 import -window \"$W\" png24:shot-%d.png\n", s-last, s)
		last = s
	}
	return fmt.Sprintf(`set -u
D=%s; rm -rf "$D"; mkdir -p "$D"; cd "$D"; export HOME="$D"
F=; Xvfb :98 -screen 0 %dx%dx24 -nolisten tcp >xvfb.log 2>&1 & X=$!
trap 'kill $F $X 2>/dev/null' EXIT
export DISPLAY=:98
i=0; while ! xdotool getdisplaygeometry >/dev/null 2>&1; do i=$((i+1)); [ $i -gt 100 ] && break; sleep 0.1; done
timeout %d xfreerdp /v:%s:%d '/u:%s' '/p:%s' /cert:ignore /size:%dx%d /bpp:32 %s /log-level:INFO >freerdp.log 2>&1 & F=$!
W=$(timeout 30 xdotool search --sync --onlyvisible --class freerdp | head -n 1)
echo "window $W"
if [ -n "$W" ]; then
%sfi
kill $F 2>/dev/null
wait $F; echo "exit $?"
kill $X 2>/dev/null; wait 2>/dev/null
true
`, detailDir, w, h, last+40, addr, port, testUser, testPassword, w, h, args, shots)
}

// readPNG decodes the PNG at path.
func readPNG(t *testing.T, path string) image.Image {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }() // read only
	img, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

// regionStats compares got with want over the rows [top, end) of want's
// height: the PSNR of the three channels, and the mean saturation (the
// largest channel less the smallest) and brightness of each.
func regionStats(got, want image.Image, top, end float64) (psnr, satGot, satWant, lumGot, lumWant float64) {
	b := want.Bounds()
	y0, y1 := b.Min.Y+int(top*float64(b.Dy())), b.Min.Y+int(end*float64(b.Dy()))
	var se float64
	n := 0
	for y := y0; y < y1; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			gr, gg, gb, _ := got.At(x, y).RGBA()
			wr, wg, wb, _ := want.At(x, y).RGBA()
			g := [3]float64{float64(gr >> 8), float64(gg >> 8), float64(gb >> 8)}
			w := [3]float64{float64(wr >> 8), float64(wg >> 8), float64(wb >> 8)}
			for c := range 3 {
				se += (g[c] - w[c]) * (g[c] - w[c])
			}
			satGot += max(g[0], g[1], g[2]) - min(g[0], g[1], g[2])
			satWant += max(w[0], w[1], w[2]) - min(w[0], w[1], w[2])
			lumGot += 0.2126*g[0] + 0.7152*g[1] + 0.0722*g[2]
			lumWant += 0.2126*w[0] + 0.7152*w[1] + 0.0722*w[2]
			n++
		}
	}
	mse := se / float64(3*n)
	psnr = 99
	if mse > 0 {
		psnr = 10 * math.Log10(255*255/mse)
	}
	return psnr, satGot / float64(n), satWant / float64(n), lumGot / float64(n), lumWant / float64(n)
}

// TestFreeRDPDetail is the proof of how true detail stays (SPEC §15.3):
// scripts/colors.swift draws colored text, one pixel wide lines, a hue
// gradient and colored noise, and writes what it drew; xfreerdp shows the
// Mac's screen one pixel for one, and its screenshots, after 3 and 15
// seconds, are compared band by band with what was drawn. It logs the
// numbers and fails on none of them: they and the pictures in
// $MARDP_FREERDP_LOGS are to be looked at.
func TestFreeRDPDetail(t *testing.T) {
	addr := requireVM(t)
	dir := logDir(t)
	l, err := net.Listen("tcp", net.JoinHostPort(addr, "0"))
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	h := newHome(t, func(s *config.Settings) { s.Address, s.Port, s.Sound = addr, port, config.SoundOff })
	logPath := startApp(t, h.dir, dir)

	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	colors := filepath.Join(t.TempDir(), "colors")
	command(t, ctx, "swiftc", "-O", "-o", colors, filepath.Join(root, "scripts", "colors.swift"))
	paths := []struct{ name, args string }{
		{"avc420", "/gfx:AVC420"},
		{"avc444", "/gfx:AVC444"},
		{"default", ""},
	}
	seconds := []int{3, 15}
	reference := filepath.Join(dir, "reference.png")
	cmd := exec.CommandContext(ctx, colors, "detail", fmt.Sprint(len(paths)*60), reference)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }) // ends it early
	sw, sh := screenSize(t, out)
	want := readPNG(t, reference)

	for _, p := range paths {
		t.Run(p.name, func(t *testing.T) {
			out, err := vm(ctx, "sh", detailScript(addr, port, sw, sh, p.args, seconds))
			t.Logf("the guest: %s", strings.Join(strings.Fields(out), " "))
			if err != nil {
				t.Fatalf("the guest's script: %v", err)
			}
			if _, perr := vm(ctx, "pull", detailDir+"/freerdp.log", filepath.Join(dir, p.name+"-freerdp.log")); perr != nil {
				t.Logf("pulling freerdp.log: %v", perr)
			}
			for _, s := range seconds {
				shot := filepath.Join(dir, fmt.Sprintf("%s-%ds.png", p.name, s))
				if _, perr := vm(ctx, "pull", fmt.Sprintf("%s/shot-%d.png", detailDir, s), shot); perr != nil {
					t.Errorf("no screenshot after %d s: %v", s, perr)
					continue
				}
				got := readPNG(t, shot)
				if got.Bounds() != want.Bounds() {
					t.Errorf("the screenshot is %v, the reference %v", got.Bounds(), want.Bounds())
					continue
				}
				for _, r := range detailRegions {
					psnr, sg, sw, lg, lw := regionStats(got, want, r.top, r.end)
					t.Logf("after %2d s, %-14s PSNR %5.1f dB, saturation %5.1f of %5.1f (%3.0f%%), brightness %5.1f of %5.1f",
						s, r.name, psnr, sg, sw, 100*sg/sw, lg, lw)
				}
			}
		})
	}
	b, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	for l := range strings.Lines(string(b)) {
		if strings.Contains(l, "path=") || strings.Contains(l, "H.264 encoder") || strings.Contains(l, "sets the pace") {
			t.Logf("mardp: %s", strings.TrimSpace(l))
		}
	}
}
