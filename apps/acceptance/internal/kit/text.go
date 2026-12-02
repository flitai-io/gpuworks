package kit

import (
	"fmt"
	"html/template"
	"strconv"
	"strings"
	"time"
)

// Text is a string in the two languages the viewer speaks.
type Text struct {
	EN string
	ZH string
}

// In returns the text in lang ("en" or "zh").
func (t Text) In(lang string) string {
	if lang == "en" {
		return t.EN
	}
	return t.ZH
}

// PickLanguage chooses "en" or "zh" from an Accept-Language header: the
// supported language with the highest weight, Chinese when neither is asked
// for.
func PickLanguage(header string) string {
	best, bestQ := "zh", -1.0
	for _, part := range strings.Split(header, ",") {
		tag, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		q := 1.0
		if v, ok := strings.CutPrefix(strings.TrimSpace(params), "q="); ok {
			if f, err := strconv.ParseFloat(v, 64); err == nil {
				q = f
			}
		}
		tag = strings.ToLower(strings.TrimSpace(tag))
		var lang string
		switch {
		case tag == "en" || strings.HasPrefix(tag, "en-"):
			lang = "en"
		case tag == "zh" || strings.HasPrefix(tag, "zh-"):
			lang = "zh"
		default:
			continue
		}
		if q > bestQ {
			best, bestQ = lang, q
		}
	}
	return best
}

// sharedMessages are the viewer's own strings; an app adds its own.
var sharedMessages = map[string]Text{
	"runs":             {"Runs", "运行记录"},
	"empty":            {"No runs yet. Run a job and its record appears here.", "还没有运行记录。运行任务后，记录会出现在这里。"},
	"kind":             {"Test", "测试项"},
	"all":              {"All", "全部"},
	"started":          {"Started", "开始时间"},
	"duration":         {"Duration", "时长"},
	"status":           {"Status", "状态"},
	"gpus":             {"GPUs", "GPU 数"},
	"failures":         {"Failures", "失败数"},
	"result":           {"Result", "结果"},
	"run":              {"Run", "运行"},
	"back":             {"All runs", "全部运行记录"},
	"log":              {"Output (last lines)", "输出（最后几行）"},
	"no_log":           {"No output.", "没有输出。"},
	"unfinished":       {"No result yet: the run is still going, or it stopped before it could write one.", "还没有结果：运行尚未结束，或在写出结果前就停止了。"},
	"reason":           {"Reason", "原因"},
	"message":          {"Message", "说明"},
	"parameters":       {"Parameters", "参数"},
	"backend":          {"Backend", "后端"},
	"tool_exit":        {"Tool exit code", "工具退出码"},
	"json":             {"JSON", "JSON"},
	"status_passed":    {"Passed", "通过"},
	"status_failed":    {"Failed", "失败"},
	"status_cancelled": {"Cancelled", "已取消"},
	"status_error":     {"Error", "出错"},
	"status_running":   {"No result", "无结果"},
	"yes":              {"yes", "是"},
	"no":               {"no", "否"},
	"unknown":          {"unknown", "未知"},
}

// messages are the shared strings in lang with each later set merged over
// them.
func messages(lang string, more ...map[string]Text) map[string]string {
	out := make(map[string]string, len(sharedMessages))
	for _, set := range append([]map[string]Text{sharedMessages}, more...) {
		for k, t := range set {
			out[k] = t.In(lang)
		}
	}
	return out
}

// statusClasses are the CSS classes of the statuses; anything else gets
// the neutral one, so a record can never put its own text into a class.
var statusClasses = map[Status]string{
	StatusPassed:    "s-passed",
	StatusFailed:    "s-failed",
	StatusCancelled: "s-cancelled",
	StatusError:     "s-error",
}

func templateFuncs() template.FuncMap {
	return template.FuncMap{
		"utc": func(t time.Time) string {
			if t.IsZero() {
				return ""
			}
			return t.UTC().Format("2006-01-02 15:04:05Z")
		},
		"seconds": FormatSeconds,
		"statusClass": func(s Status) string {
			if c, ok := statusClasses[s]; ok {
				return c
			}
			return "s-none"
		},
		"statusText": func(t map[string]string, s Status) string {
			if v, ok := t["status_"+string(s)]; ok && s != "" {
				return v
			}
			return string(s)
		},
		"fixed": func(digits int, f float64) string { return strconv.FormatFloat(f, 'f', digits, 64) },
		"bytes": FormatBytes,
		"deref": func(f *float64) float64 {
			if f == nil {
				return 0
			}
			return *f
		},
		"checkClass": CheckClass,
		"metric":     MetricText,
		"textIn": func(lang string, en, zh string) string {
			if lang == "zh" && zh != "" {
				return zh
			}
			return en
		},
		"deref64": func(n *int64) int64 {
			if n == nil {
				return 0
			}
			return *n
		},
	}
}

// checkClasses are the CSS classes of check statuses and suite outcomes;
// anything else gets the neutral one.
var checkClasses = map[string]string{
	"pass": "s-pass", "warn": "s-warn", "fail": "s-fail", "skip": "s-skip", "na": "s-na",
	"error": "s-error", "cancelled": "s-cancelled", "running": "s-running", "starting": "s-starting", "pending": "s-pending",
	"finished": "s-pass", "cancelling": "s-warn",
}

// CheckClass is the CSS class of a check status or suite outcome.
func CheckClass(status string) string {
	if c, ok := checkClasses[status]; ok {
		return c
	}
	return "s-none"
}

// MetricText shows a metric value with up to two decimals and its unit.
func MetricText(value float64, unit string) string {
	s := strconv.FormatFloat(value, 'f', 2, 64)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	if unit != "" {
		s += " " + unit
	}
	return s
}

// FormatSeconds shows a duration as 1h02m03s, 2m05s or 4.2s.
func FormatSeconds(s float64) string {
	if s < 60 {
		return strconv.FormatFloat(s, 'f', 1, 64) + "s"
	}
	d := time.Duration(s * float64(time.Second)).Round(time.Second)
	h, m, sec := int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60
	if h > 0 {
		return fmt.Sprintf("%dh%02dm%02ds", h, m, sec)
	}
	return fmt.Sprintf("%dm%02ds", m, sec)
}

// FormatBytes shows a byte count in binary units, as nccl-tests reads them
// (8 B, 512 KiB, 128 MiB, 2 GiB).
func FormatBytes(n int64) string {
	units := []string{"B", "KiB", "MiB", "GiB", "TiB"}
	f := float64(n)
	i := 0
	for f >= 1024 && i < len(units)-1 {
		f /= 1024
		i++
	}
	if f == float64(int64(f)) {
		return strconv.FormatInt(int64(f), 10) + " " + units[i]
	}
	return strconv.FormatFloat(f, 'f', 1, 64) + " " + units[i]
}
