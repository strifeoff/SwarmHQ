package automation

import (
	"strings"
	"testing"
	"time"
)

func TestDesktopPlannerAndRoutes(t *testing.T) {
	j := sampleTeamJob()
	j.Spec.Desktop = true
	j.Spec.DesktopRole = "b"
	j.Spec.RoleGrant = "temporary"
	j.Spec.Hybrid = true
	if err := routeAccess(j.Spec, j.Team["b"], Placement{Class: "local"}); err != nil {
		t.Fatal(err)
	}
	j.Spec.External = true
	if routeAccess(j.Spec, j.Team["b"], Placement{Class: "network", Tools: true}) == nil {
		t.Fatal("external text-only vision")
	}
	if routeAccess(j.Spec, j.Team["b"], Placement{Class: "network", Tools: true, Vision: true}) != nil {
		t.Fatal("external vision")
	}
	if routeAccess(j.Spec, j.Team["l"], Placement{Class: "cloud"}) != nil {
		t.Fatal("planner should not require vision")
	}
	plan := buildCall(j, j.Tasks[0], Placement{}, Catalog{})
	if plan.Desktop || !strings.Contains(plan.System, "только роли b.") {
		t.Fatal("plan must identify the owner but cannot take control")
	}
	task := j.task("ui")
	task.Attempts = nil
	task.State = "ready"
	c := &Controller{}
	c.rebalance(&j, task, Catalog{}, time.Now())
	if task.Agent != "b" {
		t.Fatal("ownership changed")
	}
}
