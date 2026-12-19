//go:build darwin && cgo && !ios

package book

import (
	"bytes"
	"fmt"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
)

// Page one has a red lower half and blank upper half inside an offset crop box.
// Page two is entirely blue so selecting the wrong page is observable.
func darwinCoverFixture(rotation int) []byte {
	stream := func(draw string) string {
		return fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(draw), draw)
	}
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 2 >>",
		fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 600 600] /CropBox [100 100 300 500] /Rotate %d /Resources <<>> /Contents 5 0 R >>", rotation),
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 600 600] /Resources <<>> /Contents 6 0 R >>",
		stream("1 0 0 rg 100 100 200 200 re f"), stream("0 0 1 rg 0 0 600 600 re f"),
	}
	var pdf, offsets bytes.Buffer
	pdf.WriteString("%PDF-1.4\n")
	for i, obj := range objects {
		fmt.Fprintf(&offsets, "%010d 00000 n \n", pdf.Len())
		fmt.Fprintf(&pdf, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	fmt.Fprintf(&pdf, "xref\n0 7\n0000000000 65535 f \n%strailer\n<< /Size 7 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", offsets.String(), pdf.Len())
	return pdf.Bytes()
}

func TestDarwinNativeCover(t *testing.T) {
	for _, rotation := range []int{0, 90, 180, 270} {
		t.Run(fmt.Sprint(rotation), func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "文献 测试.pdf")
			if err := os.WriteFile(path, darwinCoverFixture(rotation), 0600); err != nil {
				t.Fatal(err)
			}
			data, err := renderNativeCover(path)
			if err != nil {
				t.Fatal(err)
			}
			img, err := jpeg.Decode(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			w, h := img.Bounds().Dx(), img.Bounds().Dy()
			wantW, wantH := 140, 280
			if rotation%180 != 0 {
				wantW, wantH = 260, 130
			}
			if w != wantW || h != wantH {
				t.Fatalf("got %dx%d want %dx%d", w, h, wantW, wantH)
			}
			for _, x := range []int{w / 4, 3 * w / 4} {
				for _, y := range []int{h / 4, 3 * h / 4} {
					red := map[int]bool{0: y > h/2, 90: x < w/2, 180: y < h/2, 270: x > w/2}[rotation]
					r, g, b, _ := img.At(x, y).RGBA()
					if r < 50000 || red && (g > 12000 || b > 12000) || !red && (g < 50000 || b < 50000) {
						t.Errorf("at %d,%d got %d %d %d, want red=%t", x, y, r, g, b, red)
					}
				}
			}
		})
	}
}
func TestDarwinNativeCoverInvalid(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.pdf")
	if err := os.WriteFile(path, []byte("%PDF-1.4\ntruncated"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{path, "", path + "\x00suffix", path + ".missing"} {
		if data, err := renderNativeCover(p); err == nil || len(data) != 0 {
			t.Fatal("expected fallback for", p)
		}
	}
}
