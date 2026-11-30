package utils

import (
	"archive/zip"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// writeTestPDF writes a minimal valid PDF with n text pages.
func writeTestPDF(t *testing.T, path string, n int) {
	t.Helper()
	objs := []string{"<< /Type /Catalog /Pages 2 0 R >>"}
	kids := make([]string, n)
	for i := 0; i < n; i++ {
		kids[i] = fmt.Sprintf("%d 0 R", 4+i*2)
	}
	objs = append(objs,
		fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), n),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	for i := 0; i < n; i++ {
		objs = append(objs, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 300] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", 5+i*2))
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

func countImageEntries(t *testing.T, cbzPath string) int {
	t.Helper()
	r, err := zip.OpenReader(cbzPath)
	if err != nil {
		t.Fatalf("open output CBZ: %v", err)
	}
	defer func() { _ = r.Close() }()
	count := 0
	for _, f := range r.File {
		if strings.HasSuffix(strings.ToLower(f.Name), ".png") {
			count++
		}
	}
	return count
}

func TestOptimizePDF(t *testing.T) {
	if _, err := exec.LookPath("pdftoppm"); err != nil {
		t.Skip("pdftoppm not installed")
	}

	t.Run("keeps source and writes _converted.cbz by default", func(t *testing.T) {
		dir := t.TempDir()
		src := filepath.Join(dir, "book.pdf")
		writeTestPDF(t, src, 3)

		err := Optimize(&OptimizeOptions{
			ChapterConverter: &MockConverter{},
			Path:             src,
			Quality:          85,
			PDFDpi:           50,
		})
		if err != nil {
			t.Fatalf("Optimize failed: %v", err)
		}
		if _, err := os.Stat(src); err != nil {
			t.Errorf("source PDF should be kept: %v", err)
		}
		out := filepath.Join(dir, "book_converted.cbz")
		if got := countImageEntries(t, out); got != 3 {
			t.Errorf("got %d pages in output, want 3", got)
		}
	})

	t.Run("override replaces the PDF with a CBZ", func(t *testing.T) {
		dir := t.TempDir()
		src := filepath.Join(dir, "book.pdf")
		writeTestPDF(t, src, 2)

		err := Optimize(&OptimizeOptions{
			ChapterConverter: &MockConverter{},
			Path:             src,
			Quality:          85,
			Override:         true,
			PDFDpi:           50,
		})
		if err != nil {
			t.Fatalf("Optimize failed: %v", err)
		}
		if _, err := os.Stat(src); !os.IsNotExist(err) {
			t.Errorf("source PDF should be removed, stat err = %v", err)
		}
		if got := countImageEntries(t, filepath.Join(dir, "book.cbz")); got != 2 {
			t.Errorf("got %d pages in output, want 2", got)
		}
	})

	t.Run("invalid PDF returns an error and keeps the source", func(t *testing.T) {
		dir := t.TempDir()
		src := filepath.Join(dir, "broken.pdf")
		if err := os.WriteFile(src, []byte("not a pdf"), 0o644); err != nil {
			t.Fatal(err)
		}
		err := Optimize(&OptimizeOptions{
			ChapterConverter: &MockConverter{},
			Path:             src,
			Quality:          85,
			Override:         true,
		})
		if err == nil {
			t.Fatal("expected an error for an invalid PDF")
		}
		if _, statErr := os.Stat(src); statErr != nil {
			t.Errorf("source PDF must survive a failed conversion: %v", statErr)
		}
	})
}
