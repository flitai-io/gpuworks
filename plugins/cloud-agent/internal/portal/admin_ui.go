package portal

import _ "embed"

//go:embed admin.html
var adminHTML string

func AdminUI() string { return adminHTML }
