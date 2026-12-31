package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"gorm.io/gorm"
)

// Branding is how the console presents itself: the product name beside the
// logo, the header title, the sign-in page copy, the logo image and theme. An empty
// field means the built-in default, which the UI renders in the viewer's
// language, so a missing row is the stock look.
type Branding struct {
	// ProductName replaces "GPUWorks" beside the logo, on the sign-in page and
	// in the browser tab title.
	ProductName string `json:"product_name,omitempty"`
	// ConsoleTitle replaces the header title, used verbatim.
	ConsoleTitle string `json:"console_title,omitempty"`
	// LoginDescription replaces the sign-in page's product blurb.
	LoginDescription string `json:"login_description,omitempty"`
	// Logo is a base64 data: URL of a PNG, JPEG, WebP or SVG image that
	// replaces the built-in mark.
	Logo string `json:"logo,omitempty"`
	// LogoDark optionally replaces Logo in dark mode.
	LogoDark string `json:"logo_dark,omitempty"`
	// ThemeColor names the console's theme colour, one of the api package's
	// brandingThemeColors. The UI holds the colours themselves.
	ThemeColor string `json:"theme_color,omitempty"`
	// ThemeMode is the platform default for browsers without a local choice.
	// The zero value means light, including on rows saved before this field.
	ThemeMode string `json:"theme_mode,omitempty"`
}

// Branding returns the current branding; a missing or corrupt value, or one
// that cannot be read, is the default (all fields empty).
func (s *Store) Branding() Branding {
	b, _ := s.ReadBranding(context.Background())
	return b
}

// ReadBranding is Branding that returns a read that fails, for a change that
// keeps the fields it does not name: a failed read taken for the default
// would clear them.
func (s *Store) ReadBranding(ctx context.Context) (Branding, error) {
	raw, err := s.LookupSettingContext(ctx, SettingBranding)
	if err != nil {
		return Branding{}, fmt.Errorf("read branding: %w", err)
	}
	b, _ := decodeBranding(raw)
	return b, nil
}

// A corrupt value reads as the default, but needs rewriting even on a reset.
func decodeBranding(raw string) (Branding, bool) {
	var b Branding
	if raw == "" || json.Unmarshal([]byte(raw), &b) == nil {
		return b, true
	}
	return Branding{}, false
}

var ErrDarkLogoRequiresLogo = errors.New("logo_dark requires a custom logo")

// SetBranding replaces the branding.
func (s *Store) SetBranding(b Branding) error {
	if b.Logo == "" && b.LogoDark != "" {
		return ErrDarkLogoRequiresLogo
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return err
	}
	return s.SetSetting(SettingBranding, string(raw))
}

// BrandingPatch leaves nil fields untouched except that changing Logo resets
// an omitted LogoDark. A pointer to "" clears a field.
type BrandingPatch struct {
	ProductName, ConsoleTitle, LoginDescription, Logo, LogoDark, ThemeColor, ThemeMode *string
}

// PatchBrandingAudited merges the requested fields with the current value
// inside the write transaction so concurrent patches keep each other's edits.
func (s *Store) PatchBrandingAudited(ctx context.Context, a Audit, patch BrandingPatch, validateLogo func(field, value string) error) (Branding, error) {
	var b Branding
	err := s.auditedTx(ctx, a, s.withBusinessWriteTx, func(tx *gorm.DB, rec *auditTx) error {
		var row Setting
		if err := tx.First(&row, "key = ?", string(SettingBranding)).Error; err != nil && err != gorm.ErrRecordNotFound {
			return err
		}
		current, valid := decodeBranding(row.Value)
		b = current
		if patch.ProductName != nil {
			b.ProductName = *patch.ProductName
		}
		if patch.ConsoleTitle != nil {
			b.ConsoleTitle = *patch.ConsoleTitle
		}
		if patch.LoginDescription != nil {
			b.LoginDescription = *patch.LoginDescription
		}
		// Check only replacements so previously stored logos can round trip.
		if patch.Logo != nil && *patch.Logo != current.Logo {
			if err := validateLogo("logo", *patch.Logo); err != nil {
				return err
			}
			b.Logo = *patch.Logo
			b.LogoDark = ""
		}
		if patch.LogoDark != nil {
			if *patch.LogoDark != current.LogoDark {
				if err := validateLogo("logo_dark", *patch.LogoDark); err != nil {
					return err
				}
			}
			b.LogoDark = *patch.LogoDark
		}
		if b.Logo == "" && b.LogoDark != "" {
			return ErrDarkLogoRequiresLogo
		}
		if patch.ThemeColor != nil {
			b.ThemeColor = *patch.ThemeColor
		}
		if patch.ThemeMode != nil {
			b.ThemeMode = *patch.ThemeMode
		}
		if valid && b == current {
			rec.unchanged()
			return nil
		}
		raw, err := json.Marshal(b)
		if err != nil {
			return err
		}
		rec.afterCommit(func() {
			if s.Bus != nil {
				s.Bus.PublishChange("setting", string(SettingBranding), "updated")
			}
		})
		if err := saveBusinessSetting(tx, SettingBranding, string(raw)); err != nil {
			return err
		}
		return rec.ok(SettingAuditObject(SettingBranding))
	})
	return b, err
}
