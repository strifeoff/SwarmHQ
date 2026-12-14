// Command agentum-gateway runs the private broker behind a TLS reverse proxy.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"agentum/internal/gateway"
	"agentum/internal/mesh"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8787", "loopback HTTP listener behind Caddy")
	dir := flag.String("state", ".gateway", "private storage if AGENTUM_DATABASE_URL is unset")
	group := flag.String("group", "default", "isolated sharing group")
	kind := flag.String("kind", "", "client or node")
	issue := flag.String("issue", "", "create/rotate a scoped key and print it once")
	revoke := flag.String("revoke", "", "revoke a client/node ID")
	foreman := flag.String("foreman", "", "optional model for /v1 orchestrator (node/provider/model)")
	flag.Parse()
	s, err := gateway.Open(*dir, os.Getenv("AGENTUM_DATABASE_URL"))
	if err != nil {
		log.Fatal(err)
	}
	defer s.Close()
	if *issue != "" || *revoke != "" {
		if *issue != "" && *revoke != "" {
			log.Fatal("only one operation at a time")
		}
		token, err := s.Change(gateway.Principal{Group: *group, Kind: *kind, ID: *issue + *revoke}, *revoke != "")
		if err != nil {
			log.Fatal(err)
		}
		if token != "" {
			fmt.Println(token)
		}
		return
	}
	host, _, err := net.SplitHostPort(*addr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		log.Fatal("use a loopback address and a TLS reverse proxy")
	}
	gw := gateway.New(s)
	gw.Foreman = *foreman
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	server := &http.Server{Addr: *addr, Handler: gw.Handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: mesh.Lifetime + time.Minute, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32768}
	go func() { <-ctx.Done(); server.Close() }()
	log.Print("Agentum Gateway listening on ", *addr)
	if err := server.ListenAndServe(); err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
