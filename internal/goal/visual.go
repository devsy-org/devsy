package goal

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	failureTail = 600
	sampleStep  = 4
)

var changedMark = color.RGBA{R: 220, G: 30, B: 60, A: 255}

const photographTries = 3

func Browser() (string, error) { return findBrowser() }

func findBrowser() (string, error) {
	candidates := []string{
		os.Getenv("DEVSY_BROWSER"),
		"/opt/pw-browsers/chromium",
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
		"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
		"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
	}
	for _, name := range []string{"chromium", "chromium-browser", "google-chrome"} {
		if found, err := exec.LookPath(name); err == nil {
			candidates = append(candidates, found)
		}
	}
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		//nolint:gosec // a browser path from a fixed list or the person's own setting
		if _, err := os.Stat(candidate); err == nil {
			return candidate, nil
		}
	}
	return "", errors.New("no Chromium browser found; set DEVSY_BROWSER")
}

func (l *loop) photograph(ctx context.Context, url, out, viewport string) error {
	err := l.photographOnce(ctx, url, out, viewport)
	for try := 1; err != nil && ctx.Err() == nil && try < photographTries; try++ {
		err = l.photographOnce(ctx, url, out, viewport)
	}
	return err
}

func (l *loop) photographOnce(ctx context.Context, url, out, viewport string) error {
	if err := os.MkdirAll(filepath.Dir(out), 0o750); err != nil {
		return err
	}
	profile, err := os.MkdirTemp("", "goalloop-browser-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(profile) }()
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	//nolint:gosec // the browser found on this machine, photographing the preview address
	cmd := exec.CommandContext(ctx, l.browser,
		"--headless", "--no-sandbox", "--hide-scrollbars", "--disable-gpu",
		"--virtual-time-budget=5000", "--disable-component-update",
		"--disable-background-networking", "--no-first-run", "--force-device-scale-factor=1",
		"--window-size="+strings.Replace(viewport, "x", ",", 1),
		"--user-data-dir="+profile, "--screenshot="+out, url,
	)
	cmd.WaitDelay = killGrace
	ownProcessGroup(cmd)
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("screenshot of %s: %w: %s", url, err, lastBytes(output, failureTail/2))
	}
	if _, err := os.Stat(out); err != nil {
		return fmt.Errorf("screenshot of %s was not written", url)
	}
	return nil
}

func lastBytes(data []byte, n int) string {
	if len(data) > n {
		data = data[len(data)-n:]
	}
	return string(data)
}

func loadPNG(path string) (image.Image, error) {
	f, err := os.Open(path) //nolint:gosec // a picture this run took
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return png.Decode(f)
}

type pictureDiff struct {
	Changed float64
	Blank   bool
}

func marked(before, after image.Image) (out *image.RGBA, different int, blank bool) {
	bounds := after.Bounds()
	out = image.NewRGBA(bounds)
	first := after.At(bounds.Min.X, bounds.Min.Y)
	blank = true
	sameSize := before.Bounds() == bounds
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			pixel := after.At(x, y)
			blank = blank && sameColor(pixel, first)
			if sameSize && sameColor(pixel, before.At(x, y)) {
				out.Set(x, y, fade(pixel))
				continue
			}
			different++
			out.Set(x, y, changedMark)
		}
	}
	return out, different, blank
}

func comparePictures(beforePath, afterPath, diffPath string) (pictureDiff, error) {
	before, err := loadPNG(beforePath)
	if err != nil {
		return pictureDiff{}, err
	}
	after, err := loadPNG(afterPath)
	if err != nil {
		return pictureDiff{}, err
	}
	out, different, blank := marked(before, after)
	f, err := os.Create(diffPath) //nolint:gosec // a picture in the evidence folder
	if err != nil {
		return pictureDiff{}, err
	}
	defer func() { _ = f.Close() }()
	if err := png.Encode(f, out); err != nil {
		return pictureDiff{}, err
	}
	total := after.Bounds().Dx() * after.Bounds().Dy()
	return pictureDiff{Changed: float64(different) / float64(total), Blank: blank}, nil
}

func sameColor(a, b color.Color) bool {
	ar, ag, ab, aa := a.RGBA()
	br, bg, bb, ba := b.RGBA()
	return ar == br && ag == bg && ab == bb && aa == ba
}

func fade(c color.Color) color.Color {
	r, g, b, _ := c.RGBA()
	mix := func(v uint32) uint8 { return uint8(min((v>>8)/3+170, 255)) }
	return color.RGBA{R: mix(r), G: mix(g), B: mix(b), A: 255}
}
