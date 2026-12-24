package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"log"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	xdraw "golang.org/x/image/draw"
)

var (
	allSizes = []int{16, 24, 32, 48, 64, 128, 256, 512, 1024}
	icoSizes = []int{16, 24, 32, 48, 64, 128, 256}
	icnsTags = []struct {
		tag  [4]byte
		size int
	}{
		{[4]byte{'i', 'c', 'p', '4'}, 16},
		{[4]byte{'i', 'c', 'p', '5'}, 32},
		{[4]byte{'i', 'c', 'p', '6'}, 64},
		{[4]byte{'i', 'c', '0', '7'}, 128},
		{[4]byte{'i', 'c', '0', '8'}, 256},
		{[4]byte{'i', 'c', '0', '9'}, 512},
		{[4]byte{'i', 'c', '1', '0'}, 1024},
		{[4]byte{'i', 'c', '1', '1'}, 32},
		{[4]byte{'i', 'c', '1', '2'}, 64},
		{[4]byte{'i', 'c', '1', '3'}, 256},
		{[4]byte{'i', 'c', '1', '4'}, 512},
	}
)

const (
	fileURLScheme      = "file"
	docsWordmarkWidth  = 1000
	docsWordmarkHeight = 329
)

const (
	chromeEnv    = "DEVSY_ICONS_CHROME"
	svgNamespace = "http://www.w3.org/2000/svg"
)

func playwrightChromium(home string) []string {
	var found []string
	for _, pattern := range []string{
		"chromium-*/chrome-linux64/chrome",
		"chromium-*/chrome-linux/chrome",
	} {
		matches, err := filepath.Glob(filepath.Join(home, ".cache", "ms-playwright", pattern))
		if err == nil {
			found = append(found, matches...)
		}
	}
	slices.Sort(found)
	slices.Reverse(found)
	return found
}

func chromeFromEnv() (path string, set bool, err error) {
	path = os.Getenv(chromeEnv)
	if path == "" {
		return "", false, nil
	}
	if _, err := os.Stat(path); err != nil {
		return "", true, fmt.Errorf("%s=%q: %w", chromeEnv, path, err)
	}
	return path, true, nil
}

func findChromeBinary() (string, error) {
	if path, set, err := chromeFromEnv(); set {
		return path, err
	}
	home, _ := os.UserHomeDir()
	candidates := append(playwrightChromium(home),
		"/usr/bin/google-chrome",
		"/usr/bin/chromium-browser",
		"/usr/bin/chromium",
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
	)
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c, nil
		}
	}
	for _, name := range []string{"chrome", "chromium"} {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
	}
	return "", fmt.Errorf("chromium or chrome executable not found; set %s to its path", chromeEnv)
}

func validateRenderingDependencies() error {
	if _, err := findChromeBinary(); err != nil {
		return fmt.Errorf("%w; install Chrome or Chromium before generating icons", err)
	}
	return nil
}

func validateSVG(svgPath string) error {
	data, err := os.ReadFile(svgPath)
	if err != nil {
		return fmt.Errorf("read svg: %w", err)
	}
	return validateSVGDocument(data)
}

type svgDocument struct {
	roots int
	depth int
}

func (d *svgDocument) token(token xml.Token) error {
	switch tok := token.(type) {
	case xml.StartElement:
		return d.start(tok)
	case xml.EndElement:
		d.depth--
	case xml.CharData:
		if d.depth == 0 && len(bytes.TrimSpace(tok)) > 0 {
			return errors.New("invalid SVG: text outside the root element")
		}
	}
	return nil
}

func (d *svgDocument) start(tok xml.StartElement) error {
	if d.depth == 0 {
		d.roots++
		if d.roots > 1 {
			return errors.New("invalid SVG: more than one root element")
		}
		if err := validateSVGRoot(tok); err != nil {
			return err
		}
	}
	d.depth++
	return nil
}

// validateSVGDocument rejects input that Chrome cannot load as an SVG image.
// Chrome draws a broken-image placeholder for those, which looks like art
// to any check on the rendered PNG.
func validateSVGDocument(data []byte) error {
	decoder := xml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))))
	var doc svgDocument
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("parse SVG: %w", err)
		}
		if err := doc.token(token); err != nil {
			return err
		}
	}
	if doc.roots == 0 {
		return errors.New("invalid SVG: missing root element")
	}
	return nil
}

func validateSVGRoot(start xml.StartElement) error {
	if start.Name.Local != "svg" {
		return fmt.Errorf("invalid SVG root: expected svg, got %s", start.Name.Local)
	}
	if start.Name.Space != svgNamespace {
		return fmt.Errorf("invalid SVG root: missing xmlns=%q", svgNamespace)
	}
	for _, attribute := range start.Attr {
		if attribute.Name.Local == "viewBox" && strings.TrimSpace(attribute.Value) != "" {
			return nil
		}
	}
	return errors.New("invalid SVG canvas: missing or empty viewBox attribute")
}

func renderPageContents(svgPath string, width, height int) string {
	svgURL := (&url.URL{Scheme: fileURLScheme, Path: svgPath}).String()
	return fmt.Sprintf(`<!doctype html>
<html><head><style>
html, body, img { width: %dpx; height: %dpx; margin: 0; padding: 0; overflow: hidden; }
img { display: block; }
</style></head><body><img src="%s"></body></html>`, width, height, svgURL)
}

func renderSVGPNG(svgPath, outPNG string, width, height int) error {
	chrome, err := findChromeBinary()
	if err != nil {
		return err
	}
	absSVG, err := filepath.Abs(svgPath)
	if err != nil {
		return err
	}
	renderPage := outPNG + ".html"
	pageContents := renderPageContents(absSVG, width, height)
	if err := os.WriteFile(renderPage, []byte(pageContents), 0o644); err != nil {
		return fmt.Errorf("write SVG render page: %w", err)
	}
	defer func() { _ = os.Remove(renderPage) }()

	cmd := exec.CommandContext(context.Background(), chrome,
		"--headless",
		"--no-sandbox",
		"--allow-file-access-from-files",
		"--virtual-time-budget=1000",
		"--default-background-color=00000000",
		fmt.Sprintf("--screenshot=%s", outPNG),
		fmt.Sprintf("--window-size=%d,%d", width, height),
		(&url.URL{Scheme: fileURLScheme, Path: renderPage}).String(),
	)
	_ = os.Remove(outPNG)
	out, runErr := cmd.CombinedOutput()
	// Chrome can exit non-zero from its teardown watchdog after it wrote the screenshot.
	if err := verifyRenderedPNG(outPNG, width, height); err != nil {
		return fmt.Errorf(
			"render svg with chrome: %w (exit: %v, output: %s)",
			err,
			runErr,
			string(out),
		)
	}
	return nil
}

// verifyRenderedPNG checks that the screenshot decodes, has the requested size
// and has a visible pixel. It cannot tell a broken-image placeholder from art,
// so validateSVG has to reject SVGs that Chrome cannot load first.
func verifyRenderedPNG(path string, width, height int) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	img, err := png.Decode(file)
	if err != nil {
		return fmt.Errorf("decode rendered PNG: %w", err)
	}
	if bounds := img.Bounds(); bounds.Dx() != width || bounds.Dy() != height {
		return fmt.Errorf(
			"rendered PNG is %dx%d, want %dx%d",
			bounds.Dx(),
			bounds.Dy(),
			width,
			height,
		)
	}
	if !hasVisiblePixel(img) {
		return errors.New("rendered PNG is fully transparent")
	}
	return nil
}

func hasVisiblePixel(img image.Image) bool {
	bounds := img.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			if _, _, _, alpha := img.At(x, y).RGBA(); alpha != 0 {
				return true
			}
		}
	}
	return false
}

func renderMasterPNG(svgPath, outPNG string) error {
	return renderSVGPNG(svgPath, outPNG, 1024, 1024)
}

func scaleFrame(src image.Image, size int) ([]byte, error) {
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Src, nil)
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, dst); err != nil {
		return nil, fmt.Errorf("encode %dx%d frame: %w", size, size, err)
	}
	return encoded.Bytes(), nil
}

func writeICNSChunk(body *bytes.Buffer, tag [4]byte, data []byte) error {
	if err := binary.Write(body, binary.BigEndian, tag); err != nil {
		return err
	}
	chunkLen := uint32(len(data) + 8)
	if err := binary.Write(body, binary.BigEndian, chunkLen); err != nil {
		return err
	}
	_, err := body.Write(data)
	return err
}

func packICNS(frames map[int][]byte) ([]byte, error) {
	var body bytes.Buffer
	for _, entry := range icnsTags {
		data, ok := frames[entry.size]
		if !ok || len(data) == 0 {
			return nil, fmt.Errorf("missing frame for size %d", entry.size)
		}
		if err := writeICNSChunk(&body, entry.tag, data); err != nil {
			return nil, err
		}
	}

	var result bytes.Buffer
	magic := [4]byte{'i', 'c', 'n', 's'}
	if err := binary.Write(&result, binary.BigEndian, magic); err != nil {
		return nil, err
	}
	totalLen := uint32(body.Len() + 8)
	if err := binary.Write(&result, binary.BigEndian, totalLen); err != nil {
		return nil, err
	}
	if _, err := result.Write(body.Bytes()); err != nil {
		return nil, err
	}
	return result.Bytes(), nil
}

type icoDirEntry struct {
	Width       byte
	Height      byte
	ColorCount  byte
	Reserved    byte
	Planes      uint16
	BitCount    uint16
	BytesInRes  uint32
	ImageOffset uint32
}

func writeICOEntry(buf *bytes.Buffer, size int, dataLen, offset uint32) error {
	w := byte(size)
	if size == 256 {
		w = 0
	}
	entry := icoDirEntry{
		Width:       w,
		Height:      w,
		Planes:      1,
		BitCount:    32,
		BytesInRes:  dataLen,
		ImageOffset: offset,
	}
	return binary.Write(buf, binary.LittleEndian, entry)
}

func writeICOHeader(buf *bytes.Buffer, count uint16) error {
	if err := binary.Write(buf, binary.LittleEndian, uint16(0)); err != nil {
		return err
	}
	if err := binary.Write(buf, binary.LittleEndian, uint16(1)); err != nil {
		return err
	}
	return binary.Write(buf, binary.LittleEndian, count)
}

func packICO(frames map[int][]byte) ([]byte, error) {
	var buf bytes.Buffer
	if err := writeICOHeader(&buf, uint16(len(icoSizes))); err != nil {
		return nil, err
	}

	offset := uint32(6 + 16*len(icoSizes))
	var imgData bytes.Buffer

	for _, s := range icoSizes {
		data, ok := frames[s]
		if !ok || len(data) == 0 {
			return nil, fmt.Errorf("missing frame for ico size %d", s)
		}
		if err := writeICOEntry(&buf, s, uint32(len(data)), offset); err != nil {
			return nil, err
		}
		imgData.Write(data)
		offset += uint32(len(data))
	}

	buf.Write(imgData.Bytes())
	return buf.Bytes(), nil
}

func renderAllFrames(svgPath, tmpDir string) (map[int][]byte, error) {
	masterPNG := filepath.Join(tmpDir, "master-1024.png")
	log.Println("Rendering 1024x1024 master PNG using headless browser...")
	if err := renderMasterPNG(svgPath, masterPNG); err != nil {
		return nil, err
	}
	master, err := os.ReadFile(masterPNG)
	if err != nil {
		return nil, err
	}
	src, err := png.Decode(bytes.NewReader(master))
	if err != nil {
		return nil, fmt.Errorf("decode master PNG: %w", err)
	}

	log.Println("Rescaling icon resolutions...")
	frames := map[int][]byte{1024: master}
	for _, s := range allSizes {
		if s == 1024 {
			continue
		}
		if frames[s], err = scaleFrame(src, s); err != nil {
			return nil, err
		}
	}
	return frames, nil
}

func writeMacIcons(resourcesDir string, frames map[int][]byte) error {
	log.Println("Packing macOS .icns...")
	icnsData, err := packICNS(frames)
	if err != nil {
		return err
	}
	icnsDst := filepath.Join(resourcesDir, "icon.icns")
	if err := os.WriteFile(icnsDst, icnsData, 0o644); err != nil {
		return err
	}
	log.Printf("✓ Updated %s (%d bytes)", icnsDst, len(icnsData))
	return nil
}

func writeWindowsIcons(resourcesDir string, frames map[int][]byte) error {
	log.Println("Packing Windows .ico...")
	icoData, err := packICO(frames)
	if err != nil {
		return err
	}
	icoDst := filepath.Join(resourcesDir, "icon.ico")
	if err := os.WriteFile(icoDst, icoData, 0o644); err != nil {
		return err
	}
	log.Printf("✓ Updated %s (%d bytes)", icoDst, len(icoData))
	return nil
}

func writeLinuxIcons(resourcesDir string, frames map[int][]byte) error {
	log.Println("Updating Linux icons and master icon.png...")
	pngDst := filepath.Join(resourcesDir, "icon.png")
	if err := os.WriteFile(pngDst, frames[1024], 0o644); err != nil {
		return err
	}
	iconsDir := filepath.Join(resourcesDir, "icons")
	if err := os.MkdirAll(iconsDir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(iconsDir, "32x32.png"), frames[32], 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(iconsDir, "128x128.png"), frames[128], 0o644); err != nil {
		return err
	}
	log.Println("✓ Updated Linux icons (32x32, 128x128) and icon.png")
	return nil
}

func writeAllAssets(resourcesDir, repoRoot, svgPath string, frames map[int][]byte) error {
	if err := writeMacIcons(resourcesDir, frames); err != nil {
		return err
	}
	if err := writeWindowsIcons(resourcesDir, frames); err != nil {
		return err
	}
	if err := writeLinuxIcons(resourcesDir, frames); err != nil {
		return err
	}
	if err := writeDocsIcons(repoRoot, svgPath, frames); err != nil {
		return err
	}
	return syncSVGDuplicates(svgPath, svgCopies(resourcesDir, repoRoot))
}

func run() error {
	if err := validateRenderingDependencies(); err != nil {
		return err
	}
	repoRoot, err := filepath.Abs(".")
	if err != nil {
		return err
	}
	resourcesDir := filepath.Join(repoRoot, "desktop", "resources")
	svgPath := filepath.Join(resourcesDir, "icon.svg")

	log.Printf("Validating source SVG: %s", svgPath)
	if err := validateSVG(svgPath); err != nil {
		return err
	}

	tmpDir, err := os.MkdirTemp("", "devsy-icons-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	frames, err := renderAllFrames(svgPath, tmpDir)
	if err != nil {
		return err
	}
	if err := writeAllAssets(resourcesDir, repoRoot, svgPath, frames); err != nil {
		return err
	}

	log.Println("=== Icon generation complete! ===")
	return nil
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--check-dependencies" {
		if err := validateRenderingDependencies(); err != nil {
			log.Fatal(err)
		}
		return
	}
	if err := run(); err != nil {
		log.Fatalf("Error: %v", err)
	}
}
