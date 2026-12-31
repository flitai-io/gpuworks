package api

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// Branding limits. The logo travels inline with every sign-in page and console
// load, so it is capped well below anything a logo needs.
const (
	brandingProductNameMax      = 32
	brandingConsoleTitleMax     = 64
	brandingLoginDescriptionMax = 200
	brandingLogoMaxBytes        = 128 << 10
)

// brandingLogoTypes are the image types a logo may be. The UI only ever
// renders the logo through <img>, where an SVG's scripts never run; checkSVG
// refuses them all the same, for a use that opens the file directly.
var brandingLogoTypes = []string{"image/png", "image/jpeg", "image/webp", "image/svg+xml"}

// brandingThemeColors are the theme colours of the console, the default first.
// The colours are in ui/src/theme/palette.json, one entry for each.
var brandingThemeColors = []string{"sky", "turquoise", "grass", "olive", "amber", "cinnabar", "violet", "iris"}

// brandingThemeModes lists the available default appearances, light first.
var brandingThemeModes = []string{"light", "dark", "system"}

// brandingRoutes are the branding routes behind the management sign-in; the
// read itself is open (see getBranding).
func (a *apiHandlers) brandingRoutes(r chi.Router) {
	r.Get("/branding/options", a.getBrandingOptions)
	r.Patch("/branding", a.patchBranding)
}

// getBranding is open to the sign-in page, which shows the product name, logo
// and blurb before anyone signs in; branding is not a secret.
// A read that fails answers 503 with a code only (the route is open): an
// empty answer would read as "no branding". The sign-in page keeps its
// defaults on a failure.
func (a *apiHandlers) getBranding(w http.ResponseWriter, r *http.Request) {
	b, err := a.d.Store.ReadBranding(r.Context())
	if err != nil {
		// A read that failed ran nothing: a refusal (ADR 0147 decision 2),
		// with the code and no Retry-After, as before.
		writeErr(w, http.StatusServiceUnavailable, messages.Persistent(ErrorBrandingUnavailable, nil, "branding could not be read; retry in a moment").Wrapping(err))
		return
	}
	// The answer can carry two inline logos, and every page load asks for it:
	// a browser that still has it gets a 304 instead.
	body, err := json.Marshal(brandingDTO(b))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	// Weak, because the same answer also goes out compressed.
	sum := sha256.Sum256(body)
	etag := `W/"` + hex.EncodeToString(sum[:16]) + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "no-cache")
	if etagMatches(strings.Join(r.Header.Values("If-None-Match"), ","), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

// etagMatches is If-None-Match's weak comparison: a proxy may send the tag
// back with or without W/, and a cache may name several.
func etagMatches(header, etag string) bool {
	for tag := range strings.SplitSeq(header, ",") {
		tag = strings.TrimSpace(tag)
		if tag == "*" || strings.TrimPrefix(tag, "W/") == strings.TrimPrefix(etag, "W/") {
			return true
		}
	}
	return false
}

func brandingDTO(b store.Branding) dto.Branding {
	// Defaults and unsupported stored choices both use the empty wire value.
	if !slices.Contains(brandingThemeColors[1:], b.ThemeColor) {
		b.ThemeColor = ""
	}
	if !slices.Contains(brandingThemeModes[1:], b.ThemeMode) {
		b.ThemeMode = ""
	}
	return dto.Branding{
		ProductName:      b.ProductName,
		ConsoleTitle:     b.ConsoleTitle,
		LoginDescription: b.LoginDescription,
		Logo:             b.Logo,
		LogoDark:         b.LogoDark,
		ThemeColor:       b.ThemeColor,
		ThemeMode:        b.ThemeMode,
	}
}

// getBrandingOptions lists what an administrator can choose from.
func (a *apiHandlers) getBrandingOptions(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, dto.BrandingOptions{ThemeColors: brandingThemeColors, ThemeModes: brandingThemeModes})
}

// patchBranding applies an administrator's edits. An empty string restores
// that field's default. A changed main logo resets an omitted dark logo.
func (a *apiHandlers) patchBranding(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProductName      *string `json:"product_name"`
		ConsoleTitle     *string `json:"console_title"`
		LoginDescription *string `json:"login_description"`
		Logo             *string `json:"logo"`
		LogoDark         *string `json:"logo_dark"`
		ThemeColor       *string `json:"theme_color"`
		ThemeMode        *string `json:"theme_mode"`
	}
	if !decodeJSONBodyAs(w, r, &req, jsonBody{Limit: 4 * brandingLogoMaxBytes}) {
		return
	}
	for _, f := range []struct {
		name      string
		in        *string
		max       int
		multiline bool
	}{
		{"product_name", req.ProductName, brandingProductNameMax, false},
		{"console_title", req.ConsoleTitle, brandingConsoleTitleMax, false},
		{"login_description", req.LoginDescription, brandingLoginDescriptionMax, true},
	} {
		if f.in == nil {
			continue
		}
		value := strings.TrimSpace(*f.in)
		if err := validBrandingText(value, f.max, f.multiline); err != nil {
			writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, f.name+": "+err.Error(), map[string]any{"field": f.name, "detail": f.name + ": " + err.Error()})
			return
		}
		*f.in = value
	}
	for _, logo := range []*string{req.Logo, req.LogoDark} {
		if logo != nil {
			*logo = strings.TrimSpace(*logo)
		}
	}
	for _, f := range []struct {
		name    string
		in      *string
		choices []string
	}{
		{"theme_color", req.ThemeColor, brandingThemeColors},
		{"theme_mode", req.ThemeMode, brandingThemeModes},
	} {
		if f.in == nil {
			continue
		}
		value := *f.in
		if value != "" && !slices.Contains(f.choices, value) {
			detail := f.name + ": must be one of " + strings.Join(f.choices, ", ")
			writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, detail, map[string]any{"field": f.name, "detail": detail})
			return
		}
		// The default is stored one way, as no choice.
		if value == f.choices[0] {
			value = ""
		}
		*f.in = value
	}
	b, err := a.d.Store.PatchBrandingAudited(r.Context(), a.audit(r), store.BrandingPatch{
		ProductName:      req.ProductName,
		ConsoleTitle:     req.ConsoleTitle,
		LoginDescription: req.LoginDescription,
		Logo:             req.Logo,
		LogoDark:         req.LogoDark,
		ThemeColor:       req.ThemeColor,
		ThemeMode:        req.ThemeMode,
	}, func(field, logo string) error {
		if err := validBrandingLogo(logo); err != nil {
			var unsafe *svgUnsafeError
			if errors.As(err, &unsafe) {
				return productError(ErrorBrandingSVGUnsafe, field+": "+err.Error(), map[string]any{"field": field, "found": unsafe.found})
			}
			if errors.Is(err, errSVGInvalid) {
				return productError(ErrorBrandingSVGInvalid, field+": "+err.Error(), map[string]any{"field": field})
			}
			detail := field + ": " + err.Error()
			return productError(ErrorFieldInvalid, detail, map[string]any{"field": field, "detail": detail})
		}
		return nil
	})
	var invalid *messages.ProductError
	if errors.As(err, &invalid) && slices.Contains([]string{ErrorFieldInvalid, ErrorBrandingSVGInvalid, ErrorBrandingSVGUnsafe}, invalid.Code()) {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if errors.Is(err, store.ErrDarkLogoRequiresLogo) {
		detail := store.ErrDarkLogoRequiresLogo.Error()
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, detail, map[string]any{"field": "logo_dark", "detail": detail})
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	// What was just written, not a second read that could fail after the
	// save succeeded.
	w.Header().Set("Cache-Control", "no-cache")
	writeJSON(w, http.StatusOK, brandingDTO(b))
}

func validBrandingText(value string, max int, multiline bool) error {
	if !utf8.ValidString(value) {
		return fmt.Errorf("not valid UTF-8")
	}
	if n := utf8.RuneCountInString(value); n > max {
		return fmt.Errorf("at most %d characters, got %d", max, n)
	}
	for _, r := range value {
		if r == '\n' && multiline {
			continue
		}
		if unicode.IsControl(r) {
			return fmt.Errorf("contains a control character")
		}
	}
	return nil
}

// validBrandingLogo accepts "" (the built-in mark) or a base64 data: URL of
// one of brandingLogoTypes whose decoded image fits brandingLogoMaxBytes.
func validBrandingLogo(logo string) error {
	if logo == "" {
		return nil
	}
	rest, ok := strings.CutPrefix(logo, "data:")
	if !ok {
		return fmt.Errorf("must be a data: URL")
	}
	mediaType, data, ok := strings.Cut(rest, ";base64,")
	if !ok {
		return fmt.Errorf("must be a base64 data: URL")
	}
	known := false
	for _, t := range brandingLogoTypes {
		known = known || mediaType == t
	}
	if !known {
		return fmt.Errorf("image type %q is not one of %s", mediaType, strings.Join(brandingLogoTypes, ", "))
	}
	if base64.StdEncoding.DecodedLen(len(data)) > brandingLogoMaxBytes+2 {
		return fmt.Errorf("image is larger than %d KiB", brandingLogoMaxBytes>>10)
	}
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return fmt.Errorf("invalid base64")
	}
	if len(raw) == 0 {
		return fmt.Errorf("image is empty")
	}
	if len(raw) > brandingLogoMaxBytes {
		return fmt.Errorf("image is larger than %d KiB", brandingLogoMaxBytes>>10)
	}
	if mediaType == "image/svg+xml" {
		return checkSVG(raw)
	}
	if http.DetectContentType(raw) != mediaType {
		return fmt.Errorf("image content does not match declared type %s", mediaType)
	}
	return nil
}
