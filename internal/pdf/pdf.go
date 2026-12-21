// Package pdf turns PDF documents into per-page images so they can be fed
// through the regular CBZ optimization pipeline.
//
// Two poppler-utils tools are used:
//   - pdfimages extracts the embedded image of pages that are a single
//     full-page picture (typical for scanned comics), keeping the original
//     pixels instead of re-rendering them.
//   - pdftoppm rasterizes every other page (vector art, text, masks, rotated
//     pages, unusual codecs) and is the fallback when pdfimages is missing.
//
// Both stream data to disk, so memory usage stays flat for large documents.
package pdf

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// DefaultDPI is the resolution pages are rasterized at when none is given.
// 150 DPI is a good balance between legibility and file size for comics.
const DefaultDPI = 150

// MaxDPI is an upper bound that protects against accidentally rendering
// gigantic pages (memory and disk usage grow with the square of the DPI).
const MaxDPI = 600

// binaryName is the poppler executable used for rendering.
const binaryName = "pdftoppm"

// Optional helpers: when either is missing every page is simply rendered.
const (
	imagesBinary = "pdfimages"
	infoBinary   = "pdfinfo"
)

// ErrToolMissing is returned when pdftoppm cannot be found in PATH.
var ErrToolMissing = errors.New("pdftoppm not found in PATH (install poppler-utils)")

// IsPDF reports whether path has a .pdf extension (case-insensitive).
func IsPDF(path string) bool {
	return strings.EqualFold(filepath.Ext(path), ".pdf")
}

// CheckAvailable verifies that the rendering tool is installed.
func CheckAvailable() error {
	if _, err := exec.LookPath(binaryName); err != nil {
		return ErrToolMissing
	}
	return nil
}

// pageSuffix matches the numeric page suffix pdftoppm appends to the output
// prefix, e.g. "page-7.png" or "page-007.png".
var pageSuffix = regexp.MustCompile(`-(\d+)\.png$`)

// RenderPages rasterizes every page of pdfPath into outDir as PNG files and
// returns their paths in page order. A dpi <= 0 selects DefaultDPI.
func RenderPages(ctx context.Context, pdfPath, outDir string, dpi int) ([]string, error) {
	if dpi <= 0 {
		dpi = DefaultDPI
	}
	if dpi > MaxDPI {
		return nil, fmt.Errorf("pdf dpi %d exceeds maximum of %d", dpi, MaxDPI)
	}
	if err := CheckAvailable(); err != nil {
		return nil, err
	}

	prefix := filepath.Join(outDir, "page")
	cmd := exec.CommandContext(ctx, binaryName, "-png", "-r", strconv.Itoa(dpi), pdfPath, prefix)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("rendering PDF: %w", ctxErr)
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			return nil, fmt.Errorf("rendering PDF: %w", err)
		}
		return nil, fmt.Errorf("rendering PDF: %w: %s", err, msg)
	}

	matches, err := filepath.Glob(prefix + "-*.png")
	if err != nil {
		return nil, fmt.Errorf("listing rendered pages: %w", err)
	}
	if len(matches) == 0 {
		return nil, errors.New("PDF produced no pages")
	}

	type numbered struct {
		n    int
		path string
	}
	pages := make([]numbered, 0, len(matches))
	for _, m := range matches {
		sub := pageSuffix.FindStringSubmatch(filepath.Base(m))
		if sub == nil {
			continue
		}
		n, convErr := strconv.Atoi(sub[1])
		if convErr != nil {
			continue
		}
		pages = append(pages, numbered{n: n, path: m})
	}
	sort.Slice(pages, func(i, j int) bool { return pages[i].n < pages[j].n })

	paths := make([]string, len(pages))
	for i, p := range pages {
		paths[i] = p.path
	}
	return paths, nil
}

// pageInfo is the geometry of a page as reported by pdfinfo.
type pageInfo struct {
	width, height float64 // in points (1/72 inch)
	rotation      int
}

// imageRow is one line of `pdfimages -list` output.
type imageRow struct {
	page       int
	num        int // global image index, used by pdfimages in output names
	kind       string
	width      int
	height     int
	color      string
	enc        string
	xppi, yppi float64
}

var (
	pageSizeRe = regexp.MustCompile(`^Page\s+(\d+)\s+size:\s+([\d.]+)\s+x\s+([\d.]+)`)
	pageRotRe  = regexp.MustCompile(`^Page\s+(\d+)\s+rot:\s+(-?\d+)`)
	pagesRe    = regexp.MustCompile(`^Pages:\s+(\d+)`)
)

// parsePageInfo parses `pdfinfo -f 1 -l N` output into per-page geometry
// (index 0 is page 1). Missing size information yields an error so callers
// can fall back to rendering.
func parsePageInfo(out string) ([]pageInfo, error) {
	count := 0
	sizes := map[int]pageInfo{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if m := pagesRe.FindStringSubmatch(line); m != nil {
			count, _ = strconv.Atoi(m[1])
		} else if m := pageSizeRe.FindStringSubmatch(line); m != nil {
			n, _ := strconv.Atoi(m[1])
			w, _ := strconv.ParseFloat(m[2], 64)
			h, _ := strconv.ParseFloat(m[3], 64)
			pi := sizes[n]
			pi.width, pi.height = w, h
			sizes[n] = pi
		} else if m := pageRotRe.FindStringSubmatch(line); m != nil {
			n, _ := strconv.Atoi(m[1])
			r, _ := strconv.Atoi(m[2])
			pi := sizes[n]
			pi.rotation = r
			sizes[n] = pi
		}
	}
	if count <= 0 {
		return nil, errors.New("pdfinfo did not report a page count")
	}
	pages := make([]pageInfo, count)
	for i := range pages {
		pi, ok := sizes[i+1]
		if !ok || pi.width <= 0 || pi.height <= 0 {
			return nil, fmt.Errorf("pdfinfo reported no size for page %d", i+1)
		}
		pages[i] = pi
	}
	return pages, nil
}

// parseImageList parses `pdfimages -list` output.
func parseImageList(out string) []imageRow {
	var rows []imageRow
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		// Header and separator lines don't start with a page number.
		if len(f) < 16 {
			continue
		}
		page, err1 := strconv.Atoi(f[0])
		num, err2 := strconv.Atoi(f[1])
		w, err3 := strconv.Atoi(f[3])
		h, err4 := strconv.Atoi(f[4])
		xppi, err5 := strconv.ParseFloat(f[12], 64)
		yppi, err6 := strconv.ParseFloat(f[13], 64)
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil || err5 != nil || err6 != nil {
			continue
		}
		rows = append(rows, imageRow{page: page, num: num, kind: f[2], width: w, height: h, color: f[5], enc: f[8], xppi: xppi, yppi: yppi})
	}
	return rows
}

// coverageBounds is the accepted ratio between the area an image occupies on
// its page and the page area. Images outside it are cropped, tiny or
// oversized, so extracting them verbatim would not reproduce the page.
const (
	minCoverage = 0.85
	maxCoverage = 1.15
)

// directImages decides which pages can use their embedded image as-is and
// returns a map of page number (1-based) to the pdfimages image index.
//
// A page qualifies only when it holds exactly one image row (so no masks,
// stencils or overlays), the page is not rotated, the image is RGB or gray
// in a codec pdfimages writes as JPEG/PNG, and the image fills the page.
func directImages(pages []pageInfo, rows []imageRow) map[int]int {
	byPage := map[int][]imageRow{}
	for _, r := range rows {
		byPage[r.page] = append(byPage[r.page], r)
	}
	direct := map[int]int{}
	for i, pg := range pages {
		pageNum := i + 1
		list := byPage[pageNum]
		if len(list) != 1 || pg.rotation%360 != 0 {
			continue
		}
		r := list[0]
		if r.kind != "image" || r.xppi <= 0 || r.yppi <= 0 {
			continue
		}
		if r.color != "rgb" && r.color != "gray" {
			continue
		}
		// "jpeg" is written as .jpg, "image" (Flate/LZW/raw) as .png.
		if r.enc != "jpeg" && r.enc != "image" {
			continue
		}
		// Displayed size in points, derived from the effective resolution.
		shown := (float64(r.width) / r.xppi * 72) * (float64(r.height) / r.yppi * 72)
		coverage := shown / (pg.width * pg.height)
		if coverage < minCoverage || coverage > maxCoverage {
			continue
		}
		direct[pageNum] = r.num
	}
	return direct
}

// runTool runs a poppler tool and returns its stdout.
func runTool(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", fmt.Errorf("%s: %w", name, ctxErr)
		}
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return "", fmt.Errorf("%s: %w: %s", name, err, msg)
		}
		return "", fmt.Errorf("%s: %w", name, err)
	}
	return stdout.String(), nil
}

// imageFileRe matches pdfimages output names such as "img-000.jpg".
var imageFileRe = regexp.MustCompile(`^img-(\d+)\.(jpg|png)$`)

// ExtractPages writes one image per PDF page into outDir and returns the
// paths in page order. Pages that are a single full-page picture keep their
// original embedded image (.jpg or .png, no re-encoding); all other pages are
// rendered to PNG at dpi. If pdfimages/pdfinfo are unavailable or their
// output cannot be interpreted, every page is rendered.
func ExtractPages(ctx context.Context, pdfPath, outDir string, dpi int) ([]string, error) {
	if dpi <= 0 {
		dpi = DefaultDPI
	}
	if dpi > MaxDPI {
		return nil, fmt.Errorf("pdf dpi %d exceeds maximum of %d", dpi, MaxDPI)
	}
	if err := CheckAvailable(); err != nil {
		return nil, err
	}

	direct, pageCount := planExtraction(ctx, pdfPath)
	if len(direct) == 0 {
		return RenderPages(ctx, pdfPath, outDir, dpi)
	}

	extracted, err := extractEmbedded(ctx, pdfPath, outDir, direct)
	if err != nil {
		// Embedded extraction is an optimization; never fail the page set.
		return RenderPages(ctx, pdfPath, outDir, dpi)
	}

	// Render every page that has no usable embedded image, in contiguous
	// runs to keep the number of pdftoppm invocations low.
	results := make(map[int]string, pageCount)
	for page, path := range extracted {
		results[page] = path
	}
	for page := 1; page <= pageCount; {
		if _, ok := results[page]; ok {
			page++
			continue
		}
		last := page
		for last+1 <= pageCount {
			if _, ok := results[last+1]; ok {
				break
			}
			last++
		}
		rendered, err := renderRange(ctx, pdfPath, outDir, dpi, page, last)
		if err != nil {
			return nil, err
		}
		for n, path := range rendered {
			results[n] = path
		}
		page = last + 1
	}

	paths := make([]string, 0, pageCount)
	for page := 1; page <= pageCount; page++ {
		path, ok := results[page]
		if !ok {
			return nil, fmt.Errorf("page %d produced no image", page)
		}
		paths = append(paths, path)
	}
	return paths, nil
}

// planExtraction asks pdfinfo/pdfimages which pages hold a single full-page
// image. It returns the page->image index map and the page count; a nil map
// means "render everything".
func planExtraction(ctx context.Context, pdfPath string) (map[int]int, int) {
	if _, err := exec.LookPath(imagesBinary); err != nil {
		return nil, 0
	}
	if _, err := exec.LookPath(infoBinary); err != nil {
		return nil, 0
	}
	infoOut, err := runTool(ctx, infoBinary, "-f", "1", "-l", "1000000", pdfPath)
	if err != nil {
		return nil, 0
	}
	pages, err := parsePageInfo(infoOut)
	if err != nil {
		return nil, 0
	}
	listOut, err := runTool(ctx, imagesBinary, "-list", pdfPath)
	if err != nil {
		return nil, 0
	}
	return directImages(pages, parseImageList(listOut)), len(pages)
}

// extractEmbedded runs pdfimages once for the whole document, keeps the files
// belonging to the wanted images and deletes the rest. It returns page ->
// path for every wanted image that was written as a supported format.
func extractEmbedded(ctx context.Context, pdfPath, outDir string, wanted map[int]int) (map[int]string, error) {
	if _, err := runTool(ctx, imagesBinary, "-all", pdfPath, filepath.Join(outDir, "img")); err != nil {
		return nil, err
	}
	files, err := filepath.Glob(filepath.Join(outDir, "img-*"))
	if err != nil {
		return nil, err
	}
	byIndex := map[int]string{}
	for _, f := range files {
		m := imageFileRe.FindStringSubmatch(filepath.Base(f))
		if m == nil {
			_ = os.Remove(f) // unsupported codec output (jp2, jb2e, ccitt...)
			continue
		}
		idx, _ := strconv.Atoi(m[1])
		byIndex[idx] = f
	}
	result := map[int]string{}
	keep := map[string]bool{}
	for page, idx := range wanted {
		if f, ok := byIndex[idx]; ok {
			result[page] = f
			keep[f] = true
		}
	}
	for _, f := range byIndex {
		if !keep[f] {
			_ = os.Remove(f)
		}
	}
	return result, nil
}

// renderRange renders pages first..last and returns page -> path.
func renderRange(ctx context.Context, pdfPath, outDir string, dpi, first, last int) (map[int]string, error) {
	prefix := filepath.Join(outDir, fmt.Sprintf("render%d", first))
	if _, err := runTool(ctx, binaryName, "-png", "-r", strconv.Itoa(dpi),
		"-f", strconv.Itoa(first), "-l", strconv.Itoa(last), pdfPath, prefix); err != nil {
		return nil, fmt.Errorf("rendering PDF pages %d-%d: %w", first, last, err)
	}
	matches, err := filepath.Glob(prefix + "-*.png")
	if err != nil {
		return nil, fmt.Errorf("listing rendered pages: %w", err)
	}
	out := map[int]string{}
	for _, m := range matches {
		sub := pageSuffix.FindStringSubmatch(filepath.Base(m))
		if sub == nil {
			continue
		}
		n, _ := strconv.Atoi(sub[1])
		out[n] = m
	}
	return out, nil
}
