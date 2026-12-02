package apps

import (
	"net/url"

	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// resultURL is where the console opens the page that shows one run, when
// the run's job names one (x-gpuworks.job.result_page) and its app's
// resident service still declares that page with its run parameter:
// /apps/open/<instance name>/<page>?<param>=<run id>, the run ID being the
// GPUWORKS_JOB_RUN_ID the job saw. "" otherwise: the console then opens
// the instance. It reads the app's current file, so a page the app no
// longer declares is not offered.
func (s *Service) resultURL(run approw.JobRun, n *names) string {
	inst, ok := n.instance(run.InstanceID)
	if !ok {
		return ""
	}
	_, spec, err := s.installed(run.App)
	if err != nil {
		return ""
	}
	svc, ok := spec.Service(run.Job)
	if !ok || svc.Job == nil || svc.Job.ResultPage == "" {
		return ""
	}
	res := spec.Resident()
	if res == nil {
		return ""
	}
	page, ok := res.Web.Page(svc.Job.ResultPage)
	if !ok {
		return ""
	}
	param, ok := page.RunParam()
	if !ok {
		return ""
	}
	return OpenPath(inst.Name, page.Key) + "?" + url.Values{param: {run.ID}}.Encode()
}

// instance reads an instance a listing names once.
func (n *names) instance(id string) (approw.Instance, bool) {
	if got, ok := n.instances[id]; ok {
		return got, got.ID != ""
	}
	if n.instances == nil {
		n.instances = map[string]approw.Instance{}
	}
	inst, err := n.store.AppInstanceByID(id)
	if err != nil {
		inst = approw.Instance{}
	}
	n.instances[id] = inst
	return inst, inst.ID != ""
}
