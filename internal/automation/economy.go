package automation

import (
	"strings"
	"time"
)

// Per-project settings. Models are selected only from the pinned team.
type Optimization struct {
	Profiles                                    map[string]string `json:",omitempty"`
	Version                                     int64
	Mode, LocalModel                            string
	Context, Minutes, Escalate                  int
	OnDemand, Brief, Incremental, Memory, Cache bool
	LocalReview, Logs, Summaries, Monitor       bool
}

func preset(mode string) Optimization {
	o := Optimization{Mode: mode, Context: 8000, Minutes: 5, Escalate: 2, OnDemand: true, Brief: true, Incremental: true, Memory: true, Cache: true, LocalReview: true, Logs: true, Summaries: true, Monitor: true}
	switch mode {
	case "economy":
		o.Context = 4000
		o.Minutes = 8
	case "quality":
		o.Context = 24000
		o.Brief = false
		o.Incremental = false
		o.Cache = false
	}
	return o
}
func (o Optimization) normalized() (Optimization, error) {
	if len(o.Profiles) > 64 {
		return o, invalid
	}
	for model, profile := range o.Profiles {
		if model == "" || len(model) > 512 || profile != "compact" && profile != "balanced" && profile != "strict" {
			return o, invalid
		}
	}
	if len(o.LocalModel) > 512 {
		return o, invalid
	}
	switch o.Mode {
	case "economy", "balanced", "quality":
		p := preset(o.Mode)
		p.Profiles = o.Profiles
		p.LocalModel = o.LocalModel
		o = p
	case "custom":
		if o.Context < 1024 || o.Context > 128000 || o.Minutes < 1 || o.Minutes > 120 || o.Escalate < 1 || o.Escalate > 3 {
			return o, invalid
		}
	default:
		return o, invalid
	}
	return o, nil
}
func (j *Job) configure(o Optimization, cat Catalog) {
	if j.Spec.Mode == Single || len(j.Spec.ChatRoles) == 0 {
		return
	}
	j.Optimization = &o
	j.LocalAudit = ""
	if j.Classes == nil {
		j.Classes = map[string]string{}
	}
	for _, id := range j.Spec.Team {
		a := j.Team[id]
		p, ok := cat.find(a.Model)
		if !ok || p.Binding == "" || p.Binding != j.Bindings[id] {
			continue
		}
		j.Classes[id] = p.Class
		if p.Class != "local" || a.Model == j.Team[j.Spec.Lead].Model || id == j.Spec.Lead || a.Disabled || o.LocalModel != "" && o.LocalModel != a.Model {
			continue
		}
		if j.LocalAudit == "" || strings.Contains(strings.ToLower(a.Role), "ревью") {
			j.LocalAudit = id
		}
	}
}
func (j Job) interval() time.Duration {
	minutes := j.Team[j.Spec.Lead].Limits.Timing().CheckMinutes
	if minutes > 0 && j.Optimization != nil && (j.Optimization.Mode == "custom" || minutes == 5) {
		minutes = j.Optimization.Minutes
	}
	return time.Duration(minutes) * time.Minute
}

type Charges struct {
	Local, Cloud, Network, Unknown, Lead, Input, Output, Calls int
	Estimated                                                  bool
}

func (j Job) usage() map[string]*Charges {
	rows := map[string]*Charges{}
	add := func(stage, id, class string, in, out int, estimated bool) {
		if in+out == 0 {
			return
		}
		r := rows[stage]
		if r == nil {
			r = &Charges{}
			rows[stage] = r
		}
		if class == "" {
			class = j.Classes[id]
		}
		switch class {
		case "local":
			r.Local += in + out
		case "cloud":
			r.Cloud += in + out
		case "lan", "network":
			r.Network += in + out
		default:
			r.Unknown += in + out
		}
		if id == j.Spec.Lead {
			r.Lead += in + out
		}
		r.Input += in
		r.Output += out
		r.Estimated = r.Estimated || estimated
		r.Calls++
	}
	attempts := func(kind string, list []Attempt) {
		for _, a := range list {
			stage := kind
			if a.FormatOnly {
				stage = "format"
			}
			add(stage, a.Agent, a.Class, a.Input, a.Output, a.Estimated)
		}
	}
	for _, t := range j.Tasks {
		attempts(t.Kind, t.Attempts)
	}
	attempts("review", j.PriorReview)
	if check := j.DecisionUsage; check != nil {
		add("direct", j.Spec.Lead, check.Class, check.Input, check.Output, check.Estimated)
	}
	for _, check := range j.Checks {
		add("monitor", j.Spec.Lead, check.Class, check.Input, check.Output, check.Estimated)
	}
	return rows
}
