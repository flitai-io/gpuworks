package suiteweb

import (
	"sort"
	"strings"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
)

// messages are every string of the suite pages, in both languages; a test
// holds the templates to them.
var messages = map[string]kit.Text{
	"suites":                 {EN: "Suites", ZH: "套件"},
	"runs_link":              {EN: "Runs", ZH: "运行记录"},
	"new_suite":              {EN: "New suite", ZH: "新建套件"},
	"no_suites":              {EN: "No suite yet. Start one to test many nodes at once.", ZH: "还没有套件。新建一个套件即可一次测试多个节点。"},
	"needs_platform":         {EN: "Suites need the platform: this app runs without it (GPUWORKS_PLATFORM_URL is empty), so it cannot start jobs. Each test still runs on its own with docker compose run --rm <test>.", ZH: "套件需要平台：本应用当前不经平台运行（GPUWORKS_PLATFORM_URL 为空），无法发起任务。每项测试仍可用 docker compose run --rm <测试名> 单独运行。"},
	"platform_error":         {EN: "The platform API did not answer", ZH: "平台 API 没有响应"},
	"presets_error":          {EN: "The edited presets.json could not be used", ZH: "编辑过的 presets.json 无法使用"},
	"suite":                  {EN: "Suite", ZH: "套件"},
	"preset":                 {EN: "Preset", ZH: "预设"},
	"custom":                 {EN: "Custom", ZH: "自定义"},
	"custom_desc":            {EN: "Every test, none selected: tick the ones to run and set their parameters.", ZH: "列出全部测试，默认都不选：勾选要运行的测试并设置参数。"},
	"created":                {EN: "Started", ZH: "开始时间"},
	"created_by":             {EN: "Started by", ZH: "发起人"},
	"finished":               {EN: "Finished", ZH: "结束时间"},
	"status":                 {EN: "Status", ZH: "状态"},
	"nodes":                  {EN: "Nodes", ZH: "节点"},
	"node":                   {EN: "Node", ZH: "节点"},
	"tests":                  {EN: "Tests", ZH: "测试"},
	"test":                   {EN: "Test", ZH: "测试"},
	"step":                   {EN: "Step", ZH: "步骤"},
	"result":                 {EN: "Result", ZH: "结果"},
	"targets":                {EN: "Target nodes", ZH: "目标节点"},
	"targets_hint":           {EN: "Each selected node runs the per-node tests in order on all its idle cards; nodes run in parallel. Cluster tests run afterwards over the nodes that passed what they need.", ZH: "每个选中的节点按顺序在其全部空闲卡上运行逐节点测试，各节点并行。集群测试在之后于满足条件的节点之间运行。"},
	"gpus_idle":              {EN: "idle cards", ZH: "张空闲卡"},
	"offline":                {EN: "offline", ZH: "离线"},
	"no_nodes":               {EN: "No node can run this app's jobs.", ZH: "没有可以运行本应用任务的节点。"},
	"steps":                  {EN: "Tests to run", ZH: "要运行的测试"},
	"include":                {EN: "run", ZH: "运行"},
	"scope_per_node":         {EN: "per node", ZH: "逐节点"},
	"scope_cluster":          {EN: "across nodes", ZH: "跨节点"},
	"stop_on_fail":           {EN: "stop the node's later tests if this fails", ZH: "失败时停止该节点后续测试"},
	"needs":                  {EN: "needs", ZH: "依赖"},
	"busy_wait":              {EN: "Wait for busy cards (minutes)", ZH: "等待被占用的卡（分钟）"},
	"busy_wait_hint":         {EN: "A test whose cards stay busy longer than this is skipped on that node.", ZH: "卡被占用超过此时长的测试，在该节点上跳过。"},
	"start":                  {EN: "Start suite", ZH: "开始套件"},
	"invalid":                {EN: "The suite was not started", ZH: "套件未开始"},
	"cancel":                 {EN: "Cancel suite", ZH: "取消套件"},
	"export_json":            {EN: "Export JSON", ZH: "导出 JSON"},
	"export_html":            {EN: "Printable report", ZH: "可打印报告"},
	"matrix":                 {EN: "Nodes by tests", ZH: "节点 × 测试"},
	"failures":               {EN: "Failures and warnings", ZH: "失败与警告"},
	"no_failures":            {EN: "Nothing failed.", ZH: "没有失败项。"},
	"gpu":                    {EN: "GPU", ZH: "GPU"},
	"check":                  {EN: "Check", ZH: "检查"},
	"measured":               {EN: "Measured", ZH: "测得"},
	"threshold":              {EN: "Threshold", ZH: "阈值"},
	"code":                   {EN: "Code", ZH: "代码"},
	"message":                {EN: "Details", ZH: "详情"},
	"links":                  {EN: "Run", ZH: "运行"},
	"app_run":                {EN: "record", ZH: "记录"},
	"console_run":            {EN: "console & logs", ZH: "控制台与日志"},
	"node_checks":            {EN: "Checks by GPU", ZH: "按 GPU 的检查"},
	"node_level":             {EN: "Node", ZH: "节点级"},
	"no_checks":              {EN: "No checks reported yet.", ZH: "尚无检查结果。"},
	"back_suite":             {EN: "Back to the suite", ZH: "返回套件"},
	"counts":                 {EN: "Summary", ZH: "汇总"},
	"auto_refresh":           {EN: "This page refreshes every 10 seconds while the suite runs.", ZH: "套件运行期间本页每 10 秒刷新一次。"},
	"note":                   {EN: "Note", ZH: "说明"},
	"report_title":           {EN: "Acceptance report", ZH: "验收报告"},
	"generated":              {EN: "Generated", ZH: "生成时间"},
	"cards":                  {EN: "Cards", ZH: "卡"},
	"suite_not_found":        {EN: "Suite not found", ZH: "套件不存在"},
	"status_running":         {EN: "running", ZH: "运行中"},
	"status_cancelling":      {EN: "cancelling", ZH: "取消中"},
	"status_cancelled":       {EN: "cancelled", ZH: "已取消"},
	"status_finished":        {EN: "finished", ZH: "已结束"},
	"st_pass":                {EN: "pass", ZH: "通过"},
	"st_warn":                {EN: "warn", ZH: "警告"},
	"st_fail":                {EN: "fail", ZH: "失败"},
	"st_error":               {EN: "error", ZH: "出错"},
	"st_skip":                {EN: "skip", ZH: "跳过"},
	"st_na":                  {EN: "n/a", ZH: "不适用"},
	"st_cancelled":           {EN: "cancelled", ZH: "已取消"},
	"st_running":             {EN: "running", ZH: "运行中"},
	"st_starting":            {EN: "starting", ZH: "启动中"},
	"st_pending":             {EN: "waiting", ZH: "等待中"},
	"r_NODE_STOPPED":         {EN: "skipped: {step} failed on this node", ZH: "已跳过：本节点上 {step} 失败"},
	"r_NEEDS_NOT_PASSED":     {EN: "skipped: needs {step}, which did not pass", ZH: "已跳过：依赖的 {step} 未通过"},
	"r_VENDOR_UNSUPPORTED":   {EN: "skipped: the test does not run on {vendor} cards", ZH: "已跳过：该测试不支持 {vendor} 卡"},
	"r_CARDS_BUSY_TIMEOUT":   {EN: "skipped: cards stayed busy for {minutes} minutes ({code})", ZH: "已跳过：卡被占用超过 {minutes} 分钟（{code}）"},
	"r_PLATFORM_REFUSED":     {EN: "the platform refused the run: {code}", ZH: "平台拒绝了运行：{code}"},
	"r_TOO_FEW_NODES":        {EN: "skipped: {nodes} node(s) passed what it needs; it needs at least {min}", ZH: "已跳过：满足条件的节点只有 {nodes} 个，至少需要 {min} 个"},
	"r_SUITE_CANCELLED":      {EN: "cancelled with the suite", ZH: "随套件取消"},
	"r_RUN_FAILED":           {EN: "the run failed without a result: {code}", ZH: "运行失败且没有结果：{code}"},
	"r_NOT_APPLICABLE":       {EN: "not applicable here: {code}", ZH: "此处不适用：{code}"},
	"r_RUN_LOST":             {EN: "the run {run} is gone", ZH: "运行 {run} 已不存在"},
	"r_VERDICT_INCONSISTENT": {EN: "the job failed although its result said otherwise", ZH: "任务失败，但其结果给出了不同的结论"},
	"r_NOT_A_PARTICIPANT":    {EN: "not in this cluster run", ZH: "未参与这次跨节点运行"},
	"waiting_busy":           {EN: "cards busy, retrying", ZH: "卡被占用，重试中"},
	"api_note":               {EN: "Other apps read suites at", ZH: "其他应用可读取套件的接口"},
}

// reasonText is a reason code in lang with its params filled in; a code
// the app does not word itself shows as the code.
func reasonText(lang, code string, params map[string]string) string {
	if code == "" {
		return ""
	}
	t, ok := messages["r_"+code]
	if !ok {
		return code
	}
	s := t.In(lang)
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		s = strings.ReplaceAll(s, "{"+k+"}", params[k])
	}
	return s
}
