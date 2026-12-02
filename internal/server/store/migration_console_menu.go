package store

import "gorm.io/gorm"

// addConsoleMenu creates the tables of the console menu's customization
// (entities_menu.go). They start empty: an empty customization is the
// built-in menu.
func addConsoleMenu(db *gorm.DB) error {
	return db.AutoMigrate(&MenuState{}, &MenuGroupOverride{}, &MenuItemOverride{}, &MenuItemRole{})
}
