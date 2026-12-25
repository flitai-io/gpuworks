package accounts

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"gpuworks.ai/gpuworks/internal/server/displayname"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Origin is where an HTTP request that reached a module came from: its request
// id, the client address resolved under the server's trusted proxy rules, the
// socket peer address when different, and the request's audit mark.
type Origin struct {
	RequestID, ClientAddr, PeerAddr string
	// Mark is the request's audit mark, made by the core; a module leaves it
	// nil.
	Mark interface{ Recorded() bool }
}

// ForRequest is a's view for one request: its changes and refusals are recorded
// with where the request came from, and its audit events count as the request's
// report so the core adds no route-level ok beside them. Order with In does not
// matter.
func (a *Accounts) ForRequest(o Origin) *Accounts {
	st := a.st
	if st != nil {
		st = st.As(a.owner, o)
	}
	return &Accounts{owner: a.owner, r: a.r, st: st, origin: o}
}

// unlinkedSignInRefusalCode reports the refusal code recorded for an unlinked
// sign-in when creating the account was refused for a business reason (ADR
// 0104 decision 4). Database and unknown-outcome errors are not recorded here.
func unlinkedSignInRefusalCode(err error) (string, bool) {
	var pe *messages.ProductError
	if !errors.As(err, &pe) {
		return "", false
	}
	switch pe.Code() {
	case messages.ErrorTenantDisabled, messages.ErrorIdentityUsernameTaken, messages.ErrorTenantNotFound:
		return pe.Code(), true
	}
	return "", false
}

// validProfile checks p and answers it with its display name as it is
// stored (displayname.Clean).
func validProfile(p Profile) (Profile, error) {
	if u := strings.TrimSpace(p.Username); u == "" || u != p.Username || utf8.RuneCountInString(u) > 64 {
		return Profile{}, messages.NewProductError(messages.ErrorExternalIdentityInvalid, "a profile needs a username of 1-64 characters without surrounding spaces", nil)
	}
	if utf8.RuneCountInString(p.Email) > 254 {
		return Profile{}, messages.NewProductError(messages.ErrorExternalIdentityInvalid, "the profile's email is too long", nil)
	}
	if !plainText(p.Username, true) {
		return Profile{}, messages.NewProductError(messages.ErrorExternalIdentityInvalid,
			"a profile's username must be valid text without control or invisible characters", nil)
	}
	if !plainText(p.Email, false) {
		return Profile{}, messages.NewProductError(messages.ErrorExternalIdentityInvalid,
			"a profile's email must be valid text without control characters", nil)
	}
	display, err := displayname.Clean(p.DisplayName)
	if err != nil {
		return Profile{}, messages.NewProductError(messages.ErrorExternalIdentityInvalid,
			fmt.Sprintf("a profile's display name must be valid text of at most %d characters without control characters", displayname.MaxRunes), nil)
	}
	p.DisplayName = display
	return p, nil
}

// plainText applies the character rules of every text field the console
// accepts (deployment.TextFieldError: valid UTF-8, no control characters).
// For a username it refuses invisible format characters too (zero-width
// spaces and joiners, direction marks), so a connector cannot create an
// account whose name looks like another's in the user list. A display name
// keeps them (package displayname): they are how combined emoji and some
// scripts (a Persian name's zero-width non-joiner) are written, and
// refusing them would keep those people from ever signing in.
func plainText(v string, username bool) bool {
	if !utf8.ValidString(v) {
		return false
	}
	for _, r := range v {
		if unicode.IsControl(r) || (username && unicode.Is(unicode.Cf, r)) {
			return false
		}
	}
	return true
}
