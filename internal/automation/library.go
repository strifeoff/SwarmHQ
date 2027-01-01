package automation

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"agentum/internal/foundation"
	"github.com/google/uuid"
)

// Templates contain data only. Credentials, commands and live MCP session IDs
// are deliberately absent from the portable format.
type Template struct {
	Kind, Title, Body, Role string
	Tools                   []string `json:",omitempty"`
}
type Entry struct {
	Template
	ID, Origin, State string
	Version           int64
	Updated           time.Time
}
type Packet struct {
	Format string
	Item   Template
	SHA256 string
}
type LibraryRequest struct {
	Action, ID, Query string
	Version           int64
	Item              Template
	Package           Packet
}
type Experience struct {
	ID, Goal, State, Problem, Solution string
	Updated                            time.Time
	Success                            bool
}
type LibraryView struct {
	Entries                   []Entry
	History                   []Experience
	Passed, Blocked, Repaired int
}

var toolName = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,128}$`)
var privateData = regexp.MustCompile(`(?i)(?:bearer\s+\S+|(?:token|secret|passwd|authorization|apikey)\s*["']?\s*[:=]\s*\S+|github_pat_|ag_(?:client|node)_|[a-z]:[\\/](?:users|documents and settings)[\\/]|/(?:users|home)/[^/\s]+/)`)

func cleanEntry(s string) bool {
	return utf8.ValidString(s) && !sensitive.MatchString(s) && !privateData.MatchString(s) && strings.IndexFunc(s, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' || unicode.Is(unicode.Cf, r)
	}) < 0
}
func validTemplate(t Template) bool {
	if strings.TrimSpace(t.Title) == "" || len(t.Title) > 240 || len(t.Body) > 8192 || len(t.Role) > 160 || strings.ContainsAny(t.Title+t.Role, "\r\n\t") || !cleanEntry(t.Title+"\n"+t.Body+"\n"+t.Role) {
		return false
	}
	switch t.Kind {
	case "memory", "skill", "role":
		return strings.TrimSpace(t.Body) != "" && len(t.Tools) == 0
	case "tools":
		if len(t.Tools) == 0 || len(t.Tools) > 32 {
			return false
		}
		seen := map[string]bool{}
		for _, name := range t.Tools {
			if !toolName.MatchString(name) || seen[name] || !cleanEntry(name) {
				return false
			}
			seen[name] = true
		}
		return true
	}
	return false
}
func bundle(t Template) Packet {
	p := Packet{Format: "agentum.library.v1", Item: t}
	p.SHA256 = checksum([]byte(payload(p)))
	return p
}
func inspectPacket(p Packet) error {
	if p.Format != "agentum.library.v1" || p.Item.Kind == "memory" || !validTemplate(p.Item) || bundle(p.Item).SHA256 != p.SHA256 {
		return invalid
	}
	return nil
}
func (c *Controller) Library(r LibraryRequest) (any, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ctx.Err() != nil || c.fault != nil {
		return nil, conflict
	}
	if len(r.Query) > 512 {
		return nil, invalid
	}
	old, exists := c.library[r.ID]
	switch r.Action {
	case "list":
		var v LibraryView
		query := strings.ToLower(strings.TrimSpace(r.Query))
		for _, e := range c.library {
			if e.State != "removed" && strings.Contains(strings.ToLower(payload(e.Template)), query) {
				v.Entries = append(v.Entries, e)
			}
		}
		sort.Slice(v.Entries, func(i, k int) bool { return v.Entries[i].Updated.After(v.Entries[k].Updated) })
		for _, j := range c.jobs {
			if j.Spec.Mode == Operator {
				continue
			}
			x := experience(j)
			if strings.Contains(strings.ToLower(x.Goal+" "+x.Problem+" "+x.Solution), query) {
				if x.Success {
					v.Passed++
					if x.Problem != "" {
						v.Repaired++
					}
				} else if j.State == "blocked" || j.State == "needs_revision" {
					v.Blocked++
				}
				v.History = append(v.History, x)
			}
		}
		sort.Slice(v.History, func(i, k int) bool { return v.History[i].Updated.After(v.History[k].Updated) })
		v.History = v.History[:min(60, len(v.History))]
		return v, nil
	case "preview":
		if err := inspectPacket(r.Package); err != nil {
			return nil, err
		}
		return r.Package.Item, nil
	case "export":
		if !exists || old.State != "approved" || old.Kind == "memory" || old.Version != r.Version || !validTemplate(old.Template) {
			return nil, denied
		}
		return bundle(old.Template), nil
	}
	if exists && (old.Version != r.Version || old.State == "removed") || !exists && (r.ID != "" || r.Version != 0) {
		return nil, conflict
	}
	e := old
	if !exists {
		e.ID = uuid.NewString()
		e.Origin = "manual"
	}
	switch r.Action {
	case "save":
		if exists && r.Item.Kind != old.Kind {
			return nil, invalid
		}
		e.Template = r.Item
		e.State = "pending"
	case "import":
		if exists || inspectPacket(r.Package) != nil {
			return nil, invalid
		}
		e.Template = r.Package.Item
		e.State = "pending"
		e.Origin = "import"
	case "approve", "disable", "remove":
		if !exists {
			return nil, missing
		}
		e.State = map[string]string{"approve": "approved", "disable": "pending", "remove": "removed"}[r.Action]
	default:
		return nil, invalid
	}
	if e.State == "removed" {
		e.Template = Template{}
	} else if !validTemplate(e.Template) {
		return nil, invalid
	}
	e.Version++
	e.Updated = time.Now().UTC()
	if err := c.db.Commit([]foundation.Record{record("library", e.ID, e.Version, e)}, foundation.Event{Actor: "user", Type: "library." + r.Action, RunID: e.ID, Revision: e.Version}); err != nil {
		return nil, err
	}
	c.library[e.ID] = e
	return e, nil
}

func experience(j Job) Experience {
	x := Experience{ID: j.ID, Goal: excerpt(j.Spec.Goal, 240), State: j.State, Updated: j.Updated, Success: j.State == "completed" && !j.RolledBack}
	if j.RolledBack {
		x.State = "rolled_back"
	}
	if j.Reason != "" {
		x.Problem = j.Reason
	}
	if j.Development != nil {
		for _, trial := range j.Development.Runs {
			for _, step := range trial.Steps {
				if step.Status == "failed" {
					x.Problem = excerpt(step.Name, 180)
					for _, line := range strings.Split(step.Output, "\n") {
						line = strings.TrimSpace(line)
						low := strings.ToLower(line)
						if cleanEntry(line) && (strings.Contains(low, "error") || strings.Contains(low, "failed") || strings.Contains(low, "ошиб") || strings.Contains(low, "не найден")) {
							x.Problem += " · " + excerpt(line, 200)
							break
						}
					}
				}
			}
		}
	}
	for _, t := range j.Tasks {
		if t.State == "failed" && t.Reason != "" && x.Problem == j.Reason {
			x.Problem = strings.TrimSpace(j.Team[t.Agent].Name + " · " + t.ID + " · " + t.Reason)
		}
		if t.Kind == "repair" && t.State == "done" && t.Result != "" {
			x.Solution = excerpt(t.Result, 600)
		}
	}
	if x.Solution == "" {
		x.Solution = excerpt(j.Report, 600)
	}
	if !cleanEntry(x.Solution) {
		x.Solution = "Подробности доступны в исходном задании."
	}
	return x
}

// A verified run is evidence, never authority to grant a capability.
func (c *Controller) suggestion(j Job) *Entry {
	if j.State != "completed" || j.Spec.Mode != Developer || j.Spec.RunOnly || j.RolledBack || j.Development == nil || !j.Development.passed() {
		return nil
	}
	id := "learn-" + j.ID
	if _, ok := c.library[id]; ok {
		return nil
	}
	x := experience(j)
	if !cleanEntry(x.Goal) {
		return nil
	}
	var steps []string
	last := j.Development.Runs[len(j.Development.Runs)-1]
	for _, s := range last.Steps {
		if s.Status == "passed" && cleanEntry(s.Name) && s.Name != "Запись файлов" {
			steps = append(steps, excerpt(s.Name, 120))
		}
	}
	if len(steps) == 0 {
		return nil
	}
	text := "При похожей задаче проверь применимость предыдущего решения.\nЗадача: " + x.Goal
	if x.Problem != "" {
		text += "\nПредыдущий сбой: " + x.Problem
	}
	if x.Solution != "" {
		text += "\nПроверенное решение: " + x.Solution
	}
	text += "\nВоспроизведи проверки после разрешения пользователя:\n• " + strings.Join(steps, "\n• ")
	item := Template{Kind: "skill", Title: excerpt(strings.Join(strings.Fields(x.Goal), " "), 135), Body: text}
	if !validTemplate(item) {
		return nil
	}
	for _, e := range c.library {
		if e.Kind == "skill" && e.Body == text {
			return nil
		}
	}
	return &Entry{Template: item, ID: id, Origin: j.ID, State: "pending", Version: 1, Updated: j.Updated}
}

type Reference struct {
	ID      string
	Version int64
	Title   string
}

func tokens(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) }) {
		if utf8.RuneCountInString(w) >= 3 && len(out) < 128 {
			out[w] = true
		}
	}
	return out
}
func (c *Controller) recalls(query string) []Reference {
	keys := tokens(query)
	type match struct {
		Reference
		rank int
		at   time.Time
	}
	var list []match
	for _, e := range c.library {
		if e.State != "approved" || e.Kind != "memory" && e.Kind != "skill" {
			continue
		}
		score := 0
		for w := range tokens(e.Title + " " + e.Body) {
			if keys[w] {
				score++
			}
		}
		for w := range tokens(e.Title) {
			if keys[w] {
				score += 3
			}
		}
		if score == 0 && e.Kind == "skill" {
			continue
		}
		list = append(list, match{Reference{e.ID, e.Version, e.Title}, score, e.Updated})
	}
	sort.Slice(list, func(i, k int) bool {
		if list[i].rank == list[k].rank {
			return list[i].at.After(list[k].at)
		}
		return list[i].rank > list[k].rank
	})
	var refs []Reference
	for _, m := range list[:min(len(list), 6)] {
		refs = append(refs, m.Reference)
	}
	return refs
}
func (c *Controller) bindLibrary(j *Job) error {
	if len(j.Spec.Recall) == 0 {
		return nil
	}
	if len(j.Spec.Recall) > 6 || len(j.Spec.ChatRoles) == 0 || j.Spec.Mode == Operator {
		return denied
	}
	seen := map[string]bool{}
	for _, ref := range j.Spec.Recall {
		e, ok := c.library[ref.ID]
		if !ok || seen[e.ID] || e.Version != ref.Version || e.State != "approved" || e.Kind != "memory" && e.Kind != "skill" || e.Title != ref.Title {
			return conflict
		}
		seen[e.ID] = true
		j.Resources = append(j.Resources, e.Template)
	}
	return nil
}
func (j Job) contextFor(t Task, p Placement) string {
	remaining := min(5200, max(800, p.Window/6))
	if p.Window <= 0 {
		remaining = 3400
	}
	var pieces []string
	for _, e := range j.Resources {
		if e.Role != "" && !strings.EqualFold(e.Role, j.Team[t.Agent].Name) && !strings.EqualFold(e.Role, j.Team[t.Agent].Role) {
			continue
		}
		part := fmt.Sprintf("%s · %s\n%s", e.Kind, e.Title, e.Body)
		if remaining < 120 {
			break
		}
		if runes := []rune(part); len(runes) > remaining {
			part = string(runes[:remaining-1]) + "…"
		}
		pieces = append(pieces, part)
		remaining -= utf8.RuneCountInString(part)
	}
	return strings.Join(pieces, "\n\n")
}
