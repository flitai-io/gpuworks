package inferenceapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

func renderPython(example Example, model string, definition Definition, at exampleAddress, uploads map[string]bool, audioFiles json.RawMessage, audioOutput string) string {
	request := example.Request
	if request.ContentType == "" {
		return strings.Join([]string{
			"import os", "import websocket", "",
			fmt.Sprintf("url = %s + %s", at.pythonWS, strconv.Quote(request.Endpoint+"?model="+modelQuery(model))),
			"ws = websocket.create_connection(url, header=[f\"Authorization: Bearer {os.environ['GPUWORKS_API_KEY']}\"])",
			"print(ws.recv())", "ws.close()",
		}, "\n")
	}
	var lines []string
	if bytes.Contains(request.Body, []byte(exampleWAVDataURL)) {
		lines = append(lines, strings.TrimSuffix(placeholderWAVComment, "\n"))
	}
	if len(audioFiles) > 0 {
		lines = append(lines, "import base64")
	}
	lines = append(lines, "import os")
	if len(audioFiles) == 0 {
		lines = append(lines, "import requests")
	}
	lines = append(lines, "", "base_url = "+at.pythonHTTP, "headers = {\"Authorization\": f\"Bearer {os.environ['GPUWORKS_API_KEY']}\"}")
	if audioOutput != "" {
		lines = append(lines, "output = "+strconv.Quote(audioOutput), "if os.path.lexists(output):",
			`    raise SystemExit(f"{output} already exists. Choose a different output file.")`)
	}
	if request.ContentType == "application/json" {
		var pretty bytes.Buffer
		if err := json.Indent(&pretty, request.Body, "", "    "); err != nil {
			pretty.Write(request.Body)
		}
		lines = append(lines, "payload = "+pythonLiteral(pretty.Bytes()))
		if len(audioFiles) > 0 {
			lines = append(lines, "audio_files = "+string(audioFiles), exampleAudioEncoding, "", "import requests")
		}
		lines = append(lines, fmt.Sprintf("response = requests.%s(base_url + %s, headers=headers, json=payload)", strings.ToLower(request.Method), strconv.Quote(request.Endpoint)))
	} else {
		lines = append(lines, pythonMultipart(request, uploads)...)
	}
	if audioOutput != "" {
		lines = append(lines, "if not 200 <= response.status_code < 300:",
			`    raise SystemExit(f"HTTP {response.status_code}: {response.text}")`)
	} else {
		lines = append(lines, "response.raise_for_status()")
	}
	if len(example.FollowUps) == 0 {
		switch definition.Response {
		case ResponseSSE:
			lines = append(lines, "for line in response.iter_lines():", "    if line:", "        print(line.decode())")
		case ResponseAudio:
			lines = append(lines, `with open(output, "xb") as audio:`, "    audio.write(response.content)", `print(f"Saved {output}")`)
		default:
			lines = append(lines, "print(response.json())")
		}
		return strings.Join(lines, "\n")
	}
	lines = append(lines, "job = response.json()", "job_id = job[\"id\"]")
	poll := strings.ReplaceAll(example.FollowUps[0].Endpoint, "{id}", "{job_id}")
	content := strings.ReplaceAll(example.FollowUps[1].Endpoint, "{id}", "{job_id}")
	lines = append(lines,
		fmt.Sprintf("status = requests.get(base_url + f%s, headers=headers, params={\"model\": %s})", strconv.Quote(poll), strconv.Quote(model)),
		"status.raise_for_status()", "print(status.json())",
		fmt.Sprintf("content = requests.get(base_url + f%s, headers=headers, params={\"model\": %s})", strconv.Quote(content), strconv.Quote(model)),
		"content.raise_for_status()", "open(\"result.mp4\", \"wb\").write(content.content)",
	)
	return strings.Join(lines, "\n")
}

// pythonLiteral rewrites a JSON document as the Python literal of the same
// value. Objects, arrays, numbers and strings with their escapes read the same
// in both, as this package encodes them; only true, false and null differ:
// Python spells them True, False and None, and a snippet that keeps the JSON
// spelling stops at NameError before it sends anything. The words are left
// alone inside a string.
func pythonLiteral(document []byte) string {
	var out strings.Builder
	out.Grow(len(document))
	inString := false
	for index := 0; index < len(document); index++ {
		char := document[index]
		if inString {
			out.WriteByte(char)
			switch char {
			case '\\':
				// What follows is escaped, a quote included: copy it unread.
				if index+1 < len(document) {
					index++
					out.WriteByte(document[index])
				}
			case '"':
				inString = false
			}
			continue
		}
		rest := document[index:]
		switch {
		case char == '"':
			inString = true
			out.WriteByte(char)
		case bytes.HasPrefix(rest, []byte("true")):
			out.WriteString("True")
			index += len("true") - 1
		case bytes.HasPrefix(rest, []byte("false")):
			out.WriteString("False")
			index += len("false") - 1
		case bytes.HasPrefix(rest, []byte("null")):
			out.WriteString("None")
			index += len("null") - 1
		default:
			out.WriteByte(char)
		}
	}
	return out.String()
}

// pythonMultipart renders the statements that send a multipart/form-data
// request, one part per form field. Every part goes through files=, because
// requests sends a dict given as data= alone as
// application/x-www-form-urlencoded: the gateway finds no model in such a
// body, and an engine's multipart route does not read it as a form. A text
// field is the tuple (None, value); fields marked for upload open the file
// named by their "@path" value, as in curl -F.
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
		path := strings.TrimPrefix(request.Form[key], "@")
		handle := "upload"
		if len(uploads) > 1 {
			handle = fmt.Sprintf("upload_%d", len(opened)+1)
		}
		opened = append(opened, fmt.Sprintf("open(%s, \"rb\") as %s", strconv.Quote(path), handle))
		parts = append(parts, fmt.Sprintf("%s: %s,", strconv.Quote(key), handle))
	}
	lines := []string{"# files= makes requests send multipart/form-data; (None, value) is a plain form field."}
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
