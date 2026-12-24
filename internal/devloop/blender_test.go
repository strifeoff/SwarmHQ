package devloop

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBlenderStageCheckpoints(t *testing.T) {
	if os.Getenv("AGENTUM_TEST_BLENDER") == "" {
		t.Skip("requires local Blender")
	}
	dir := filepath.Join(t.TempDir(), "Новая сцена", "work")
	ctx := t.Context()
	open := func(stage, prompt string) (*Blender, string) {
		b, summary, err := OpenBlender(ctx, dir, stage, prompt)
		if err != nil {
			t.Fatal(err)
		}
		return b, summary
	}
	b, _ := open("first", "")
	call := func(b *Blender, code string) error {
		args, _ := json.Marshal(map[string]string{"code": code})
		_, err := b.Run(ctx, args)
		return err
	}
	if e := call(b, "bpy.ops.mesh.primitive_cube_add()\nbpy.context.object.name='FirstAsset'\nbpy.ops.wm.save_as_mainfile(filepath=str(work/'first.blend'),copy=True)"); e != nil {
		t.Fatal(e)
	}
	if e := call(b, "raise RuntimeError('test failure')"); e == nil {
		t.Fatal("failed operation reported success")
	}
	if e := os.WriteFile(filepath.Join(b.steps, "zzz.pending.blend"), []byte("partial"), 0600); e != nil {
		t.Fatal(e)
	}
	again, summary := open("first", "")
	if b.source != again.source || !strings.Contains(summary, "FirstAsset") {
		t.Fatal("lost checkpoint", summary)
	}
	_, other := open("other", "")
	if strings.Contains(other, "FirstAsset") {
		t.Fatal("leaked scene into next task")
	}
	_, loaded := open("integrate", "Use first.blend")
	if !strings.Contains(loaded, "FirstAsset") {
		t.Fatal("missing handoff", loaded)
	}
	if r := VerifyBlender(ctx, dir, "first.blend", nil); !r.Passed {
		t.Fatal(r)
	}
	if r := VerifyBlender(ctx, dir, "first.blend missing.png", nil); r.Passed {
		t.Fatal("claimed a missing render")
	}
}
