"""Offline end-to-end check of the Windows UI build, stdio and operator client."""
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.request
from uuid import uuid4

from telegram_operator import Operator, authorized, make_task


def stdio():
    for line in sys.stdin:
        data = json.loads(line)
        if "id" not in data:
            continue
        if data["method"] == "initialize":
            result = {"protocolVersion": data["params"]["protocolVersion"], "capabilities": {"tools": {}},
                      "serverInfo": {"name": "sample", "version": "1"}}
        elif data["method"] == "tools/list":
            result = {"tools": [{"name": n, "description": n, "inputSchema": {"type": "object", "properties": {}}}
                                for n in ("ping", "other")]}
        else:
            assert data["method"] == "tools/call" and data["params"]["name"] == "ping"
            result = {"content": [{"type": "text", "text": "pong"}]}
        print(json.dumps({"jsonrpc": "2.0", "id": data["id"], "result": result}), flush=True)


class Model(BaseHTTPRequestHandler):
    completed = set()

    def log_message(self, *args):
        pass

    def do_GET(self):
        self.send_response(200)
        self.end_headers()
        self.wfile.write(b'{"data":[{"id":"demo"}]}')

    def do_POST(self):
        data = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        messages = data["messages"]
        system = messages[0]["content"]
        prompt = next(x["content"] for x in reversed(messages) if x["role"] == "user")
        step = "plan" if "Ты Прораб" in system else "review" if "Проведи приёмку" in system else "work"
        if "silent-server" in prompt:
            time.sleep(2)
            return
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        offered = [x["function"]["name"] for x in data.get("tools", []) if x["function"]["name"].startswith("mcp_")]
        if step == "plan" and ("long-series" in prompt or "repeat-loop" in prompt):
            n = sum(m["role"] == "tool" for m in messages)
            if n < 9:
                args = {} if "repeat-loop" in prompt else {"step": n}
                fn = {"name": "mcp_demo_ping", "arguments": json.dumps(args)}
                self.event({"tool_calls": [{"index": 0, "id": f"id{n}", "type": "function", "function": fn}]}, "tool_calls")
                return
        if "idle-server" in prompt:
            self.wfile.write(b'data: {"choices":[{"delta":{"content":"draft"}}]}\n\n')
            self.wfile.flush()
            time.sleep(2)
            return
        if "slow-model" in prompt and step == "plan":
            for _ in range(5):
                self.wfile.write(b'data: {"choices":[{"delta":{"reasoning_content":"activity"}}]}\n\n')
                self.wfile.flush()
                time.sleep(.42)
        if prompt == "no-tools":
            assert not offered
            self.event({"content": "clean"}, "stop")
            return
        if "with-tools" in prompt:
            assert offered == ["mcp_demo_ping"]
            if messages[-1]["role"] != "tool":
                fn = {"name": "mcp_demo_ping", "arguments": "{}"}
                delta = {"tool_calls": [{"index": 0, "id": "test1", "type": "function", "function": fn}]}
                self.event(delta, "tool_calls")
                return
            assert "pong" in messages[-1]["content"]
            if prompt == "chat-with-tools":
                self.event({"content": "chat-ok"}, "stop")
                return
            self.completed.add(step)
        if step == "plan":
            answer = {"summary": "Check", "question": "", "options": [], "tasks": [
                {"id": "first", "agent": "chat-1", "prompt": "run", "criteria": "ok", "priority": 50, "depends": []}]}
            if "ask-me" in prompt and "clarifications" not in prompt:
                answer = {"summary": "Check", "question": "OK?", "options": ["yes", "no"], "tasks": []}
        elif step == "review":
            answer = {"accepted": True, "report": "success"}
        else:
            answer = {"result": "checked", "changes": []}
        self.event({"content": json.dumps(answer)}, "stop")

    def event(self, delta, reason):
        data = {"choices": [{"delta": delta, "finish_reason": reason}]}
        self.wfile.write(("data: " + json.dumps(data) + "\n\ndata: [DONE]\n\n").encode())


def wait(fetch, expected):
    for _ in range(160):
        result = fetch()
        if result.get("state", result.get("State")) == expected:
            return result
        time.sleep(.15)
    raise RuntimeError((expected, result.get("State"), result.get("state"), result.get("Reason")))


def run(root, port):
    exe = Path("build/staging/Agentum-Chat/Agentum.exe").resolve()
    env = dict(os.environ, USERPROFILE=str(root), APPDATA=str(root), LOCALAPPDATA=str(root))
    env.pop("AGENTUM_TOKEN", None)
    config = {"providers": [{"name": "Strata", "models": ["demo"], "endpoint": f"http://127.0.0.1:{port}/v1"}],
              "model": "Strata/demo", "mcpServers": {"demo": {"command": sys.executable,
              "args": ["-B", str(Path(__file__).resolve()), "--stdio"]}}}
    (root/"settings.json").write_text(json.dumps(config))
    roles = ["lead", "worker"]
    (root/"roles.json").write_text(json.dumps({"version": 1, "roles": [
        {"name": n, "main": n == "lead", "model": "Strata/demo",
         "limits": {"firstTokenSec": 1, "idleSec": 1, "retries": 0}} for n in roles]}))
    (root/".agentum").mkdir()
    (root/".agentum"/"notify.json").write_text('{"enabled":false}')
    proc = subprocess.Popen([exe, "-no-open", "-workspace", root, "-config", root/"settings.json"],
                            cwd=exe.parent, env=env, stdout=subprocess.PIPE, text=True, encoding="utf-8")
    try:
        base, token = next(line.strip().split("/#token=") for line in proc.stdout if "/#token=" in line)
        project = ""

        def api(path, body=None):
            headers = {"X-Agentum-Token": token, "Content-Type": "application/json",
                       "X-Agentum-Project": project, "Idempotency-Key": str(uuid4())}
            req = urllib.request.Request(base + "/api/" + path, None if body is None else json.dumps(body).encode(), headers)
            with urllib.request.build_opener(urllib.request.ProxyHandler({})).open(req, timeout=20) as res:
                if path == "chat":
                    return res.read().decode()
                return json.load(res)

        view = api("v1/automation?catalog=1")
        project = view["Project"]
        binding = view["Catalog"]["Models"][0]["Binding"]
        config = api("mcp")[0]
        start = {"Server": "demo", "Fingerprint": config["Fingerprint"]}
        s = api("mcp", start)[0]
        assert len(s["Tools"]) == 2
        spec = {"ChatRoles": roles, "Mode": "operator", "Strategy": "automatic", "Parallel": 1,
                "MCP": {"mcp_demo_ping": s["ID"]}, "Goal": "with-tools"}
        jid = api("v1/automation", {"Action": "start", "Spec": spec})["id"]
        finished = wait(lambda: api("v1/automation/" + jid), "completed")
        assert all(t["Attempts"][0]["Tools"] == ["mcp_demo_ping"] for t in finished["Tasks"])
        for goal, expected in (("long-series", "completed"), ("repeat-loop", "blocked")):
            run = api("v1/automation", {"Action": "start", "Spec": dict(spec, Goal=goal)})["id"]
            state = wait(lambda: api("v1/automation/" + run + "?chat=1"), expected)
            attempt = state["Tasks"][0]["Attempts"][0]
            if goal == "long-series":
                assert len(attempt["Tools"]) == 9 and attempt["Rounds"] == 10
            else:
                assert attempt["Reason"] == "no_progress" and attempt["Diagnostic"]
        print("PASS: nine MCP rounds and a final answer, repeated actions stopped")
        assert Model.completed == {"plan", "work", "review"}
        for goal, reason in [("silent-server", "first_token_timeout"), ("idle-server", "stream_idle"), ("slow-model", "")]:
            run_spec = dict(spec, Goal=goal, MCP={})
            run_id = api("v1/automation", {"Action": "start", "Spec": run_spec})["id"]
            state = wait(lambda: api("v1/automation/" + run_id + "?chat=1"), "blocked" if reason else "completed")
            assert state["Reason"] == reason and len(state["Tasks"][0]["Attempts"]) == 1
        print("PASS: delayed headers, idle stream, sustained activity, role retry limit")
        assert "chat-ok" in api("chat", {"prompt": "chat-with-tools", "MCP": spec["MCP"]})
        assert "clean" in api("chat", {"prompt": "no-tools"})
        api("mcp", dict(start, Disconnect=True))
        try:
            api("v1/automation", {"Action": "start", "Spec": spec})
            raise AssertionError("disconnected tools allowed")
        except urllib.error.HTTPError as error:
            assert error.code == 409
        link = api("operator-link", {"Action": "on", "Project": project, "Roles": roles,
                                     "Targets": {n: binding for n in roles}})
        client = Operator(link)
        assert len(client.rpc("tools/list", {})["tools"]) == 4
        try:
            client.call("status", id=jid)
            raise AssertionError("unrelated task accessible")
        except ValueError:
            pass
        message = {"chat": {"type": "private", "id": 42}, "from": {"id": 42}, "text": "/task ask-me"}
        assert authorized(message, 42) and not authorized(message, 12)
        task = client.call("submit", task=make_task(message))
        status = lambda: client.call("status", id=task["id"])
        assert wait(status, "waiting_input")["options"] == ["yes", "no"]
        client.call("answer", id=task["id"], answer="yes")
        assert wait(status, "completed")["report"] == "success"
        api("operator-link", {"Action": "off"})
        try:
            status()
            raise AssertionError("revoked key accepted")
        except urllib.error.HTTPError as error:
            assert error.code == 401
        print("PASS: stdio selection, plan -> worker -> review, MCP Operator, reply, isolation, revocation")
    finally:
        proc.terminate()
        proc.wait(timeout=10)
        proc.stdout.close()


if __name__ == "__main__":
    if "--stdio" in sys.argv:
        stdio()
    else:
        with ThreadingHTTPServer(("127.0.0.1", 0), Model) as model, tempfile.TemporaryDirectory() as directory:
            thread = threading.Thread(target=model.serve_forever)
            thread.start()
            try:
                run(Path(directory), model.server_port)
            finally:
                model.shutdown()
                thread.join()
