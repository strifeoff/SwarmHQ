// Package uiserver serves the Agentum web interface: it hands out the embedded
// front end, exposes the running project through a small JSON API, and streams
// the events of the slots as Server-Sent Events. It is built for one user on
// one machine, so it keeps to the loopback interface: a request whose Host or
// Origin is foreign is rejected, every API call must carry the session token
// printed in the interface URL, and no request is ever redirected. The server
// uses no proxy and stores nothing on disk.
package uiserver

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"agentum/internal/agentlog"
	"agentum/internal/buildinfo"
	"agentum/internal/chatgptauth"
	"agentum/internal/core"
	"agentum/internal/keystore"
	"agentum/internal/modelstat"
	"agentum/internal/network"
	"agentum/internal/notify"
	"agentum/internal/orchestr"
	"agentum/internal/permissions"
	"agentum/internal/providers/usage"
	"agentum/internal/qwenauth"
	"agentum/internal/roles"
	"agentum/webui"
)

const (
	// maxPrompt bounds the text one question or task may carry.
	maxPrompt = 64 << 10
	// maxBody bounds every JSON request body.
	maxBody = 1 << 20
	// maxBodyWithAttachments bounds the one body that may carry file
	// attachments: up to 3 files of 8 MiB each on the data URL, so the whole
	// JSON stays under 24 MiB of base64 plus the prompt. A file carries the
	// same 8 MiB in front of Caddy (request_body max_size 8MiB); the extra
	// room is only for /api/chat, every other endpoint keeps maxBody.
	maxBodyWithAttachments = 24 << 20
	// replayEvents is how many journal events a new /api/events subscriber
	// receives before the live stream starts.
	replayEvents = 100
	// maxTasks is how many tasks the slots endpoint reports; the oldest ones
	// fall off, so the payload stays small during a long run.
	maxTasks = 100
	// eventPing keeps an idle event stream alive.
	eventPing = 25 * time.Second
	// confirmTimeout is how long run_command waits for an answer in the browser
	// before the command is refused.
	confirmTimeout = 5 * time.Minute
)

// Confirmer answers run_command requests. Ask blocks until the user answered or
// the question expired; Resolve delivers the answer given through the
// interface. *Broker satisfies it.
type Confirmer interface {
	Ask(command string) (bool, error)
	Resolve(id string, approved bool) bool
}

// Options builds a Server.
type Options struct {
	Foundation *LocalFoundation
	Network    *network.Manager
	// Project is the running project the interface drives; required.
	Project *orchestr.Project
	// Journal is the event source of /api/events; nil uses the project one.
	Journal *agentlog.Journal
	// Usage is the token accounting /api/usage reports; nil reports none.
	Usage *usage.Tracker
	// Confirm answers run_command; nil disables confirmations, and the tool
	// then reports that confirmation is unavailable.
	Confirm Confirmer
	// ApproveGate is the runtime auto-approval switch behind /api/approve;
	// nil disables the endpoints and the toggle stays off for the whole run.
	ApproveGate *ApproveGate
	// Ask carries the questions a role puts to the user through ask_user; nil
	// registers no asking, and the tool then reports that it cannot ask.
	Ask *Asker
	// Endpoint is the provider endpoint shown in the header.
	Endpoint string
	// Workspace is the workspace root, empty when the run has none.
	Workspace string
	// Run names the run in the header: the specification path or the single chat.
	Run string
	// SettingsPath is the settings file the interface reads and writes through
	// /api/settings; empty disables both endpoints.
	SettingsPath string
	// Perms is the command permission list /api/permissions edits; the same
	// instance must back the approval wrapper of the tools for a change to
	// take effect immediately. Nil disables the endpoints.
	Perms *permissions.List
	// RolesPath is the role file the interface reads and writes through
	// /api/roles; empty runs the roles read-only, mapped from the slots of
	// the project specification.
	RolesPath string
	// ProjectsPath is the project file the interface reads and writes through
	// /api/projects; empty means the specification owns the workspace, so the
	// project folders are read-only.
	ProjectsPath string
	// DialogsPath is the file the interface reads and writes the chat dialog
	// list through /api/dialogs; empty disables both endpoints. The file lives
	// in the state directory of the contour, so the dialogs survive a restart.
	DialogsPath string
	// PickFolder opens the system folder chooser behind /api/pick-folder, so the
	// project dialog can ask for a directory instead of the user typing it. Nil
	// disables the endpoint, and the interface keeps its manual path field.
	PickFolder func() (string, error)
	// ToolPool is the catalog /api/tools lists for the role editor; nil lists
	// no tools.
	ToolPool *core.ToolRegistry
	// SlotsBuilder, when set, turns a role document into the slot
	// specifications of the run the way the interface built them at the start.
	// /api/roles and /api/use then apply the document live through
	// SetRoles, and the program never restarts to follow the team. Nil keeps
	// the plain behaviour: the endpoints only save the document.
	SlotsBuilder func(doc *roles.Doc) ([]orchestr.SlotSpec, error)
	// KeyStore holds the API keys pasted in the interface; it keeps them out
	// of the settings file. Nil falls back to environment variables only.
	KeyStore *keystore.Store
	// ChatGPTAuth holds the ChatGPT subscription tokens behind the
	// /api/chatgpt endpoints; nil disables them.
	ChatGPTAuth *chatgptauth.Store
	// QwenAuth holds the Qwen sign-in tokens behind the /api/qwen endpoints;
	// nil disables them.
	QwenAuth *qwenauth.Store
	// AppearancePath is the file the display preference is stored in; empty
	// serves the default look and refuses to save.
	AppearancePath string
	// Models probes the model servers in the background so the role cards can
	// show whether each model is online, steady, or offline. Nil reports no
	// status.
	Models *modelstat.Checker
	// Notify sends the system notifications of the run and backs the
	// /api/notify endpoints; nil disables notifications entirely.
	Notify *notify.Notifier
	// Restart replaces the process with a run of the given contour; the
	// interface offers it through /api/contour. Empty disables the endpoint.
	Restart func(contour string)
	// Version and Commit are the build stamp the interface reports in
	// /api/info; empty values fall back to the buildinfo defaults.
	Version string
	Commit  string
	// Contour names the contour the run belongs to; empty is the stable one.
	Contour string
	// Token is the session token the API requires. An empty Token gets a random one.
	Token string
}

// Server is the HTTP front end of one running project. Use Handler to serve it.
type Server struct {
	foundation *LocalFoundation
	network    *network.Manager
	project    *orchestr.Project
	journal    *agentlog.Journal
	usage      *usage.Tracker
	confirm    Confirmer
	// approveGate backs /api/approve; nil when the run has no switch.
	approveGate *ApproveGate
	ask         *Asker
	token       string
	endpoint    string
	workspace   string
	runName     string
	settings    string
	perms       *permissions.List
	roles       string
	projects    string
	dialogs     string
	pickFunc    func() (string, error)
	pool        *core.ToolRegistry
	// buildSlots turns a role document into slot specifications for a live
	// application of the team; nil keeps the old behaviour.
	buildSlots func(doc *roles.Doc) ([]orchestr.SlotSpec, error)
	restart    func(string)
	keystore   *keystore.Store
	// chatgptAuth backs the /api/chatgpt sign-in endpoints; the login state
	// is guarded by chatgptMu so a second login is refused while one runs.
	chatgptAuth *chatgptauth.Store
	chatgptMu   sync.Mutex
	chatgptBusy bool
	chatgptErr  string
	// qwenAuth backs the /api/qwen sign-in endpoints, with its own guard.
	qwenAuth *qwenauth.Store
	qwenMu   sync.Mutex
	qwenBusy bool
	qwenErr  string
	// appearancePath is the display preference file; empty serves the default.
	appearancePath string
	models         *modelstat.Checker
	notifier       *notify.Notifier
	version        string
	commit         string
	contour        string
	assets         fs.FS

	repoMu  sync.Mutex
	mu      sync.Mutex
	locks   map[string]chan struct{}
	writers map[string]*sseWriter
}

// New prepares the server: it takes the event journal, gives every slot a
// streamer that forwards the fragments of the question being followed, and
// builds a session token when none was given.
func New(opts Options) (*Server, error) {
	if opts.Project == nil {
		return nil, errors.New("uiserver: a project is required")
	}
	journal := opts.Journal
	if journal == nil {
		journal = opts.Project.Journal()
	}
	token := strings.TrimSpace(opts.Token)
	if token == "" {
		generated, err := newToken()
		if err != nil {
			return nil, fmt.Errorf("uiserver: session token: %w", err)
		}
		token = generated
	}
	s := &Server{
		foundation:     opts.Foundation,
		network:        opts.Network,
		project:        opts.Project,
		journal:        journal,
		usage:          opts.Usage,
		confirm:        opts.Confirm,
		approveGate:    opts.ApproveGate,
		ask:            opts.Ask,
		token:          token,
		endpoint:       opts.Endpoint,
		workspace:      opts.Workspace,
		runName:        opts.Run,
		settings:       strings.TrimSpace(opts.SettingsPath),
		perms:          opts.Perms,
		roles:          strings.TrimSpace(opts.RolesPath),
		projects:       strings.TrimSpace(opts.ProjectsPath),
		dialogs:        strings.TrimSpace(opts.DialogsPath),
		pickFunc:       opts.PickFolder,
		pool:           opts.ToolPool,
		buildSlots:     opts.SlotsBuilder,
		restart:        opts.Restart,
		keystore:       opts.KeyStore,
		chatgptAuth:    opts.ChatGPTAuth,
		qwenAuth:       opts.QwenAuth,
		appearancePath: opts.AppearancePath,
		models:         opts.Models,
		notifier:       opts.Notify,
		version:        strings.TrimSpace(opts.Version),
		commit:         strings.TrimSpace(opts.Commit),
		contour:        strings.TrimSpace(opts.Contour),
		assets:         webui.Assets(),
		locks:          make(map[string]chan struct{}),
		writers:        make(map[string]*sseWriter),
	}
	// A run built without the stamping still reports a sane line.
	if s.version == "" {
		s.version = buildinfo.DefaultVersion
	}
	if s.commit == "" {
		s.commit = buildinfo.DefaultCommit
	}
	if s.contour == "" {
		s.contour = buildinfo.DefaultContour
	}
	s.bindChatSlots()
	s.watchNotify()
	return s, nil
}

// Reattach the chat stream after editing a team, including newly created
// slots. Preserve active locks when an existing role is edited.
func (s *Server) bindChatSlots() {
	for _, role := range s.project.Roles() {
		slot, ok := s.project.Slot(role)
		if !ok {
			continue
		}
		s.mu.Lock()
		if _, ok := s.locks[role]; !ok {
			s.locks[role] = make(chan struct{}, 1)
		}
		s.mu.Unlock()
		slot.SetStreamer(s.streamer(role))
	}
}

// Token returns the session token the API requires.
func (s *Server) Token() string { return s.token }

// Handler returns the HTTP handler of the interface: the JSON API under /api/
// and the embedded front end everywhere else, behind the loopback guard.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/info", s.handleInfo)
	if s.network != nil {
		mux.HandleFunc("GET /api/network", s.networkState)
		mux.HandleFunc("POST /api/network", s.networkSave)
		mux.HandleFunc("POST /api/network/test", s.networkSave)
		mux.HandleFunc("POST /api/network/pair/{op}", s.networkPair)
		mux.HandleFunc("GET /api/network/discover", s.networkDiscover)
	}
	mux.HandleFunc("GET /api/slots", s.handleSlots)
	if s.foundation != nil {
		s.foundation.routes(mux)
		mux.HandleFunc("GET /api/mcp", s.teamTools)
		mux.HandleFunc("POST /api/mcp", s.teamTools)
		mux.HandleFunc("POST /api/operator-link", s.operatorLink)
		mux.HandleFunc("POST /mcp", s.foundation.operator.serve)
	}
	mux.HandleFunc("POST /api/chat", s.handleChat)
	mux.HandleFunc("GET /api/role-image/{id}", serveRoleImage)
	mux.HandleFunc("GET /api/role-image-status", imageStatus)
	mux.HandleFunc("POST /api/spawn", s.handleSpawn)
	mux.HandleFunc("POST /api/cancel", s.handleCancel)
	mux.HandleFunc("POST /api/confirm", s.handleConfirm)
	mux.HandleFunc("GET /api/approve", s.handleApprove)
	mux.HandleFunc("POST /api/approve", s.handleApproveSet)
	mux.HandleFunc("POST /api/answer", s.handleAnswer)
	mux.HandleFunc("GET /api/usage", s.handleUsage)
	mux.HandleFunc("GET /api/events", s.handleEvents)
	mux.HandleFunc("GET /api/journal", s.handleJournal)
	mux.HandleFunc("GET /api/settings", s.handleGetSettings)
	mux.HandleFunc("POST /api/settings", s.handleSaveSettings)
	mux.HandleFunc("GET /api/permissions", s.handlePermissions)
	mux.HandleFunc("POST /api/permissions", s.handlePermissionsEdit)
	mux.HandleFunc("GET /api/notify", s.handleGetNotify)
	mux.HandleFunc("POST /api/notify", s.handleSaveNotify)
	mux.HandleFunc("POST /api/notify/test", s.handleNotifyTest)
	mux.HandleFunc("GET /api/roles", s.handleGetRoles)
	mux.HandleFunc("GET /api/roles/thinking", s.handleThinking)
	mux.HandleFunc("POST /api/roles", s.handleSaveRoles)
	mux.HandleFunc("GET /api/role-library", s.handleGetRoleLibrary)
	mux.HandleFunc("POST /api/role-library", s.handleSaveRoleLibrary)
	mux.HandleFunc("GET /api/dialogs", s.handleGetDialogs)
	mux.HandleFunc("POST /api/dialogs", s.handleSaveDialogs)
	mux.HandleFunc("GET /api/repo", s.handleRepo)
	mux.HandleFunc("POST /api/repo", s.handleRepo)
	mux.HandleFunc("GET /api/projects", s.handleGetProjects)
	mux.HandleFunc("POST /api/projects", s.handleAddProject)
	mux.HandleFunc("POST /api/projects/select", s.handleSelectProject)
	mux.HandleFunc("POST /api/projects/remove", s.handleRemoveProject)
	mux.HandleFunc("POST /api/pick-folder", s.handlePickFolder)
	mux.HandleFunc("GET /api/tools", s.handleTools)
	mux.HandleFunc("GET /api/providers", s.handleGetProviders)
	mux.HandleFunc("POST /api/providers", s.handleSaveProviders)
	mux.HandleFunc("GET /api/chatgpt/status", s.handleChatGPTStatus)
	mux.HandleFunc("POST /api/chatgpt/login", s.handleChatGPTLogin)
	mux.HandleFunc("POST /api/chatgpt/logout", s.handleChatGPTLogout)
	mux.HandleFunc("POST /api/chatgpt/models", s.handleChatGPTModels)
	mux.HandleFunc("GET /api/qwen/status", s.handleQwenStatus)
	mux.HandleFunc("POST /api/qwen/login", s.handleQwenLogin)
	mux.HandleFunc("POST /api/qwen/logout", s.handleQwenLogout)
	mux.HandleFunc("POST /api/qwen/models", s.handleQwenModels)
	mux.HandleFunc("/api/appearance", s.handleAppearance)
	mux.HandleFunc("POST /api/providers/models", s.handleProviderModels)
	mux.HandleFunc("POST /api/use", s.handleUse)
	mux.HandleFunc("POST /api/reasoning", s.handleReasoning)
	mux.HandleFunc("POST /api/contour", s.handleContour)
	mux.HandleFunc("/", s.handleStatic)
	return s.guard(mux)
}

// newToken returns a random session token in hexadecimal.
func newToken() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// setWriter installs the response stream of one slot, or removes it when w is nil.
func (s *Server) setWriter(role string, w *sseWriter) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if w == nil {
		delete(s.writers, role)
		return
	}
	s.writers[role] = w
}

// writer returns the response stream installed for one slot, if any.
func (s *Server) writer(role string) *sseWriter {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writers[role]
}

// claimSlot takes the exclusive right to stream one slot, reporting false when
// another question of that slot is already on its way.
func (s *Server) claimSlot(role string) (bool, func()) {
	s.mu.Lock()
	lock, ok := s.locks[role]
	s.mu.Unlock()
	if !ok {
		return false, nil
	}
	select {
	case lock <- struct{}{}:
		return true, func() { <-lock }
	default:
		return false, nil
	}
}

// decodeJSON reads one JSON request body. It reports false after answering the
// client, and never reads more than the allowed body size.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	return decodeJSONWithLimit(w, r, dst, maxBody)
}

// decodeJSONWithLimit reads one JSON request body under the given limit. It
// reports false after answering the client, and never reads more than
// limit+1 bytes, so an oversized body is refused instead of buffered whole.
func decodeJSONWithLimit(w http.ResponseWriter, r *http.Request, dst any, limit int64) bool {
	dec := json.NewDecoder(io.LimitReader(r.Body, limit+1))
	if err := dec.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "тело запроса не разобрано")
		return false
	}
	return true
}

// describe turns an internal error into a short Russian message for the interface.
func describe(err error) string {
	if err == nil {
		return ""
	}
	switch {
	case errors.Is(err, core.ErrStepLimit):
		return "модель слишком долго вызывала инструменты, лимит шагов исчерпан"
	case errors.Is(err, orchestr.ErrBudgetExceeded):
		return "Исчерпан бюджет токенов роли. Проверьте лимиты задачи и сессии в настройках роли."
	default:
		return err.Error()
	}
}

// clip bounds text to n runes and marks the cut with an ellipsis.
func clip(text string, n int) string {
	if len(text) <= n {
		return text
	}
	runes := []rune(text)
	if len(runes) > n {
		runes = runes[:n]
	}
	return string(runes) + "…"
}

// cleanPath reports whether the request path is already clean, so that the
// server never has to answer a request with a redirect.
func cleanPath(p string) bool { return path.Clean(p) == p }

// The sources the interface marks its tasks with. They tell the streamed answer
// of one question apart from the work of background tasks and of the
// orchestrator's own delegation.
const (
	// SourceChat marks the task that carries a question typed in the interface.
	SourceChat = "ui-chat"
	// SourceTask marks a background task started from the interface.
	SourceTask = "ui-task"
	// confirmSlot is the journal slot of the run_command questions.
	confirmSlot = "ui"
)
