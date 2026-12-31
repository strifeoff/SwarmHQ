package network

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"agentum/internal/gateway"
	"agentum/internal/mesh"
)

func TestPairManager(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("DPAPI integration")
	}
	s, err := gateway.Open(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p := gateway.Principal{Group: "home", Kind: "node", ID: "pc1"}
	key, err := s.Change(p, false)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetOwner(p); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(gateway.New(s).Handler())
	t.Cleanup(server.Close)
	ctx := t.Context()
	owner := cloudManager(t, t.TempDir())
	cfg := owner.Mode()
	cfg.Mode = "node"
	cfg.NodeKey = key
	cfg.URL = server.URL
	cfg.Device = "PC1"
	if err = owner.Save(cfg); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"mixed", "node", "client"} {
		dir := t.TempDir()
		m := cloudManager(t, dir)
		invite, err := owner.Pair(ctx, "invite", PairAction{PairRequest: mesh.PairRequest{Mode: mode}})
		if err != nil {
			t.Fatal(err)
		}
		joined, err := m.Pair(ctx, "join", PairAction{URL: server.URL, PairRequest: mesh.PairRequest{Mode: mode, Code: invite.Code, Name: "Новый компьютер"}})
		if err != nil {
			t.Fatal(err)
		}
		if joined.ID == "" {
			t.Fatal("missing id")
		}
		c := m.Mode()
		if c.Mode != mode || len(c.Cloud)+len(c.Shares) != 0 || c.NodeKey != "" || c.ClientKey != "" {
			t.Fatal("unexpected grants")
		}
		if err = m.Save(c); err != nil {
			t.Fatal(err)
		}
		m.Close()
		data, err := os.ReadFile(filepath.Join(dir, "network.json"))
		if err != nil || strings.Contains(string(data), "ag_") || strings.Contains(string(data), invite.Code) {
			t.Fatal("credential leaked")
		}
		m = cloudManager(t, dir)
		if m.Mode().Mode != mode || m.Test(ctx, m.Mode()) != nil {
			t.Fatal("failed to restore", mode)
		}
		devices, err := owner.Pair(ctx, "list", PairAction{})
		if err != nil || !devices.Owner || len(devices.Devices) != 2 {
			t.Fatal("missing device", err)
		}
		if _, err = owner.Pair(ctx, "revoke", PairAction{PairRequest: mesh.PairRequest{ID: joined.ID}}); err != nil {
			t.Fatal(err)
		}
		if m.Test(ctx, m.Mode()) == nil {
			t.Fatal("revoked device allowed")
		}
		m.Close()
	}
}
