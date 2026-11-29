package pdf

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// buildPDF writes a minimal, valid PDF with n text pages.
func buildPDF(t *testing.T, path string, n int) {
	t.Helper()
	var objs []string
	objs = append(objs, "<< /Type /Catalog /Pages 2 0 R >>")
	kids := make([]string, n)
	for i := 0; i < n; i++ {
		kids[i] = fmt.Sprintf("%d 0 R", 4+i*2)
	}
	objs = append(objs, fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), n))
	objs = append(objs, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	for i := 0; i < n; i++ {
		pageObj := 4 + i*2
		objs = append(objs, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 300] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", pageObj+1))
		stream := fmt.Sprintf("BT /F1 24 Tf 20 150 Td (Page %d) Tj ET", i+1)
		objs = append(objs, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream))
	}

	var b strings.Builder
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestIsPDF(t *testing.T) {
	for path, want := range map[string]bool{
		"a.pdf": true, "A.PDF": true, "dir/b.Pdf": true,
		"a.cbz": false, "pdf": false, "a.pdf.cbz": false,
	} {
		if got := IsPDF(path); got != want {
			t.Errorf("IsPDF(%q) = %v, want %v", path, got, want)
		}
	}
}

func TestRenderPagesOrdersNumerically(t *testing.T) {
	if CheckAvailable() != nil {
		t.Skip("pdftoppm not installed")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "in.pdf")
	// 12 pages forces zero-padded suffixes (page-01 ... page-12).
	buildPDF(t, src, 12)
	out := filepath.Join(dir, "out")
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}

	pages, err := RenderPages(context.Background(), src, out, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 12 {
		t.Fatalf("got %d pages, want 12", len(pages))
	}
	for i, p := range pages {
		m := pageSuffix.FindStringSubmatch(filepath.Base(p))
		if m == nil || strings.TrimLeft(m[1], "0") != fmt.Sprint(i+1) {
			t.Errorf("page %d out of order: %s", i+1, p)
		}
	}
}

func TestRenderPagesErrors(t *testing.T) {
	dir := t.TempDir()
	if _, err := RenderPages(context.Background(), "x.pdf", dir, MaxDPI+1); err == nil {
		t.Error("expected error for excessive DPI")
	}
	if CheckAvailable() != nil {
		t.Skip("pdftoppm not installed")
	}
	bad := filepath.Join(dir, "bad.pdf")
	if err := os.WriteFile(bad, []byte("not a pdf"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := RenderPages(context.Background(), bad, dir, 0); err == nil {
		t.Error("expected error for invalid PDF")
	}
}

const sampleList = `page   num  type   width height color comp bpc  enc interp  object ID x-ppi y-ppi size ratio
--------------------------------------------------------------------------------------------
   1     0 image     800  1200  rgb     3   8  jpeg   no        11  0   100   100  482K  17%
   2     1 image     800  1200  rgb     3   8  jpeg   no        12  0   100   100  481K  17%
   2     2 smask     800  1200  gray    1   8  image  no        13  0   100   100  1K    1%
   3     3 image     800  1200  cmyk    4   8  jpeg   no        14  0   100   100  481K  17%
   4     4 image     100   100  rgb     3   8  jpeg   no        15  0   100   100  5K    1%
   5     5 image     800  1200  rgb     3   8  jpx    no        16  0   100   100  5K    1%
   6     6 image     800  1200  gray    1   8  image  no        17  0   100   100  5K    1%
`

const sampleInfo = `Pages:           7
Page    1 size:  576 x 864 pts
Page    1 rot:   0
Page    2 size:  576 x 864 pts
Page    2 rot:   0
Page    3 size:  576 x 864 pts
Page    3 rot:   0
Page    4 size:  576 x 864 pts
Page    4 rot:   0
Page    5 size:  576 x 864 pts
Page    5 rot:   0
Page    6 size:  576 x 864 pts
Page    6 rot:   0
Page    7 size:  576 x 864 pts
Page    7 rot:   90
`

func TestDirectImagesClassification(t *testing.T) {
	pages, err := parsePageInfo(sampleInfo)
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 7 || pages[6].rotation != 90 {
		t.Fatalf("unexpected page info: %+v", pages)
	}
	rows := parseImageList(sampleList)
	if len(rows) != 7 {
		t.Fatalf("parsed %d rows, want 7", len(rows))
	}
	got := directImages(pages, rows)
	// Page 1 and 6 qualify; 2 has a mask, 3 is CMYK, 4 is a small image,
	// 5 is JPEG2000, 7 has no image and is rotated.
	want := map[int]int{1: 0, 6: 6}
	if len(got) != len(want) {
		t.Fatalf("direct = %v, want %v", got, want)
	}
	for page, idx := range want {
		if got[page] != idx {
			t.Errorf("page %d -> %d, want %d (all: %v)", page, got[page], idx, got)
		}
	}
}

func TestParsePageInfoErrors(t *testing.T) {
	if _, err := parsePageInfo("nothing useful"); err == nil {
		t.Error("expected error without a page count")
	}
	if _, err := parsePageInfo("Pages: 2\nPage    1 size: 10 x 10 pts\n"); err == nil {
		t.Error("expected error when a page size is missing")
	}
}

// buildScanPDF writes a PDF whose pages are, in order: a full-page JPEG scan,
// a text-only page, and another full-page JPEG scan. It returns the JPEG
// bytes embedded on pages 1 and 3.
func buildScanPDF(t *testing.T, path string) (page1, page3 []byte) {
	t.Helper()
	makeJPEG := func(shade uint8) []byte {
		img := image.NewRGBA(image.Rect(0, 0, 200, 300))
		for y := 0; y < 300; y++ {
			for x := 0; x < 200; x++ {
				img.Set(x, y, color.RGBA{uint8(x) ^ shade, uint8(y), shade, 255})
			}
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	page1, page3 = makeJPEG(10), makeJPEG(200)

	var b bytes.Buffer
	var offsets []int
	obj := func(body string) {
		offsets = append(offsets, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", len(offsets), body)
	}
	imgObj := func(data []byte) {
		offsets = append(offsets, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n<< /Type /XObject /Subtype /Image /Width 200 /Height 300 /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /DCTDecode /Length %d >>\nstream\n", len(offsets), len(data))
		b.Write(data)
		b.WriteString("\nendstream\nendobj\n")
	}
	b.WriteString("%PDF-1.4\n")
	obj("<< /Type /Catalog /Pages 2 0 R >>")                                                                                 // 1
	obj("<< /Type /Pages /Kids [4 0 R 7 0 R 9 0 R] /Count 3 >>")                                                             // 2
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")                                                            // 3
	obj("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 300] /Resources << /XObject << /Im 5 0 R >> >> /Contents 6 0 R >>") // 4
	imgObj(page1)                                                                                                            // 5
	stream := "q 200 0 0 300 0 0 cm /Im Do Q"
	obj(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream))                                      // 6
	obj("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 300] /Resources << /Font << /F1 3 0 R >> >> /Contents 8 0 R >>") // 7
	text := "BT /F1 24 Tf 20 150 Td (Text page) Tj ET"
	obj(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(text), text))                                              // 8
	obj("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 300] /Resources << /XObject << /Im 10 0 R >> >> /Contents 6 0 R >>") // 9
	imgObj(page3)                                                                                                             // 10

	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xref)
	if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return page1, page3
}

func TestExtractPagesKeepsEmbeddedScans(t *testing.T) {
	for _, tool := range []string{binaryName, imagesBinary, infoBinary} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not installed", tool)
		}
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "scan.pdf")
	want1, want3 := buildScanPDF(t, src)
	out := filepath.Join(dir, "out")
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}

	pages, err := ExtractPages(context.Background(), src, out, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 3 {
		t.Fatalf("got %d pages, want 3: %v", len(pages), pages)
	}

	exts := []string{filepath.Ext(pages[0]), filepath.Ext(pages[1]), filepath.Ext(pages[2])}
	if exts[0] != ".jpg" || exts[1] != ".png" || exts[2] != ".jpg" {
		t.Fatalf("unexpected extensions %v", exts)
	}
	for i, want := range map[int][]byte{0: want1, 2: want3} {
		got, err := os.ReadFile(pages[i])
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("page %d was re-encoded: embedded JPEG not preserved byte for byte", i+1)
		}
	}

	// No stray files: exactly the three returned pages remain.
	entries, err := os.ReadDir(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Errorf("%d files left in output dir, want 3", len(entries))
	}
}

func TestExtractPagesFallsBackToRendering(t *testing.T) {
	if CheckAvailable() != nil {
		t.Skip("pdftoppm not installed")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "text.pdf")
	buildPDF(t, src, 4) // text-only pages, nothing to extract
	out := filepath.Join(dir, "out")
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	pages, err := ExtractPages(context.Background(), src, out, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 4 {
		t.Fatalf("got %d pages, want 4", len(pages))
	}
	for _, p := range pages {
		if filepath.Ext(p) != ".png" {
			t.Errorf("expected rendered PNG, got %s", p)
		}
	}
}
