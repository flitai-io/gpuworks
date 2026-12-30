package portgateway

import (
	"fmt"
	"net/http"
)

// page is what the gateway itself says, to a browser that may speak either
// language and has no console to translate for it.
type page struct{ en, zh string }

var (
	pageNotFound       = page{"This address has no open port. The container may be stopped, or the port was removed.", "这个地址没有打开的端口。容器可能已停止，或端口已取消。"}
	pageSignIn         = page{"This port is private. Sign in to the console and open it from the container's page.", "这个端口仅自己可见。请登录控制台，从容器页面打开。"}
	pagePassword       = page{"This port asks for a password. Whoever gave you the address knows it.", "这个端口需要密码。请向给你地址的人询问。"}
	pageWrongPassword  = page{"The password is not right.", "密码不正确。"}
	pageTooManyGuesses = page{"Too many wrong passwords. Try again in a minute.", "密码错误次数过多，请一分钟后再试。"}
	pageNothingListens = page{"The container is running, but nothing listens on this port yet. Reload once the program has started.", "容器在运行，但这个端口上还没有程序在监听。程序启动后刷新页面。"}
	pageNotReached     = page{"The container did not answer.", "容器没有响应。"}
	pageRetry          = page{"The container cannot be reached for a moment. Reload in a few seconds.", "暂时无法连接容器，请几秒后刷新。"}
	pageBusy           = page{"Too many connections to this container are open.", "这个容器打开的连接过多。"}
)

func writePage(w http.ResponseWriter, status int, p page) { writePageWith(w, status, p, "") }

// writePasswordPage says p and asks for the port's password.
func writePasswordPage(w http.ResponseWriter, status int, p page) {
	writePageWith(w, status, p, `<form method="post" action="`+EnterPath+`"><input type="password" name="`+passwordField+`" aria-label="Password 密码" autocomplete="current-password" required autofocus `+
		`style="font:inherit;padding:.3em .5em"> <button style="font:inherit;padding:.3em 1em">Open 打开</button></form>`)
}

func writePageWith(w http.ResponseWriter, status int, p page, form string) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	if status == http.StatusServiceUnavailable {
		h.Set("Retry-After", "2")
	}
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>GPUWorks</title>`+
		`<body style="font:16px/1.6 system-ui;max-width:36em;margin:20vh auto;padding:0 1em"><p>%s</p><p lang="zh">%s</p>%s`, p.en, p.zh, form)
}
