package appentry

import (
	"net/http"
	"strconv"
)

// The entry's own pages are static and bilingual: an entry port is the
// app's origin, where the console's locale is unknown, and the path entry
// answers before any page of the console loads.
const (
	pageReopen     = "请从控制台重新打开此应用。<br>Please reopen this app from the console."
	pageNoPortApp  = "此端口上没有运行中的应用。<br>No running app on this port."
	pageNoPathApp  = "没有这个应用实例。<br>There is no such app instance."
	pageNotRunning = "此应用实例没有在运行，请在控制台启动后重试。<br>This app instance is not running; start it from the console and try again."
	pageRetry      = "应用所在节点正在重新连接，请稍后重试。<br>The app's node is reconnecting; try again shortly."
	pageBadGate    = "无法连接到应用，请稍后重试。<br>The app cannot be reached; try again shortly."
)

func writePage(w http.ResponseWriter, status int, message string) {
	body := "<!doctype html><html><head><meta charset=\"utf-8\"><title>gpuworks</title></head>" +
		"<body style=\"font-family:sans-serif;margin:3em;line-height:1.6\"><p>" + message + "</p></body></html>\n"
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Length", strconv.Itoa(len(body)))
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}
