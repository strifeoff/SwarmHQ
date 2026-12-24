"""Agentum's background Blender worker. One new process per operation."""
import bpy
import json
import os
import sys
import traceback
from pathlib import Path

control = Path(sys.argv[-1])
request = json.loads((control / 'request.json').read_text(encoding='utf-8'))
workspace = Path.cwd()
source = request.get('source')
if not source:
    bpy.ops.wm.read_factory_settings(use_empty=True)

def inventory():
    scene = bpy.context.scene
    roots = [o.name for o in scene.objects if not o.parent]
    return dict(objects=len(scene.objects), roots=roots[:1000 if request.get('verify') else 100],
                engine=scene.render.engine,
                collections=[x.name for x in bpy.data.collections][:60],
                camera=scene.camera.name if scene.camera else None,
                lights=sum(o.type == 'LIGHT' for o in scene.objects),
                linked=len(bpy.data.libraries),
                resolution=[scene.render.resolution_x, scene.render.resolution_y, scene.render.resolution_percentage],
                files=sorted(p.name for p in workspace.iterdir() if p.is_file() and p.suffix.lower() in ('.blend','.png','.json','.py'))[:80])

def run():
    code = request.get('code')
    if not code:
        return dict(inventory=inventory())
    ns = dict(bpy=bpy, work=workspace, __name__='__main__')
    exec(compile(code, '<agentum>', 'exec'), ns)
    value = json.dumps(ns.get('result'), ensure_ascii=False, default=str)[:5000]
    state = inventory()
    if 'FINISHED' not in bpy.ops.wm.save_as_mainfile(filepath=request['checkpoint'], copy=True, check_existing=False):
        raise RuntimeError("Checkpoint could not be saved")
    return dict(result=value, inventory=state)

try:
    response = run()
except Exception:
    response = dict(error=traceback.format_exc()[-2000:])
(control / 'response.json').write_text(json.dumps(response, ensure_ascii=False), encoding='utf-8')
