package dto

// Branding is how the console presents itself (store.Branding). An empty field
// means the built-in default, which the client renders in its own language.
type Branding struct {
	ProductName      string `json:"product_name"`
	ConsoleTitle     string `json:"console_title"`
	LoginDescription string `json:"login_description"`
	// Logo is a base64 data: URL (PNG, JPEG, WebP or SVG), or empty for the
	// built-in mark.
	Logo string `json:"logo"`
	// LogoDark uses the same format as Logo. Empty means use Logo in both modes.
	LogoDark string `json:"logo_dark"`
	// ThemeColor is one of BrandingOptions.ThemeColors, or empty for the default.
	ThemeColor string `json:"theme_color"`
	// ThemeMode is the platform default, empty for light.
	ThemeMode string `json:"theme_mode"`
}

// BrandingOptions lists the read-only choices of GET /branding/options.
type BrandingOptions struct {
	// ThemeColors are the ids an administrator can choose from, the default
	// first. A write does not take it.
	ThemeColors []string `json:"theme_colors"`
	// ThemeModes lists the available modes, default first. Read-only.
	ThemeModes []string `json:"theme_modes"`
}
