package network

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"agentum/internal/core"
	"agentum/internal/mesh"
	"agentum/internal/providers/openai"
	"agentum/internal/providers/resolver"
)

var transport = &http.Client{
	Transport:     &http.Transport{IdleConnTimeout: time.Minute, TLSHandshakeTimeout: 8 * time.Second, MaxIdleConnsPerHost: 24},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func call(ctx context.Context, base, key, session, path string, input, output any) (int, error) {
	wait := 10 * time.Second
	if path == "/api/node/next" {
		wait += mesh.Poll
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	method := "GET"
	var body io.Reader
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			return 0, err
		}
		body = bytes.NewReader(data)
		method = "POST"
	}
	r, err := http.NewRequestWithContext(ctx, method, base+path, body)
	if err != nil {
		return 0, err
	}
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	if session != "" {
		r.Header.Set("X-Node-Session", session)
	}
	if input != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	res, err := transport.Do(r)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	code := res.StatusCode
	if code == 204 {
		return code, nil
	}
	if code != 200 {
		switch code {
		case 401, 403:
			return code, errors.New("Gateway отклонил ключ или его тип")
		case 409:
			return code, errors.New("конфликт регистрации узла или порядка фрагментов")
		case 410:
			return code, errors.New("задание уже закрыто")
		}
		return code, fmt.Errorf("Gateway HTTP %d", code)
	}
	if output != nil {
		err = json.NewDecoder(io.LimitReader(res.Body, mesh.MaxBody+65536)).Decode(output)
	}
	return code, err
}
func nodes(ctx context.Context, c Config) ([]mesh.Node, error) {
	var ns []mesh.Node
	_, err := call(ctx, c.URL, c.ClientKey, "", "/api/nodes", nil, &ns)
	return ns, err
}
func pause(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

type worker struct {
	manager    *Manager
	cfg        Config
	session    string
	mu         sync.Mutex
	self       mesh.Node
	ready      bool
	cloudReady bool
	running    map[string]context.CancelFunc
	recent     map[string]time.Time
}

func (w *worker) rpc(ctx context.Context, path string, input, output any) (int, error) {
	return call(ctx, w.cfg.URL, w.cfg.NodeKey, w.session, "/api/node/"+path, input, output)
}
func (w *worker) status(note string, err error) {
	w.mu.Lock()
	n := w.self
	n.Busy = len(w.running)
	w.mu.Unlock()
	m := w.manager
	m.mu.Lock()
	defer m.mu.Unlock()
	m.self = n
	m.status = note
	m.diagnostic = ""
	if err != nil {
		m.diagnostic = err.Error()
	}
}
func (m *Manager) run(ctx context.Context, c Config) {
	w := &worker{cfg: c, manager: m, session: mesh.ID(), running: map[string]context.CancelFunc{}, recent: map[string]time.Time{}, self: mesh.Node{Name: c.Device, Limit: c.Limit}}
	var wg sync.WaitGroup
	for i := 0; i < c.Limit; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); w.poll(ctx) }()
	}
	defer func() {
		wg.Wait()
		leave, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _ = w.rpc(leave, "leave", struct{}{}, nil)
	}()
	var refresh time.Time
	backoff := time.Second
	for ctx.Err() == nil {
		if !c.Paused && len(c.Shares) > 0 && time.Since(refresh) > 25*time.Second {
			// Advertise only selected models that the local server actually lists.
			var available []mesh.Model
			items, _ := m.Discover(ctx)
			for _, offer := range c.Shares {
				for _, found := range items {
					if found.ID == offer.ID {
						if found.Context > 0 && (offer.Context == 0 || found.Context < offer.Context) {
							offer.Context = found.Context
						}
						available = append(available, offer)
						break
					}
				}
			}
			w.mu.Lock()
			w.self.Models = available
			w.mu.Unlock()
			refresh = time.Now()
		}
		var metrics *mesh.Resources
		if c.ShareMetrics || c.hasLimits() {
			metrics = ReadResources(ctx)
		}
		offers, offerErr := m.offers(c.Cloud)
		w.mu.Lock()
		w.self.Protocol = 1
		if c.ShareMetrics {
			w.self.Resources = metrics
		}
		w.self.Paused = c.Paused || c.LocalFirst && m.local.Load() > 0 || !c.permits(metrics)
		h := mesh.Hello{Session: w.session, Node: w.self, Cloud: offers}
		for id := range w.running {
			h.Running = append(h.Running, id)
		}
		for id, at := range w.recent {
			if time.Since(at) > mesh.Lifetime {
				delete(w.recent, id)
			}
		}
		w.mu.Unlock()
		start := time.Now()
		var ack mesh.Ack
		_, err := w.rpc(ctx, "heartbeat", h, &ack)
		w.mu.Lock()
		w.ready = err == nil
		w.cloudReady = err == nil && ack.CloudAccess && len(offers) > 0
		if err == nil {
			w.self.ID = ack.ID
			w.self.RTT = time.Since(start).Milliseconds()
			for _, id := range ack.Cancel {
				if cancel := w.running[id]; cancel != nil {
					cancel()
				}
			}
		}
		w.mu.Unlock()
		if err != nil {
			w.status("Переподключение…", err)
			pause(ctx, backoff)
			backoff = min(12*time.Second, backoff*2)
			continue
		}
		backoff = time.Second
		state := "Узел подключён"
		if h.Node.Paused {
			state = "Приём приостановлен"
		} else if len(h.Node.Models)+len(offers) == 0 {
			state = "Нет доступных моделей"
		}
		if len(c.Cloud) > 0 && !ack.CloudAccess {
			offerErr = errors.New(updateGateway)
		}
		w.status(state, offerErr)
		pause(ctx, 4*time.Second)
	}
}
func (w *worker) poll(ctx context.Context) {
	for ctx.Err() == nil {
		w.mu.Lock()
		can := w.ready && !w.self.Paused && (len(w.self.Models) > 0 || w.cloudReady)
		w.mu.Unlock()
		if !can || w.cfg.LocalFirst && w.manager.local.Load() != 0 {
			pause(ctx, 400*time.Millisecond)
			continue
		}
		var job mesh.Work
		code, err := w.rpc(ctx, "next", nil, &job)
		if err != nil {
			pause(ctx, time.Second)
			continue
		}
		if code == 204 {
			continue
		}
		if !mesh.Identifier.MatchString(job.ID) {
			pause(ctx, time.Second)
			continue
		}
		w.mu.Lock()
		if _, ok := w.recent[job.ID]; ok {
			w.mu.Unlock()
			pause(ctx, 200*time.Millisecond)
			continue
		}
		task, cancel := core.WatchStream(ctx, mesh.StreamLimits(), nil)
		w.recent[job.ID] = time.Now()
		w.running[job.ID] = cancel
		w.mu.Unlock()
		start := time.Now()
		tokens, output, err := w.generate(task, job)
		cancel()
		w.mu.Lock()
		delete(w.running, job.ID)
		if err == nil {
			w.self.Completed++
			w.self.Tokens += int64(tokens)
			w.self.Speed = float64(output) / time.Since(start).Seconds()
		}
		w.mu.Unlock()
	}
}

// A frame is acknowledged by sequence number. If an acknowledgement is lost,
// retransmitting the same frame cannot append its events a second time.
func (w *worker) send(ctx context.Context, id string, p mesh.Packet) error {
	var err error
	for attempt := 0; attempt < 4; attempt++ {
		var code int
		code, err = w.rpc(ctx, "result/"+id, p, nil)
		if err == nil || code >= 400 && code < 500 && code != 429 || ctx.Err() != nil {
			return err
		}
		pause(ctx, time.Duration(1<<attempt)*200*time.Millisecond)
	}
	return err
}
func (w *worker) generate(ctx context.Context, job mesh.Work) (int, int, error) {
	req := job.Request
	fail := func(msg string) (int, int, error) {
		_ = w.send(ctx, job.ID, mesh.Packet{Done: true, Error: msg})
		return 0, 0, errors.New(msg)
	}
	var share *mesh.Model
	var grant Grant
	var personal bool
	if w.cfg.LocalFirst && w.manager.local.Load() != 0 || w.cfg.hasLimits() && !w.cfg.permits(ReadResources(ctx)) {
		return fail("worker resource limit")
	}
	for i := range w.cfg.Shares {
		if w.cfg.Shares[i].ID == req.Model {
			share = &w.cfg.Shares[i]
			break
		}
	}
	for i := range w.cfg.Cloud {
		s := &w.cfg.Cloud[i]
		if s.Model.ID != req.Model {
			continue
		}
		w.mu.Lock()
		ready := w.cloudReady
		w.mu.Unlock()
		g, allowed := s.grant(job.ClientID)
		if !ready || !allowed {
			return fail("облачная модель недоступна клиенту")
		}
		share, grant = &s.Model, g
		personal = s.Personal
		break
	}
	if share == nil || w.cfg.Paused {
		return fail("model not shared")
	}
	msgs, err := req.Decode()
	if err != nil {
		return fail("invalid input")
	}
	for _, msg := range msgs {
		if len(msg.Images) != 0 && !share.Vision {
			return fail("vision not enabled")
		}
	}
	if !share.Tools && len(req.Tools) > 0 {
		return fail("function calling not enabled for model")
	}
	if share.Context > 0 && core.MessagesTokens(msgs) > share.Context {
		return fail("context limit")
	}
	var p resolver.ProviderConfig
	var client generator
	if personal {
		p, client, err = w.manager.personalSource(req.Model)
		if err != nil {
			if strings.HasPrefix(req.Model, claudePrefix) {
				return fail(claudeLogin)
			}
			return fail("личный доступ недоступен. Проверьте вход в ChatGPT и настройки на узле")
		}
	} else if share.Cloud {
		p, err = w.manager.cloudSource(req.Model)
		if err == nil {
			client, err = w.manager.cloudClient(p)
		}
	} else {
		p, err = w.manager.source(req.Model)
		if err == nil {
			client, err = w.manager.localClient(p)
		}
	}
	if err != nil {
		return fail("провайдер узла недоступен")
	}
	for w.cfg.LocalFirst && w.manager.local.Load() > 0 {
		if !pause(ctx, 150*time.Millisecond) {
			return 0, 0, ctx.Err()
		}
	}
	var hold reservation
	if share.Cloud {
		hold, err = w.manager.reserve(req, msgs, p, grant)
		if err != nil {
			return fail(err.Error())
		}
		req.Sampling = hold.sampling
	}
	ctx, cancel := context.WithCancel(ctx)
	stopped := make(chan struct{})
	defer func() { cancel(); <-stopped }()
	events := make(chan core.StreamEvent, 128)
	finished := make(chan error, 1)
	var usage openai.Usage
	go func() {
		defer close(stopped)
		defer close(events)
		replyBytes := 0
		runErr := client.Generate(core.WithReasoning(ctx, req.Reasoning), strings.TrimPrefix(req.Model, p.Name+"/"), msgs, req.Tools, req.Sampling, func(e core.StreamEvent) error {
			replyBytes += len(e.Text) + len(e.Arguments) + len(e.Name)
			core.StreamFragment(ctx, e)
			select {
			case events <- e:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}, func(u openai.Usage) { usage = u })
		estimated := false
		if usage.PromptTokens <= 0 || usage.PromptTokens > 100000000 {
			usage.PromptTokens = core.MessagesTokens(msgs)
			if share.Cloud {
				usage.PromptTokens = hold.input
			}
			estimated = true
		}
		if usage.CompletionTokens <= 0 || usage.CompletionTokens > 100000000 {
			usage.CompletionTokens = (replyBytes + 3) / 4
			estimated = true
		}
		if share.Cloud {
			if runErr != nil && replyBytes == 0 && estimated && ctx.Err() == nil {
				usage = openai.Usage{}
			}
			if e := w.manager.settle(hold, p, usage, estimated, runErr != nil); e != nil {
				runErr = e
			}
		}
		finished <- runErr
	}()
	packet := mesh.Packet{}
	timer := time.NewTicker(60 * time.Millisecond)
	defer timer.Stop()
	flush := func() error {
		err := w.send(ctx, job.ID, packet)
		packet.Seq++
		packet.Events = nil
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return 0, 0, ctx.Err()
		case ev, ok := <-events:
			if !ok {
				err := <-finished
				packet.Done = true
				if err != nil {
					packet.Error = "модель узла не ответила"
					switch {
					case err.Error() == accountError:
						packet.Error = accountError
					case errors.Is(err, errClaudeTool):
						packet.Error = errClaudeTool.Error()
					case p.Auth == "claude-code":
						packet.Error = "Claude Code на узле не завершил запрос. Проверьте версию CLI, вход и лимиты подписки"
					case strings.Contains(err.Error(), "401"), strings.Contains(err.Error(), "403"):
						packet.Error = "проверьте API-ключ и доступ к модели на узле"
						if personal {
							packet.Error = "проверьте вход в ChatGPT и доступ к модели на узле"
						}
					case strings.Contains(err.Error(), "429"):
						packet.Error = "превышен лимит провайдера узла"
					}
				}
				packet.Usage = &usage
				if e := flush(); e != nil {
					return 0, 0, e
				}
				return usage.PromptTokens + usage.CompletionTokens, usage.CompletionTokens, err
			}
			packet.Events = append(packet.Events, ev)
			if len(packet.Events) < 64 && packet.Seq > 0 {
				continue
			}
		case <-timer.C:
			if len(packet.Events) == 0 {
				continue
			}
		}
		if err := flush(); err != nil {
			return 0, 0, err
		}
	}
}
