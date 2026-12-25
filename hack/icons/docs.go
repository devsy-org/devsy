package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func docsMediaDir(repoRoot string) string {
	return filepath.Join(repoRoot, "sites", "docs-devsy-sh", "public", "docs", "media")
}

func writeDocsIcons(repoRoot, svgPath string, frames map[int][]byte) error {
	mediaDir := docsMediaDir(repoRoot)
	if _, err := os.Stat(mediaDir); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("stat docs media: %w", err)
	}
	// The home page logo is 30 px, so the docs ship this small frame, not a 1024 px file.
	smallIconPath := filepath.Join(mediaDir, "devsy-icon-128.png")
	if err := os.WriteFile(smallIconPath, frames[128], 0o644); err != nil {
		return fmt.Errorf("write small docs icon: %w", err)
	}
	markup, err := iconMarkup(svgPath)
	if err != nil {
		return err
	}
	return writeDocsWordmarks(mediaDir, markup)
}

// iconMarkup returns the drawing inside the icon's root element so the
// wordmarks embed the vector art itself.
func iconMarkup(svgPath string) (string, error) {
	data, err := os.ReadFile(svgPath)
	if err != nil {
		return "", fmt.Errorf("read icon svg: %w", err)
	}
	src := string(data)
	open := strings.Index(src, "<svg")
	closing := strings.LastIndex(src, "</svg>")
	if open < 0 || closing < 0 {
		return "", errors.New("icon svg has no root element")
	}
	end := strings.Index(src[open:], ">")
	if end < 0 {
		return "", errors.New("icon svg root element is not closed")
	}
	body := src[open+end+1 : closing]
	if from := strings.Index(body, "<title>"); from >= 0 {
		if to := strings.Index(body, "</title>"); to > from {
			body = body[:from] + body[to+len("</title>"):]
		}
	}
	return strings.TrimSpace(body), nil
}

//nolint:lll // The fixed vector path data must remain inline in the generated SVG.
func docsWordmarkSVG(textColor, iconMarkup string) string {
	wordmark := fmt.Sprintf(`<svg width="%d" height="%d"
     viewBox="0 0 %d %d" fill="none" xmlns="http://www.w3.org/2000/svg">
  <title>Devsy</title>
  <svg x="40" y="40" width="249" height="249" viewBox="0 0 1024 1024">
    %s
  </svg>
  <g fill="%s">
    <path transform="translate(340 215) scale(0.078125 -0.078125)" d="M930 950L930 1556L1114 1556L1114 0L930 0L930 168Q872 68 783.5 19.5Q695 -29 571 -29Q368 -29 240.5 133Q113 295 113 559Q113 823 240.5 985Q368 1147 571 1147Q695 1147 783.5 1098.5Q872 1050 930 950ZM303 559Q303 356 386.5 240.5Q470 125 616 125Q762 125 846 240.5Q930 356 930 559Q930 762 846 877.5Q762 993 616 993Q470 993 386.5 877.5Q303 762 303 559Z"/>
    <path transform="translate(438.563 215) scale(0.078125 -0.078125)" d="M1151 606L1151 516L305 516Q317 326 419.5 226.5Q522 127 705 127Q811 127 910.5 153Q1010 179 1108 231L1108 57Q1009 15 905 -7Q801 -29 694 -29Q426 -29 269.5 127Q113 283 113 549Q113 824 261.5 985.5Q410 1147 662 1147Q888 1147 1019.5 1001.5Q1151 856 1151 606ZM967 660Q965 811 882.5 901Q800 991 664 991Q510 991 417.5 904Q325 817 311 659Z"/>
    <path transform="translate(534 215) scale(0.078125 -0.078125)" d="M61 1120L256 1120L606 180L956 1120L1151 1120L731 0L481 0Z"/>
    <path transform="translate(625.688 215) scale(0.078125 -0.078125)" d="M907 1087L907 913Q829 953 745 973Q661 993 571 993Q434 993 365.5 951Q297 909 297 825Q297 761 346 724.5Q395 688 543 655L606 641Q802 599 884.5 522.5Q967 446 967 309Q967 153 843.5 62Q720 -29 504 -29Q414 -29 316.5 -11.5Q219 6 111 41L111 231Q213 178 312 151.5Q411 125 508 125Q638 125 708 169.5Q778 214 778 295Q778 370 727.5 410Q677 450 506 487L442 502Q271 538 195 612.5Q119 687 119 817Q119 975 231 1061Q343 1147 549 1147Q651 1147 741 1132Q831 1117 907 1087Z"/>
    <path transform="translate(706.047 215) scale(0.078125 -0.078125)" d="M659 -104Q581 -304 507 -365Q433 -426 309 -426L162 -426L162 -272L270 -272Q346 -272 388 -236Q430 -200 481 -66L514 18L61 1120L256 1120L606 244L956 1120L1151 1120Z"/>
  </g>
</svg>
`,
		docsWordmarkWidth,
		docsWordmarkHeight,
		docsWordmarkWidth,
		docsWordmarkHeight,
		iconMarkup,
		textColor,
	)
	return wordmark
}

func writeDocsWordmarks(mediaDir, iconMarkup string) error {
	variants := []struct {
		svgName   string
		pngName   string
		textColor string
	}{
		{"devsy-logo-horizontal.svg", "devsy.png", "#0B0B14"},
		{"devsy-logo-horizontal-dark.svg", "devsy-dark.png", "#FFFFFF"},
	}

	for _, variant := range variants {
		svgPath := filepath.Join(mediaDir, variant.svgName)
		wordmarkSVG := docsWordmarkSVG(variant.textColor, iconMarkup)
		if err := os.WriteFile(svgPath, []byte(wordmarkSVG), 0o644); err != nil {
			return fmt.Errorf("write docs wordmark SVG: %w", err)
		}
		pngPath := filepath.Join(mediaDir, variant.pngName)
		err := renderSVGPNG(svgPath, pngPath, docsWordmarkWidth, docsWordmarkHeight)
		if err != nil {
			return fmt.Errorf("render docs wordmark PNG: %w", err)
		}
	}
	return nil
}

func svgCopies(resourcesDir, repoRoot string) []string {
	copies := []string{filepath.Join(resourcesDir, "box-icon-app.svg")}
	docsSite := filepath.Join(repoRoot, "sites", "docs-devsy-sh")
	if _, err := os.Stat(docsMediaDir(repoRoot)); err != nil {
		return copies
	}
	return append(copies,
		filepath.Join(docsSite, "app", "icon.svg"),
		filepath.Join(docsMediaDir(repoRoot), "devsy-favicon.svg"),
	)
}

func syncSVGDuplicates(svgPath string, targets []string) error {
	data, err := os.ReadFile(svgPath)
	if err != nil {
		return fmt.Errorf("read canonical svg: %w", err)
	}
	for _, target := range targets {
		if target == svgPath {
			continue
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			return fmt.Errorf("sync %s: %w", filepath.Base(target), err)
		}
	}
	return nil
}
