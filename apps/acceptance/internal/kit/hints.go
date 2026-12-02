package kit

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	// The image has no zoneinfo; the page shows times in the console's
	// time zone, so the zone database is compiled in.
	_ "time/tzdata"
)

// Hints are how the console asks a page to look (docs/reference/
// app-format.md "Hint parameters"): lang (zh or en), theme (light or dark)
// and tz (an IANA zone). They are only hints: a page opened without them
// takes the browser's language, the system's colours and UTC. Every link a
// page draws carries them on, so the next page looks the same.
type Hints struct {
	Lang  string
	Theme string
	TZ    string
	Loc   *time.Location
}

var tzPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+\-/]{0,63}$`)

// ReadHints reads the hints of a request: lang from the query, else the
// Accept-Language header; theme and tz only from the query, and only
// values the page can honour.
func ReadHints(r *http.Request) Hints {
	q := r.URL.Query()
	h := Hints{Loc: time.UTC}
	switch q.Get("lang") {
	case "en", "zh":
		h.Lang = q.Get("lang")
	}
	switch q.Get("theme") {
	case "light", "dark":
		h.Theme = q.Get("theme")
	}
	if tz := q.Get("tz"); tz != "" && tzPattern.MatchString(tz) && !strings.Contains(tz, "..") {
		if loc, err := time.LoadLocation(tz); err == nil {
			h.TZ, h.Loc = tz, loc
		}
	}
	return h
}

// Language is the page's language: the hint, else the Accept-Language
// header's choice.
func (h Hints) Language(r *http.Request) string {
	if h.Lang != "" {
		return h.Lang
	}
	return PickLanguage(r.Header.Get("Accept-Language"))
}

// Query is the hints as a query string ("" when none was given), in a
// fixed order.
func (h Hints) Query() string {
	v := url.Values{}
	if h.Lang != "" {
		v.Set("lang", h.Lang)
	}
	if h.Theme != "" {
		v.Set("theme", h.Theme)
	}
	if h.TZ != "" {
		v.Set("tz", h.TZ)
	}
	return v.Encode()
}

// Link is path (relative to base, may carry its own query) with the hints
// appended.
func (h Hints) Link(base, path string) string {
	q := h.Query()
	if q == "" {
		return base + path
	}
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return base + path + sep + q
}

// Time formats t in the hinted zone ("" for the zero time).
func (h Hints) Time(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	loc := h.Loc
	if loc == nil {
		loc = time.UTC
	}
	return t.In(loc).Format("2006-01-02 15:04:05 MST")
}
