package appspec

import (
	"bytes"
	"errors"
	"io"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

var nameRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)

// refusedTopLevel explains the compose top-level keys the format does not
// take; any other key is refused with a generic reason.
var refusedTopLevel = map[string]string{
	"version":  "obsolete in compose; remove it",
	"volumes":  "the platform provides the data directories; bind ${GPUWORKS_APP_DATA:-...} or ${GPUWORKS_INSTANCE_DATA:-...} in a service's volumes",
	"networks": "apps run in the host network on the platform; it sets the network",
	"configs":  "not supported; put files in the app's data directory",
	"secrets":  "not supported; the platform injects the gateway key",
	"include":  "an app is one self-contained file",
}

// parser holds the problems of one pass and the variable references found,
// checked across services once every service is read.
type parser struct {
	problems
	refs []reference
	// volumes is set when a service lists volumes, read or not: data is
	// then expected, whatever is wrong with a volume.
	volumes bool
	// resultPages are the jobs' result_page references, checked once every
	// service is read (the resident service may come after the job).
	resultPages []resultPageRef
	// vendors are the vendor names jobs' gpus.vendors list, checked by Lint
	// against the vendors its caller knows.
	vendors []vendorRef
	// sources are the entries of image_sources, checked by Lint against
	// the services' images.
	sources []sourceRef
}

// sourceRef is one entry of image_sources, where it is written.
type sourceRef struct {
	node *yaml.Node
	path string
	ref  string
}

// vendorRef is one name of a job's gpus.vendors, where it is written.
type vendorRef struct {
	node   *yaml.Node
	path   string
	vendor string
}

// Lint is Parse with the vendor names of jobs' gpus.vendors checked against
// known, the accelerator vendors the platform defines
// (accelerator.KnownVendors, which this leaf package does not import): the
// check gpuworks app lint, an import and its preview all make. Parse alone
// takes any well-formed vendor name.
func Lint(data []byte, known []string) (*Spec, []Problem) {
	p := &parser{}
	spec := p.parse(data)
	list := strings.Join(known, ", ")
	for _, v := range p.vendors {
		if !slices.Contains(known, v.vendor) {
			p.add(v.node, v.path, CodeGPUsVendor, strconv.Quote(v.vendor)+" is not an accelerator vendor ("+list+")",
				"vendor", v.vendor, "reason", "unknown", "known", list)
		}
	}
	if spec != nil {
		p.checkImageSources(spec)
	}
	if len(p.items) > 0 {
		return nil, p.sorted()
	}
	return spec, nil
}

// resultPageRef is a job's x-gpuworks.job.result_page, where it is written.
type resultPageRef struct {
	node      *yaml.Node
	path      string
	job, page string
}

// Parse decodes and validates one compose file. It reports every problem it
// finds, in document order, not just the first; the Spec is nil exactly when
// there is a problem. Every key outside the accepted subset is refused with
// its reason, so a setting cannot be silently dropped.
func Parse(data []byte) (*Spec, []Problem) {
	p := &parser{}
	spec := p.parse(data)
	if len(p.items) > 0 {
		return nil, p.sorted()
	}
	return spec, nil
}

func (p *parser) parse(data []byte) *Spec {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); errors.Is(err, io.EOF) {
		p.add(nil, "", CodeFileEmpty, "the file is empty")
		return nil
	} else if err != nil {
		// The parser's report is the only description there is; it is
		// passed on as a parameter, never interpreted.
		p.add(nil, "", CodeYAMLInvalid, "not valid YAML: "+err.Error(), "detail", err.Error())
		return nil
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		p.add(&extra, "", CodeMultipleDocuments, "the file holds more than one YAML document")
		return nil
	}
	if len(doc.Content) != 1 {
		p.add(nil, "", CodeFileEmpty, "the file is empty")
		return nil
	}
	root := doc.Content[0]
	top, ok := p.mapping(root, "")
	if !ok {
		return nil
	}
	spec := &Spec{}
	var services, meta *yaml.Node
	var hasName bool
	for _, kv := range top {
		switch kv.key {
		case "name":
			hasName = true
			if name, ok := p.scalar(kv.value, kv.path); ok {
				if !nameRE.MatchString(name) {
					p.add(kv.value, kv.path, CodeNameInvalid, strconv.Quote(name)+" must match [a-z][a-z0-9-]{0,39}", "name", name)
				}
				spec.Name = name
			}
		case "services":
			services = kv.value
		case "x-gpuworks":
			meta = kv.value
		default:
			p.refuse(kv, refusedTopLevel, "only name, services and x-gpuworks are allowed at the top level")
		}
	}
	if !hasName {
		p.required(root, "", "name")
	}
	if meta == nil {
		p.required(root, "", "x-gpuworks")
	} else {
		p.parseMeta(spec, meta)
	}
	if services == nil {
		p.add(root, "services", CodeServicesMissing, "services is required and holds at least one service")
		return spec
	}
	p.parseServices(spec, services)
	p.checkResultPages(spec)
	p.checkData(spec, meta)
	p.checkPlatformDefaults()
	return spec
}

// refuse reports a compose key the format does not take, with its reason.
func (p *parser) refuse(kv keyValue, reasons map[string]string, fallback string) {
	reason, ok := reasons[kv.key]
	if !ok {
		reason = "not supported (" + fallback + ")"
	}
	p.add(kv.knode, kv.path, CodeKeyUnsupported, kv.key+": "+reason, "key", kv.key)
}

func (p *parser) parseMeta(spec *Spec, n *yaml.Node) {
	const path = "x-gpuworks"
	kvs, ok := p.mapping(n, path)
	if !ok {
		return
	}
	var hasSchema, hasTitle, hasDescription bool
	for _, kv := range kvs {
		switch kv.key {
		case "schema":
			hasSchema = true
			raw, ok := p.scalar(kv.value, kv.path)
			if !ok {
				continue
			}
			if v, err := strconv.Atoi(raw); err != nil || v != SchemaVersion || kv.value.Tag != "!!int" {
				p.add(kv.value, kv.path, CodeSchemaUnsupported,
					"schema "+strconv.Quote(raw)+" is not supported (this version reads "+strconv.Itoa(SchemaVersion)+")",
					"schema", raw, "want", strconv.Itoa(SchemaVersion))
				continue
			}
			spec.Schema = SchemaVersion
		case "title":
			hasTitle = true
			spec.Title, _ = p.text(kv.value, kv.path)
		case "description":
			hasDescription = true
			spec.Description, _ = p.text(kv.value, kv.path)
		case "image_sources":
			if refs, ok := p.stringList(kv.value, kv.path); ok {
				for i, ref := range refs {
					p.checkImage(kv.value.Content[i], index(kv.path, i), ref)
					p.sources = append(p.sources, sourceRef{node: kv.value.Content[i], path: index(kv.path, i), ref: ref})
				}
				spec.ImageSources = refs
			}
		case "data":
			spec.Data = p.parseData(kv)
		case "version":
			spec.Version = p.parseVersion(kv)
		case "requires":
			spec.Requires = p.parseRequires(kv)
		default:
			p.unknownKey(kv, "schema, title, description, version, requires, image_sources, data")
		}
	}
	for _, f := range []struct {
		name string
		has  bool
	}{{"schema", hasSchema}, {"title", hasTitle}, {"description", hasDescription}} {
		if !f.has {
			p.required(n, path, f.name)
		}
	}
}

func (p *parser) parseData(kv keyValue) *Data {
	kvs, ok := p.mapping(kv.value, kv.path)
	if !ok {
		return nil
	}
	d := &Data{Downgrade: DowngradeAllowed}
	hasPrefer := false
	for _, f := range kvs {
		switch f.key {
		case "prefer":
			hasPrefer = true
			v, ok := p.scalar(f.value, f.path)
			if ok && v != DataPreferShared && v != DataPreferLocal {
				p.add(f.value, f.path, CodeDataPrefer, "prefer "+strconv.Quote(v)+" must be shared or local", "prefer", v)
			}
			d.Prefer = v
		case "allow_local":
			d.AllowLocal, _ = p.boolean(f.value, f.path)
		case "downgrade":
			d.Downgrade = p.parseDowngrade(f.value, f.path)
		case "shared_across_versions":
			d.SharedAcrossVersions, _ = p.boolean(f.value, f.path)
		default:
			p.unknownKey(f, "prefer, allow_local, downgrade, shared_across_versions")
		}
	}
	if !hasPrefer {
		p.required(kv.value, kv.path, "prefer")
	}
	return d
}

// checkImage refuses a reference that is empty or holds whitespace.
func (p *parser) checkImage(n *yaml.Node, path, ref string) {
	if strings.TrimSpace(ref) == "" || strings.ContainsAny(ref, " \t\n") {
		p.add(n, path, CodeImageInvalid, "image reference "+strconv.Quote(ref)+" is empty or holds whitespace", "image", ref)
	}
}

func (p *parser) parseServices(spec *Spec, n *yaml.Node) {
	kvs, ok := p.mapping(n, "services")
	if !ok {
		return
	}
	if len(kvs) == 0 {
		p.add(n, "services", CodeServicesMissing, "services is required and holds at least one service")
		return
	}
	resident := ""
	for _, kv := range kvs {
		if !nameRE.MatchString(kv.key) {
			p.add(kv.knode, kv.path, CodeServiceNameInvalid, "service name "+strconv.Quote(kv.key)+" must match [a-z][a-z0-9-]{0,39}", "service", kv.key)
		}
		d := p.parseService(kv)
		if d == nil {
			continue
		}
		if !d.job {
			if resident != "" {
				p.add(kv.knode, kv.path, CodeResidentExtra,
					"a second resident service is not supported yet ("+resident+" is the resident one); make it a job with profiles and x-gpuworks.job, or move it into another app",
					"service", kv.key, "first", resident)
			} else {
				resident = kv.key
			}
		}
		spec.Services = append(spec.Services, d.svc)
	}
}

// checkResultPages checks each job's result_page against the resident
// service's web.pages: it names one of them, and that page takes exactly one
// parameter, a required string, which the platform fills with the run's ID.
func (p *parser) checkResultPages(spec *Spec) {
	var web *Web
	if res := spec.Resident(); res != nil {
		web = res.Web
	}
	for _, ref := range p.resultPages {
		page, ok := web.Page(ref.page)
		if !ok {
			p.add(ref.node, ref.path, CodeResultPageUnknown,
				"result_page "+strconv.Quote(ref.page)+" is not a page of the resident service's x-gpuworks.web.pages",
				"job", ref.job, "page", ref.page)
			continue
		}
		if _, ok := page.RunParam(); !ok {
			p.add(ref.node, ref.path, CodeResultPageParams,
				"page "+ref.page+" must take exactly one parameter, a required string, for the run's ID",
				"job", ref.job, "page", ref.page)
		}
	}
}

// checkData requires x-gpuworks.data exactly when a volume binds a data
// directory.
func (p *parser) checkData(spec *Spec, meta *yaml.Node) {
	binds := p.volumes
	switch {
	case binds && spec.Data == nil && meta != nil:
		p.add(meta, "x-gpuworks.data", CodeDataMissing, "volumes bind a data directory, so x-gpuworks.data must say where the data lives")
	case !binds && spec.Data != nil:
		p.add(meta, "x-gpuworks.data", CodeDataUnused, "x-gpuworks.data asks for a storage but no volume binds ${GPUWORKS_APP_DATA:-...} or ${GPUWORKS_INSTANCE_DATA:-...}")
	}
}

// checkPlatformDefaults requires every reference to one platform or rank variable to
// carry the same default: plain compose substitutes each default where it is
// written, so two defaults would run the app with two values (a web port in
// the command and another in ports, say).
func (p *parser) checkPlatformDefaults() {
	refs := append([]reference(nil), p.refs...)
	sort.SliceStable(refs, func(i, j int) bool {
		if refs[i].node.Line != refs[j].node.Line {
			return refs[i].node.Line < refs[j].node.Line
		}
		return refs[i].node.Column < refs[j].node.Column
	})
	first := map[string]reference{}
	for _, r := range refs {
		if !(isPlatformVariable(r.seg.name) || isRankVariable(r.seg.name)) || !r.seg.hasDefault {
			continue
		}
		f, ok := first[r.seg.name]
		if !ok {
			first[r.seg.name] = r
			continue
		}
		if f.seg.def != r.seg.def {
			p.add(r.node, r.path, CodePlatformDefaultDiffers,
				"${"+r.seg.name+"} defaults to "+strconv.Quote(r.seg.def)+" here but to "+strconv.Quote(f.seg.def)+" at "+f.path+"; use one default",
				"variable", r.seg.name, "first", f.seg.def, "written", r.seg.def)
		}
	}
}
