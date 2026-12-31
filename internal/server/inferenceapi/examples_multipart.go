package inferenceapi

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// pythonMultipart renders the statements that send request.Form as
// multipart/form-data, one part per field. Every part goes through files=:
// requests encodes a dict given as data= alone as
// application/x-www-form-urlencoded, which a multipart route does not read.
// A text field is the tuple (None, value), a part without a file name; a
// field in uploads opens the file its "@path" value names, as curl -F does.
func pythonMultipart(request ExampleRequest, uploads map[string]bool) []string {
	keys := make([]string, 0, len(request.Form))
	for key := range request.Form {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var opened, parts []string
	for _, key := range keys {
		if !uploads[key] {
			parts = append(parts, fmt.Sprintf("%s: (None, %s),", strconv.Quote(key), strconv.Quote(request.Form[key])))
			continue
		}
		handle := "upload"
		if len(uploads) > 1 {
			handle = fmt.Sprintf("upload_%d", len(opened)+1)
		}
		path := strings.TrimPrefix(request.Form[key], "@")
		opened = append(opened, fmt.Sprintf("open(%s, \"rb\") as %s", strconv.Quote(path), handle))
		parts = append(parts, fmt.Sprintf("%s: %s,", strconv.Quote(key), handle))
	}
	lines := []string{"# files= sends multipart/form-data; (None, value) is a plain form field."}
	indent := ""
	if len(opened) > 0 {
		lines = append(lines, "with "+strings.Join(opened, ", ")+":")
		indent = "    "
	}
	lines = append(lines, indent+"form = {")
	for _, part := range parts {
		lines = append(lines, indent+"    "+part)
	}
	return append(lines, indent+"}",
		fmt.Sprintf("%sresponse = requests.%s(base_url + %s, headers=headers, files=form)", indent, strings.ToLower(request.Method), strconv.Quote(request.Endpoint)))
}
