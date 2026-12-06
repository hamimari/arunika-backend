package handlers

import (
	"arunika_backend/models"
	"arunika_backend/services"
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-pdf/fpdf"
	"gorm.io/gorm"
)

type PrintableCardHandler struct {
	db                 *gorm.DB
	productService     *services.ProductService
	entitlementService *services.EntitlementService
}

func NewPrintableCardHandler(db *gorm.DB, productService *services.ProductService, entitlementService *services.EntitlementService) *PrintableCardHandler {
	return &PrintableCardHandler{db: db, productService: productService, entitlementService: entitlementService}
}

// GetPrintablePDF generates an A4 PDF with AR card images for all cards in a
// category that the requester is entitled to (free cards, plus any paid
// cards they've bought or unlocked via subscription). Cards are laid out 2
// columns × 2 rows per page, each cell 75×110 mm with 2 mm gutters.
func (h *PrintableCardHandler) GetPrintablePDF(c *gin.Context) {
	categoryID := c.Query("category_id")
	if categoryID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "category_id is required"})
		return
	}

	allCards, err := models.FindAllCards(h.db, categoryID, "")
	if err != nil {
		slog.Error("GetPrintablePDF: load cards failed", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}
	if len(allCards) == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "no cards found for this category"})
		return
	}

	userID := optionalUserID(c)
	cards := make([]models.ArCards, 0, len(allCards))
	for _, card := range allCards {
		product, err := h.productService.ResolveByArCardID(card.ID)
		if err != nil {
			slog.Error("GetPrintablePDF: resolve product failed", "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
			return
		}
		if product == nil {
			cards = append(cards, card) // free card — always accessible
			continue
		}
		if userID == nil {
			continue
		}
		hasAccess, err := h.entitlementService.HasAccess(*userID, product.ID)
		if err != nil {
			slog.Error("GetPrintablePDF: access check failed", "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
			return
		}
		if hasAccess {
			cards = append(cards, card)
		}
	}
	if len(cards) == 0 {
		c.JSON(http.StatusForbidden, gin.H{"error": "no_entitlement", "message": "Anda belum memiliki akses ke kategori ini"})
		return
	}

	// A4: 210×297 mm
	// Card cell: 75×110 mm
	// 2 cols, 2 rows per page
	// Gutters: 2 mm
	// Total width used: 2*75 + 3*2 = 156 mm → left margin = (210-156)/2 = 27 mm
	// Total height used: 2*110 + 3*2 = 226 mm → top margin = (297-226)/2 = 35.5 mm

	const (
		cardW   = 75.0
		cardH   = 110.0
		gutter  = 2.0
		cols    = 2
		rows    = 2
		marginL = (210.0 - float64(cols)*cardW - float64(cols+1)*gutter) / 2.0
		marginT = (297.0 - float64(rows)*cardH - float64(rows+1)*gutter) / 2.0
		titleH  = 10.0 // reserved at bottom of each card for the title
		imageH  = cardH - titleH - 4.0
	)

	pdf := fpdf.New("P", "mm", "A4", "")
	pdf.SetFont("Helvetica", "", 8)

	cardsPerPage := cols * rows
	for i, card := range cards {
		if i%cardsPerPage == 0 {
			pdf.AddPage()
		}
		slot := i % cardsPerPage
		col := slot % cols
		row := slot / cols

		x := marginL + float64(col)*(cardW+gutter) + gutter
		y := marginT + float64(row)*(cardH+gutter) + gutter

		// Card border
		pdf.SetDrawColor(200, 200, 200)
		pdf.SetFillColor(248, 248, 248)
		pdf.RoundedRect(x, y, cardW, cardH, 3, "1234", "FD")

		// Try to fetch and embed the printable image.
		// PrintableImg takes priority; falls back to ImageURL when not set.
		imgURL := card.PrintableImg
		if imgURL == "" {
			imgURL = card.ImageURL
		}
		if imgURL != "" {
			imgData := fetchImageBytes(imgURL)
			if imgData != nil {
				imgOpt := fpdf.ImageOptions{ImageType: detectImageType(imgData), ReadDpi: false}
				imgReader := bytes.NewReader(imgData)
				imgName := fmt.Sprintf("card_%s", card.ID)
				pdf.RegisterImageOptionsReader(imgName, imgOpt, imgReader)
				imgAreaH := imageH
				imgAreaW := cardW - 4.0
				pdf.ImageOptions(imgName, x+2, y+2, imgAreaW, imgAreaH, false, imgOpt, 0, "")
			} else {
				// Grey placeholder
				pdf.SetFillColor(200, 200, 200)
				pdf.Rect(x+2, y+2, cardW-4, imageH, "F")
			}
		} else {
			pdf.SetFillColor(220, 220, 220)
			pdf.Rect(x+2, y+2, cardW-4, imageH, "F")
		}

		// Title
		pdf.SetXY(x+2, y+cardH-titleH+1)
		pdf.SetTextColor(50, 50, 50)
		pdf.SetFont("Helvetica", "B", 7)
		pdf.CellFormat(cardW-4, 8, truncate(card.Title, 30), "", 0, "C", false, 0, "")
	}

	var buf bytes.Buffer
	if err := pdf.Output(&buf); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to generate PDF"})
		return
	}

	c.Header("Content-Disposition", `attachment; filename="kartu-ar.pdf"`)
	c.Data(http.StatusOK, "application/pdf", buf.Bytes())
}

// Limits for images fetched into the printable PDF. The URLs are entered by
// admins, but a fetch still must not be able to reach internal services or
// exhaust memory.
const (
	maxPrintableImageBytes  = 5 << 20 // 5 MB
	maxPrintableImagePixels = 4096 * 4096
)

// printableImageClient only connects to public addresses: the check runs on
// the resolved IP at dial time, so DNS tricks and redirects can't point it
// at loopback, the private network or a cloud metadata endpoint.
var printableImageClient = &http.Client{
	Timeout: 5 * time.Second,
	Transport: &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout: 3 * time.Second,
			Control: func(network, address string, _ syscall.RawConn) error {
				host, _, err := net.SplitHostPort(address)
				if err != nil {
					return err
				}
				ip := net.ParseIP(host)
				if ip == nil || !isPublicIP(ip) {
					return fmt.Errorf("refusing to connect to non-public address %s", host)
				}
				return nil
			},
		}).DialContext,
		TLSHandshakeTimeout:   3 * time.Second,
		ResponseHeaderTimeout: 5 * time.Second,
	},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 {
			return errors.New("too many redirects")
		}
		if req.URL.Scheme != "https" {
			return errors.New("redirect to a non-https url")
		}
		return nil
	},
}

// cgnatRange is shared address space (RFC 6598), not covered by IsPrivate.
var cgnatRange = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

func isPublicIP(ip net.IP) bool {
	return !ip.IsLoopback() && !ip.IsPrivate() && !ip.IsUnspecified() &&
		!ip.IsLinkLocalUnicast() && !ip.IsLinkLocalMulticast() &&
		!ip.IsInterfaceLocalMulticast() && !ip.IsMulticast() && !cgnatRange.Contains(ip)
}

// fetchImageBytes fetches an https image for the printable PDF. Returns nil
// on any failure, which renders a placeholder instead.
func fetchImageBytes(rawURL string) []byte {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil
	}
	resp, err := printableImageClient.Do(req)
	if err != nil {
		return nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK || resp.ContentLength > maxPrintableImageBytes {
		return nil
	}

	// Read one byte past the limit to tell "exactly at the limit" from "over".
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxPrintableImageBytes+1))
	if err != nil || len(b) > maxPrintableImageBytes {
		return nil
	}
	// Check the dimensions from the header before decoding, so a small file
	// that expands to a huge bitmap is rejected cheaply.
	cfg, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > maxPrintableImagePixels {
		return nil
	}
	if _, _, err := image.Decode(bytes.NewReader(b)); err != nil {
		return nil
	}
	return b
}

// detectImageType sniffs the image type from its bytes.
func detectImageType(b []byte) string {
	if len(b) >= 4 && b[0] == 0x89 && b[1] == 0x50 {
		return "PNG"
	}
	return "JPG"
}

// truncate truncates a string to max n runes.
func truncate(s string, n int) string {
	runes := []rune(s)
	if len(runes) > n {
		return string(runes[:n-1]) + "…"
	}
	return s
}
