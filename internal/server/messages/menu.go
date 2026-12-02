package messages

// Product error codes of console menu management (internal/server/menu,
// internal/server/api/console_menu.go). Every refusal of a menu save names
// the entry it is about ({id}) and, where one field is at fault, the field
// ({field}: "label.en", "target.url", "roles", ...), so the editor shows the
// text beside it.
const (
	// ErrorMenuRevisionConflict: the menu changed since the editor read it
	// (now at {revision}); reload and apply the changes again.
	ErrorMenuRevisionConflict = "MENU_REVISION_CONFLICT"
	// ErrorMenuEntryUnknown: the save names a group or item ({id}) the
	// menu does not have.
	ErrorMenuEntryUnknown = "MENU_ENTRY_UNKNOWN"
	// ErrorMenuEntryInvalid: one field ({field}) of an entry ({id}) is not
	// acceptable: an id outside the custom grammar or given twice, a
	// position out of range, a label too long or missing, or a field only a
	// custom entry has.
	ErrorMenuEntryInvalid = "MENU_ENTRY_INVALID"
	// ErrorMenuGroupUnknown: an item ({id}) is placed in a group ({group})
	// the menu does not have.
	ErrorMenuGroupUnknown = "MENU_GROUP_UNKNOWN"
	// ErrorMenuTargetKindUnknown: a custom item ({id}) has a target kind
	// ({kind}) this server does not know.
	ErrorMenuTargetKindUnknown = "MENU_TARGET_KIND_UNKNOWN"
	// ErrorMenuTargetURLInvalid: an external target ({id}) is not an
	// absolute http or https address.
	ErrorMenuTargetURLInvalid = "MENU_TARGET_URL_INVALID"
	// ErrorMenuTargetPathUnknown: an internal target ({id}) names a path
	// ({path}) that is no console page.
	ErrorMenuTargetPathUnknown = "MENU_TARGET_PATH_UNKNOWN"
	// ErrorMenuIconUnknown: a custom item ({id}) names an icon ({icon})
	// outside the menu's icon set.
	ErrorMenuIconUnknown = "MENU_ICON_UNKNOWN"
	// ErrorMenuRoleNotAllowed: an item ({id}) is shown to a role ({role})
	// its built-in rule does not show it to; menu management can narrow
	// who sees an entry, never widen it.
	ErrorMenuRoleNotAllowed = "MENU_ROLE_NOT_ALLOWED"
	// ErrorMenuSettingsRequired: the save would take Settings, and with it
	// menu management, out of administrators' menu.
	ErrorMenuSettingsRequired = "MENU_SETTINGS_REQUIRED"
	// ErrorMenuLandingInvalid: the landing page ({id}) is no item of the
	// menu that opens a console page.
	ErrorMenuLandingInvalid = "MENU_LANDING_INVALID"
	// ErrorMenuTooManyEntries: the save has more custom groups or items
	// than the menu keeps ({max}).
	ErrorMenuTooManyEntries = "MENU_TOO_MANY_ENTRIES"
)
