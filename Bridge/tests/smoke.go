//go:build windows

// Test-only Windows harness, run with a loopback-only BridgeTest.exe.
package main

import (
	"agentum/internal/gateway"
	"agentum/internal/mesh"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

func must(e error) {
	if e != nil {
		panic(e)
	}
}
func main() {
	d, e := os.MkdirTemp("", "bridge-e2e")
	must(e)
	defer os.RemoveAll(d)
	os.Setenv("LOCALAPPDATA", d)
	s, e := gateway.Open(d, "")
	must(e)
	defer s.Close()
	p := gateway.Principal{Group: "demo", Kind: "client", ID: "owner"}
	key, e := s.Change(p, false)
	must(e)
	must(s.SetOwner(p))
	var gatewayOffline atomic.Bool
	handler := gateway.New(s).Handler()
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if gatewayOffline.Load() && strings.HasPrefix(r.URL.Path, "/api/node/") {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer gw.Close()
	var offline atomic.Bool
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer localtest" {
			w.WriteHeader(401)
			return
		}
		if r.URL.Path == "/v1/models" {
			if offline.Load() {
				w.WriteHeader(503)
				return
			}
			fmt.Fprint(w, `{"data":[{"id":"demo"},{"id":"other"}]}`)
			return
		}
		if r.URL.Path != "/v1/chat/completions" {
			w.WriteHeader(404)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"HEL\"}}]}\n\n")
		w.(http.Flusher).Flush()
		time.Sleep(150 * time.Millisecond)
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"LO\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer llm.Close()
	call := func(path, body string) string {
		method := "GET"
		if body != "" {
			method = "POST"
		}
		req, e := http.NewRequest(method, gw.URL+path, strings.NewReader(body))
		must(e)
		req.Header.Set("Authorization", "Bearer "+key)
		client := http.Client{Timeout: 12 * time.Second}
		res, e := client.Do(req)
		must(e)
		defer res.Body.Close()
		raw, e := io.ReadAll(res.Body)
		must(e)
		if res.StatusCode != 200 {
			panic(string(raw))
		}
		return string(raw)
	}
	var inv mesh.PairState
	must(json.Unmarshal([]byte(call("/api/node/pair/invite", `{"mode":"node"}`)), &inv))
	cmd := exec.Command(`.\BridgeTest.exe`, "setup")
	cmd.Stdin = strings.NewReader(llm.URL + "/v1\nlocaltest\n1\n" + gw.URL + "\nBridgeTest\ny\n" + inv.Code + "\n")
	cmd.Stdout = os.Stdout
	must(cmd.Run())
	dir := filepath.Join(d, "SwarmHQ-Bridge")
	profile := filepath.Join(dir, "profile.dpapi")
	must(os.Rename(profile, profile+".held"))
	offline.Store(true)
	worker := exec.Command(`.\BridgeTest.exe`, "headless")
	worker.Stdout = os.Stdout
	must(worker.Start())
	defer func() { worker.Process.Kill(); worker.Wait() }()
	wait := func(state string) {
		for i := 0; i < 150; i++ {
			b, _ := os.ReadFile(filepath.Join(dir, "worker.state"))
			if strings.Contains(string(b), fmt.Sprintf("pid=%d state=%s ", worker.Process.Pid, state)) {
				fmt.Println(state)
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		panic("timeout: " + state)
	}
	wait("waiting-profile")
	must(os.WriteFile(profile, []byte("invalid"), 0600))
	wait("waiting-dpapi-or-invalid-profile")
	must(os.Remove(profile))
	must(os.Rename(profile+".held", profile))
	wait("waiting-model")
	offline.Store(false)
	wait("ready")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	duplicate := exec.CommandContext(ctx, `.\BridgeTest.exe`, "headless")
	if err := duplicate.Run(); err == nil || duplicate.ProcessState == nil || duplicate.ProcessState.ExitCode() != 2 {
		panic("duplicate worker was not rejected")
	}
	gatewayOffline.Store(true)
	wait("waiting-gateway")
	gatewayOffline.Store(false)
	wait("ready")
	offline.Store(true)
	wait("waiting-model")
	var hidden struct{ Data []any }
	must(json.Unmarshal([]byte(call("/v1/models", "")), &hidden))
	if len(hidden.Data) != 0 {
		panic("model not withdrawn")
	}
	offline.Store(false)
	wait("ready")
	var models struct{ Data []struct{ ID string } }
	for i := 0; i < 60; i++ {
		must(json.Unmarshal([]byte(call("/v1/models", "")), &models))
		if len(models.Data) > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if len(models.Data) != 1 || !strings.HasSuffix(models.Data[0].ID, "/Local/demo") {
		panic("unexpected catalog")
	}
	resp := call("/v1/chat/completions", `{"messages":[{"role":"user","content":"Hi"}],"model":"`+models.Data[0].ID+`"}`)
	if !strings.Contains(resp, "HELLO") {
		panic(resp)
	}
	fmt.Println("\nPASS: pairing, DPAPI, singleton, gateway recovery, catalog, local auth, SSE -> HELLO")
}
