// Command template-builder creates only a new pinned template through public
// CubeAPI. A submitted/unknown build is never blindly replayed.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	sdk "github.com/tencentcloud/CubeSandbox/sdk/go"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

type receipt struct {
	Phase      string `json:"phase"`
	TemplateID string `json:"template_id,omitempty"`
	JobID      string `json:"job_id,omitempty"`
	Name       string `json:"name"`
	Image      string `json:"image"`
	Error      string `json:"error,omitempty"`
}

func save(path string, r receipt) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	temporary := path + ".tmp"
	f, err := os.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(temporary, path); err != nil {
		return err
	}
	directory, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}
func run() error {
	config := flag.String("config", "", "private Cube SDK config file")
	state := flag.String("state", "", "task-owned build receipt")
	image := flag.String("image", "", "exact new image digest reference")
	name := flag.String("name", "cloud-hermes-offline", "unique new template alias")
	action := flag.String("action", "status", "build or status")
	flag.Parse()
	if *config == "" || !filepath.IsAbs(*state) || filepath.Clean(*state) == "/" {
		return errors.New("private config and absolute build receipt path required")
	}
	raw, err := os.ReadFile(*config)
	if err != nil {
		return err
	}
	var cfg struct {
		Cube sdk.Config `json:"cube"`
	}
	if err = json.Unmarshal(raw, &cfg); err != nil {
		return err
	}
	client := sdk.NewClient(cfg.Cube)
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var r receipt
	raw, err = os.ReadFile(*state)
	if err == nil {
		if err = json.Unmarshal(raw, &r); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	switch *action {
	case "build":
		if r.Phase != "" {
			return errors.New("build receipt already exists; reconcile it instead of submitting again")
		}
		if !regexp.MustCompile(`^127\.0\.0\.1:5001/cloud-hermes@sha256:[0-9a-f]{64}$`).MatchString(*image) || !regexp.MustCompile(`^cloud-hermes-[a-z0-9-]{1,48}$`).MatchString(*name) {
			return errors.New("new owned image digest and alias required")
		}
		r = receipt{Phase: "submitting", Name: *name, Image: *image}
		if err = save(*state, r); err != nil {
			return err
		}
		cpu, memory := uint32(2000), uint32(2048)
		probe := uint16(49983)
		job, e := client.BuildTemplate(ctx, sdk.BuildTemplateOptions{Image: *image, Name: *name, CPU: &cpu, Memory: &memory, WritableLayerSize: "2G", ExposedPorts: []uint16{8642, 49983}, Command: []string{"/usr/bin/envd"}, Args: []string{"-port", "49983", "-isnotfc"}, ProbePort: &probe, ProbePath: "/health", User: "root", AllowOut: []string{"0.0.0.0/0"}})
		if e != nil {
			r.Phase = "unknown"
			_ = save(*state, r)
			if err = os.WriteFile(*state+".request-error", []byte(e.Error()), 0600); err != nil {
				return err
			}
			return errors.New("template build outcome unknown; retain receipt and inspect public template list")
		}
		r.Phase = job.Status
		r.TemplateID = job.TemplateID
		r.JobID = job.JobID
		if err = save(*state, r); err != nil {
			return err
		}
	case "status":
		if r.TemplateID == "" {
			return errors.New("no known template ID; reconcile by exact recorded alias before any resubmission")
		}
		// A definition does not exist until the asynchronous image job finishes.
		// Poll the returned job, not GetTemplate, while the build is pending.
		if r.JobID != "" {
			job, e := client.GetTemplateBuildStatus(ctx, r.TemplateID, r.JobID)
			if e != nil {
				return errors.New("public build status unavailable; receipt retained")
			}
			r.Phase = job.Status
			if r.Phase != "ready" {
				if job.Message != "" {
					if err = os.WriteFile(*state+".build-status", []byte(job.Message), 0600); err != nil {
						return err
					}
				}
				if err = save(*state, r); err != nil {
					return err
				}
				break
			}
		}
		info, e := client.GetTemplate(ctx, r.TemplateID)
		if e != nil {
			return errors.New("public template status unavailable; receipt retained")
		}
		if info.LastError != "" {
			if err = os.WriteFile(*state+".failure", []byte(info.LastError), 0600); err != nil {
				return err
			}
		}
		r.Phase = info.Status
		if err = save(*state, r); err != nil {
			return err
		}
	default:
		return errors.New("unknown action")
	}
	return json.NewEncoder(os.Stdout).Encode(r)
}
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
