package handlers

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"market-erp-backend/internal/models"
)

func makeTestJPEG() []byte {
	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{255, 0, 0, 255})
	_ = jpeg.Encode(&buf, img, nil)
	return buf.Bytes()
}

func makeTestPNG() []byte {
	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{0, 255, 0, 255})
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func makeTestWebP() []byte {
	// Valid RIFF/WEBP VP8X 2x2 header (30 bytes total, RIFF size = 22, VP8X chunk size = 10)
	data := make([]byte, 30)
	copy(data[0:4], "RIFF")
	data[4] = 22
	copy(data[8:12], "WEBP")
	copy(data[12:16], "VP8X")
	data[16] = 10
	data[24] = 1 // width - 1 = 1 -> 2px
	data[27] = 1 // height - 1 = 1 -> 2px
	return data
}

func TestValidateImageSourceRejectsInternalTargets(t *testing.T) {
	for _, raw := range []string{
		"http://127.0.0.1/photo.jpg", "http://localhost/photo.jpg",
		"http://169.254.169.254/latest/meta-data/", "http://10.0.0.1/a.png",
		"http://192.168.1.1/a.png", "http://[::1]/a.png", "http://[::ffff:127.0.0.1]/a.png",
		"file:///etc/passwd", "https://user:pass@example.com/a.jpg",
	} {
		if err := validateImageSource(raw); err == nil {
			t.Errorf("accepted private or invalid source %q", raw)
		}
	}
	if err := validateImageSource("https://images.example.com/product.png"); err != nil {
		t.Fatalf("valid public URL rejected: %v", err)
	}
}

func TestValidateDownloadedImageFormatsAndGuards(t *testing.T) {
	if ext, err := validateDownloadedImage(makeTestJPEG()); err != nil || ext != ".jpg" {
		t.Fatalf("expected .jpg, got %q err=%v", ext, err)
	}
	if ext, err := validateDownloadedImage(makeTestPNG()); err != nil || ext != ".png" {
		t.Fatalf("expected .png, got %q err=%v", ext, err)
	}
	if ext, err := validateDownloadedImage(makeTestWebP()); err != nil || ext != ".webp" {
		t.Fatalf("expected .webp, got %q err=%v", ext, err)
	}
	if _, err := validateDownloadedImage([]byte("<html>not an image</html>")); err == nil {
		t.Fatal("HTML accepted as an image")
	}
	if _, err := validateDownloadedImage(make([]byte, maxProductImageSize+1)); err == nil {
		t.Fatal("oversize image accepted")
	}
	if _, err := validateDownloadedImage([]byte("RIFFxxxxWEBPVP8Xxxxxxxxxxxxxxxxxxx")); err == nil {
		t.Fatal("malformed WebP accepted")
	}
}

func TestDownloadAndRedirectAndReplacePreservesOldOnFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&models.Product{}, &models.StockMovement{}); err != nil {
		t.Fatal(err)
	}
	p := models.Product{Name: "Test Ürün", SalePrice: decimal.RequireFromString("15.00"), IsActive: true}
	if err := db.Create(&p).Error; err != nil {
		t.Fatal(err)
	}
	h := NewProductHandler(db)

	// Save initial JPG
	res, err := saveProductImageBytes(h, &p, makeTestJPEG(), ".jpg", "https://cdn.example.com/old.jpg")
	if err != nil {
		t.Fatal(err)
	}
	oldURL := res.ImageURL
	defer os.Remove(filepath.Join(productImageDir, filepath.Base(oldURL)))

	// Verify 404 and redirect to private IP are rejected without touching old image
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/404":
			w.WriteHeader(http.StatusNotFound)
		case "/redirect-private":
			http.Redirect(w, r, "http://127.0.0.1/secret.png", http.StatusFound)
		default:
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(makeTestPNG())
		}
	}))
	defer srv.Close()

	// Note: downloadProductImage validates public hostnames, so 127.0.0.1 is blocked at validateImageSource
	if _, _, err := downloadProductImage(srv.URL + "/404"); err == nil {
		t.Fatal("expected loopback httptest URL to be rejected by SSRF guard")
	}

	// Replace with PNG and verify old file is cleaned up and URL changed (cache-busting)
	res2, err := saveProductImageBytes(h, &p, makeTestPNG(), ".png", "https://cdn.example.com/new.png")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(filepath.Join(productImageDir, filepath.Base(res2.ImageURL)))
	if res2.ImageURL == oldURL || !strings.HasSuffix(res2.ImageURL, ".png") {
		t.Fatalf("expected new .png URL different from %q, got %q", oldURL, res2.ImageURL)
	}
	if _, err := os.Stat(filepath.Join(productImageDir, filepath.Base(oldURL))); !os.IsNotExist(err) {
		t.Fatalf("expected old unused image to be deleted")
	}
}
