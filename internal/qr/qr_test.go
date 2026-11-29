package qr

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSizeAndFinder(t *testing.T) {
	m, err := Encode("otpauth://totp/Appanel:admin?secret=JBSWY3DPEHPK3PXP&issuer=Appanel")
	if err != nil {
		t.Fatal(err)
	}
	if n := len(m); n < 21 || n%4 != 1 {
		t.Fatalf("unexpected size %d", n)
	}
	// Top-left finder: dark corner, light ring, dark centre.
	if !m[0][0] || m[1][1] || !m[3][3] || !m[6][6] {
		t.Fatal("finder pattern is wrong")
	}
	if !m[len(m)-8][8] {
		t.Fatal("missing dark module")
	}
}

func TestTooLong(t *testing.T) {
	if _, err := Encode(strings.Repeat("a", MaxBytes+1)); err == nil {
		t.Fatal("want error")
	}
	if _, err := Encode(strings.Repeat("a", MaxBytes)); err != nil {
		t.Fatal(err)
	}
}

func TestRows(t *testing.T) {
	r := Rows([][]bool{{true, false}, {false, true}})
	if r[0] != "10" || r[1] != "01" {
		t.Fatal(r)
	}
}

// With QR_OUT=<dir> the test writes PNGs so a real decoder can check them.
func TestWritePNGs(t *testing.T) {
	dir := os.Getenv("QR_OUT")
	if dir == "" {
		t.Skip("QR_OUT not set")
	}
	for name, text := range map[string]string{
		"short":  "hello",
		"otp":    "otpauth://totp/Appanel:admin?secret=JBSWY3DPEHPK3PXP&issuer=Appanel",
		"long":   "otpauth://totp/Appanel:administrator-account-name?secret=JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP&issuer=Appanel&algorithm=SHA1&digits=6&period=30&x=" + strings.Repeat("z", 60),
		"max":    strings.Repeat("Qr9", 71),
		"v7plus": strings.Repeat("abcdefghij", 12),
	} {
		m, err := Encode(text)
		if err != nil {
			t.Fatal(name, err)
		}
		const scale, quiet = 8, 4
		n := (len(m) + 2*quiet) * scale
		img := image.NewGray(image.Rect(0, 0, n, n))
		for i := range img.Pix {
			img.Pix[i] = 255
		}
		for y, row := range m {
			for x, d := range row {
				if !d {
					continue
				}
				for dy := 0; dy < scale; dy++ {
					for dx := 0; dx < scale; dx++ {
						img.SetGray((x+quiet)*scale+dx, (y+quiet)*scale+dy, color.Gray{0})
					}
				}
			}
		}
		f, _ := os.Create(filepath.Join(dir, name+".png"))
		_ = png.Encode(f, img)
		f.Close()
		_ = os.WriteFile(filepath.Join(dir, name+".txt"), []byte(text), 0o600)
	}
}
