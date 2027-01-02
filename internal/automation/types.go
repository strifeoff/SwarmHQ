// Package automation coordinates versioned agents and durable, bounded runs.
// All mutations are serialized through Controller and persisted before dispatch.
package automation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"agentum/internal/core"
	"agentum/internal/foundation"
	"agentum/internal/mesh"
)

var (
	ErrBlender      = errors.New("blender checkpoint unavailable")
	ErrResponseSize = errors.New("model response exceeded byte limit")
	ErrMCP          = errors.New("MCP connection changed")
	invalid         = foundation.ErrInvalid
	conflict        = foundation.ErrConflict
	denied          = foundation.ErrDenied
	missing         = foundation.ErrMissing
	unavailable     = errors.New("resource unavailable")
	ErrUnavailable  = unavailable
	ErrAuth         = errors.New("provider authentication rejected")
	ErrContext      = errors.New("model context too small")
	ErrModel        = errors.New("model endpoint not found")
)

const (
	Single       = "single"
	Developer    = "developer"
	Operator     = "operator"
	maxTasks     = 12
	maxRevisions = 2
)

type Placement struct {
	ChatGPT                        bool
	Ref                            string
	Worker                         string
	Class                          string // local (this PC), lan (direct), network (Gateway), cloud
	Binding                        string
	Status                         string
	Slots, Busy, Window            int
	Tools, Vision                  bool
	Speed, InputPrice, OutputPrice float64
	Latency                        int64
	Resources                      *mesh.Resources
}
type Agent struct {
	Reasoning                       string           `json:",omitempty"`
	Limits                          *core.RoleLimits `json:",omitempty"`
	ID                              string
	Version                         int64
	Name, Role, Model, Instructions string
	Disabled                        bool
	RAM, VRAM                       int
}
type Catalog struct {
	Models  []Placement
	Roles   []Agent
	Workers []mesh.Node
	Warning string
}
type Runtime interface {
	Catalog(context.Context) Catalog
	Execute(context.Context, Call, func(string)) (Reply, error)
}
type Call struct {
	Profile         string
	Desktop         bool
	DirectTools     []core.ToolSpec
	RoleGrant       string
	ClientWorkspace *ClientWorkspace
	AutoEffort      bool
	Board           core.Tool
	Inbox           func() string
	Blender         *BlenderRun
	Resume          bool
	ToolDigest      func(string)
	Inspect         *Inspector
	Tool            func(name string, running bool)
	Progress        func(phase string, input, output int)
	MCP             map[string]string
	Placement       Placement
	Agent           Agent
	System, Prompt  string
	History         []Turn
	Files           map[string]string
	ReadTool        bool
	Images          []string
}
type Turn struct{ Role, Text string }
type Reply struct {
	Events         []Intervention
	staged         []Change
	workerDir      string
	EffortFallback bool
	Diagnostic     string
	Rounds         int
	Text           string
	Input, Output  int
	Estimated      bool
}
type Source struct {
	Path, Hash, Text string
}
type Change struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}
type Assignment struct {
	Files    []string `json:"files,omitzero"`
	ID       string   `json:"id"`
	Agent    string   `json:"agent"`
	Prompt   string   `json:"prompt"`
	Depends  []string `json:"depends"`
	Priority int      `json:"priority"`
	Criteria string   `json:"criteria"`
}
type Plan struct {
	Options  []string     `json:"options,omitzero"`
	Summary  string       `json:"summary"`
	Question string       `json:"question"`
	Tasks    []Assignment `json:"tasks"`
}
type Output struct {
	Result  string   `json:"result"`
	Changes []Change `json:"changes"`
}
type Review struct {
	Accepted bool   `json:"accepted"`
	Report   string `json:"report"`
}
type Attempt struct {
	Profile                  string `json:",omitempty"`
	Offloaded, Interventions int    `json:",omitempty"`
	WorkerDir                string `json:",omitempty"`
	AutoEffort               bool   `json:",omitempty"`
	Rounds                   int    `json:",omitempty"`
	Class                    string `json:",omitempty"`
	Rejected                 string `json:",omitempty"`
	Diagnostic               string `json:",omitempty"`
	FormatOnly               bool   `json:",omitempty"`
	CanFormat                bool   `json:",omitempty"`
	// "auto" distinguishes a request without an effort from a legacy attempt.
	Reasoning                        string   `json:",omitempty"`
	ThinkingIgnored                  bool     `json:",omitempty"`
	Speed                            float64  `json:",omitempty"`
	Strategy                         string   `json:",omitempty"`
	Tools                            []string `json:",omitempty"`
	ID, Agent, Model, Worker, Reason string
	Start, End                       time.Time
	Input, Output                    int
	Estimated                        bool
	Cost                             float64
	Priced                           bool
}
type Task struct {
	Help          string   `json:",omitempty"`
	Asked         bool     `json:",omitempty"`
	PendingWrites []Change `json:",omitempty"`
	Pinned        bool     `json:",omitempty"`
	Targets       []string `json:",omitempty"`
	Strategy      string   `json:",omitempty"`
	RetryFrom     int      `json:",omitempty"`
	Assignment
	Kind, State, Reason, Result string
	Attempts                    []Attempt
	Changes                     []Change
	Next                        time.Time
}
type Spec struct {
	DesktopRole                          string            `json:",omitempty"`
	Direct                               *Direction        `json:",omitempty"`
	DecisionID                           string            `json:",omitempty"`
	Recall                               []Reference       `json:",omitempty"`
	Quick, RunOnly, Desktop              bool              `json:",omitempty"`
	ContextNote                          string            `json:",omitempty"`
	RoleGrant                            string            `json:",omitempty"`
	ImageRun                             string            `json:",omitempty"`
	Hybrid                               bool              `json:",omitempty"`
	MCP                                  map[string]string `json:",omitempty"`
	Mode, Pipeline, Goal, Lead, Strategy string
	ChatRoles                            []string `json:",omitempty"`
	AttachmentText                       string   `json:",omitempty"`
	Team                                 []string
	Paths                                []string
	External, ReadTool, UseBoard         bool
	Parallel                             int
	Parent                               string
	Images                               []string
	Trigger                              string
	Interval                             int
	Daily                                string
}
type Clarification struct {
	Question string   `json:"question"`
	Answer   string   `json:"answer"`
	Summary  string   `json:"summary"`
	Options  []string `json:"options,omitempty"`
}
type Job struct {
	Interventions                                               []Intervention      `json:",omitempty"`
	Stacks                                                      []string            `json:",omitempty"`
	DecisionUsage                                               *Check              `json:",omitempty"`
	Adjustments                                                 int                 `json:",omitempty"`
	Focus                                                       string              `json:",omitempty"`
	FocusVersion                                                int64               `json:",omitempty"`
	Decision                                                    *Directive          `json:",omitempty"`
	SkillPending                                                bool                `json:",omitempty"`
	Resources                                                   []Template          `json:",omitempty"`
	AutoApply, Applied, RolledBack                              bool                `json:",omitempty"`
	ApplyError                                                  string              `json:",omitempty"`
	VerifiedBase                                                map[string]string   `json:",omitempty"`
	ClientToolsAvailable                                        bool                `json:",omitempty"`
	Messages                                                    []TeamMessage       `json:",omitempty"`
	BlenderPath                                                 string              `json:",omitempty"`
	WebBuild, PreviewURL                                        string              `json:",omitempty"` // Only populated for the local chat view.
	Optimization                                                *Optimization       `json:",omitempty"`
	LocalAudit                                                  string              `json:",omitempty"`
	Classes                                                     map[string]string   `json:",omitempty"`
	Memory                                                      *ProjectMemory      `json:",omitempty"`
	Usage                                                       map[string]*Charges `json:",omitempty"`
	Reviewer                                                    string              `json:",omitempty"`
	PriorReview                                                 []Attempt           `json:",omitempty"`
	Development                                                 *Development        `json:",omitempty"`
	Revisions                                                   int                 `json:",omitempty"`
	ExportFiles                                                 []string            `json:",omitempty"` // Names only, populated for the chat view.
	Checks                                                      []Check             `json:",omitempty"`
	Live                                                        []Live              `json:",omitempty"`
	Options                                                     []string            `json:",omitempty"`
	Clarifications                                              []Clarification     `json:",omitempty"`
	Published                                                   bool
	ID                                                          string
	Version                                                     int64
	Spec                                                        Spec
	Team                                                        map[string]Agent
	Bindings                                                    map[string]string
	Sources                                                     []Source
	Knowledge                                                   []string
	History                                                     []Turn
	State, Stage, Summary, Question, Report, Reason, OperatorID string
	Tasks                                                       []Task
	Created, Updated                                            time.Time
}
type Schedule struct {
	Pins               map[string]string
	ID                 string
	Version            int64
	Spec               Spec
	State, Last, Error string
	Next               time.Time
	Runs               int
}
type Request struct {
	Sandbox, SandboxNetwork      bool          `json:",omitempty"`
	AutoApply                    bool          `json:",omitempty"`
	ClientTools                  bool          `json:",omitempty"`
	Blender                      bool          `json:",omitempty"`
	Optimization                 *Optimization `json:",omitempty"`
	Reviewer                     string        `json:",omitempty"`
	Key, Action, ID, Value, Task string
	// Optional snapshot of the routes displayed when the user gave consent.
	Targets map[string]string `json:",omitempty"`
	Version int64
	Agent   Agent
	Spec    Spec
}

// AgentError is safe for the local UI. Never include a provider response or URL.
type AgentError struct {
	Name, Model, Reason string
	Cause               error
}

func (e *AgentError) Error() string {
	label := e.Name
	if e.Model != "" {
		label += " · " + e.Model
	}
	return label + " — " + e.Reason
}
func (e *AgentError) Unwrap() error { return e.Cause }
func (a Agent) problem(err error, reason string) error {
	return &AgentError{Name: a.Name, Model: a.Model, Reason: reason, Cause: err}
}

type Live struct {
	Thinking                core.ThinkingPreview `json:",omitzero"`
	Speed                   float64
	Tools                   []string
	Generated               int
	Phase                   string
	Input, Output           int
	LastActivity            time.Time
	Job, Task, Text, Worker string
	RAM, VRAM               int
}
type View struct {
	Optimization Optimization
	Presets      map[string]Optimization
	Project      string
	Catalog      Catalog
	Agents       []Agent
	Jobs         []Job
	Schedules    []Schedule
	Active       []Live
}

func checksum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func clone[T any](v T) T {
	var c T
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	if err = json.Unmarshal(b, &c); err != nil {
		panic(err)
	}
	return c
}
func record(kind, id string, version int64, x any) foundation.Record {
	b, err := json.Marshal(x)
	if err != nil {
		panic(err)
	}
	return foundation.Record{Kind: kind, ID: id, Version: version, Body: b}
}
func (c Catalog) find(ref string) (Placement, bool) {
	for _, p := range c.Models {
		if p.Ref == ref {
			return p, true
		}
	}
	return Placement{}, false
}
func (j *Job) task(id string) *Task {
	for i := range j.Tasks {
		if j.Tasks[i].ID == id {
			return &j.Tasks[i]
		}
	}
	return nil
}
func (j *Job) terminal() bool {
	switch j.State {
	case "completed", "cancelled", "rejected":
		return true
	}
	return false
}
