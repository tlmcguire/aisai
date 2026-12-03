// Package server exposes the AISAI backend over HTTP and WebSocket.
//
// The server listens on a Unix domain socket (or a named pipe on Windows) so
// the API is never reachable from the network. The legacy implementation ran
// a Flask debug server bound to 0.0.0.0, which exposed an interactive
// debugger on every published port.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tlmcguire/aisai/internal/audit"
	"github.com/tlmcguire/aisai/internal/config"
	"github.com/tlmcguire/aisai/internal/debug"
	"github.com/tlmcguire/aisai/internal/diagnostics"
	"github.com/tlmcguire/aisai/internal/findings"
	"github.com/tlmcguire/aisai/internal/gitsrc"
	"github.com/tlmcguire/aisai/internal/index"
	"github.com/tlmcguire/aisai/internal/link"
	"github.com/tlmcguire/aisai/internal/llm"
	"github.com/tlmcguire/aisai/internal/model"
	"github.com/tlmcguire/aisai/internal/patch"
	"github.com/tlmcguire/aisai/internal/pypi"
	"github.com/tlmcguire/aisai/internal/registry"
	"github.com/tlmcguire/aisai/internal/sast"
	"github.com/tlmcguire/aisai/internal/sbom"
	"github.com/tlmcguire/aisai/internal/scan"
	"github.com/tlmcguire/aisai/internal/terminal"
	"github.com/tlmcguire/aisai/internal/version"
)

// Server wires the HTTP routes to the audit manager and the stores.
type Server struct {
	diagnostics    *diagnostics.Store
	activeChecks   sync.Map
	activeRechecks sync.Map
	cfg            *config.Config
	hub            *Hub
	manager        *audit.Manager
	store          *findings.Store
	llm            llm.Provider
	models         *llm.Models
	index          IndexStore
	chat           ChatEngine
	approvals      approvalBook
	chatFactory    ChatFactory
	patches        PatchApplier
	pypi           *pypi.Client
	registries     *registry.Set
	scanner        ScannerImporter
	scannerRuns    sync.Map
	mcpActivity    bool
	terminals      *terminal.Manager
	jobs           sync.Map // job id -> jobStatus
	terminalsOnce  sync.Once
	debugger       *debug.Manager
	debuggerOnce   sync.Once
	started        time.Time
}

// IndexStore is the subset of the index API the server needs.
type IndexStore interface {
	AddChunks(auditID string, chunks []model.Chunk) error
	Status(auditID string) (index.Status, error)
	Embed(ctx context.Context, auditID string, provider llm.Provider, model string, progress func(done, total int)) error
}

// ChatEngine is the subset of the chat API the server needs.
type ChatEngine interface {
	Ask(ctx context.Context, req ChatRequest, emit func(token string)) (*ChatResult, error)
}

// ChatFactory builds a chat engine bound to one audit.
//
// The chat's tool runner needs the audit id, which is only known per
// request, so the engine is built per audit rather than once at startup.
type ChatFactory func(auditID string) ChatEngine

// ChatRequest is a chat turn.
type ChatRequest struct {
	AuditID  string
	Question string
	History  []llm.Message
	// Selection is code the user selected and is asking about.
	Selection *ChatSelection
	// OnStep, when set, receives the model's thinking and tool calls.
	OnStep func(ChatStep)
	// Approve asks the user whether the tool call with this step id may run.
	Approve func(ctx context.Context, stepID string) (bool, error)
}

// ChatStep is one thing the model did besides writing the answer.
type ChatStep struct {
	Kind   string         `json:"kind"` // thinking | tool | tool_result
	Think  string         `json:"think,omitempty"`
	ID     string         `json:"id,omitempty"`
	Name   string         `json:"name,omitempty"`
	Args   map[string]any `json:"args,omitempty"`
	Output string         `json:"output,omitempty"`
	Error  string         `json:"error,omitempty"`
	// Summary describes a call that awaits approval; Approved is the answer.
	Summary  string `json:"summary,omitempty"`
	Approved bool   `json:"approved,omitempty"`
}

// ChatSelection is a piece of code selected in the editor.
type ChatSelection struct {
	File      string `json:"file"`
	StartLine int    `json:"startLine"`
	EndLine   int    `json:"endLine"`
	Text      string `json:"text"`
}

// ChatResult is the outcome of a chat turn.
type ChatResult struct {
	Answer     string
	Citations  []ChatCitation
	ChunksUsed []model.Chunk
}

// ChatCitation is a file:line reference produced by the chat.
type ChatCitation struct {
	File   string
	Line   int
	Symbol string
}

// PatchApplier applies a unified diff inside an audit workspace.
type PatchApplier interface {
	Apply(ctx context.Context, root, path, unified string) error
	Changes(ctx context.Context, root string) ([]patch.AppliedPatch, error)
	// Revert restores the pre-patch contents of a file. It reports whether
	// there was a change to revert.
	Revert(ctx context.Context, root, path string) (bool, error)
	// PatchSeries renders every un-reverted change as one unified diff.
	PatchSeries(ctx context.Context, root string) (string, error)
}

// Options configures a Server.
type Options struct {
	Config  *config.Config
	Manager *audit.Manager
	Store   *findings.Store
	LLM     llm.Provider
	// Models holds the models in use. When it is nil, a set is built from
	// the configuration.
	Models      *llm.Models
	Index       IndexStore
	Chat        ChatEngine
	ChatFactory ChatFactory
	Patches     PatchApplier
	// PyPI resolves package names for the package picker. It is optional:
	// without it the picker falls back to what the user types.
	PyPI *pypi.Client
	// Registries are the package indexes of every supported ecosystem.
	Registries *registry.Set
	Scanner    ScannerImporter
}

// New creates a server.
func New(opts Options) *Server {
	if opts.Config.Offline {
		_, loopback := opts.LLM.(*llm.LoopbackOllama)
		if !opts.Config.OfflineOllamaEnabled() || !loopback {
			opts.LLM = nil
			opts.Chat = nil
			opts.ChatFactory = nil
		}
		opts.Scanner = nil
	}
	models := opts.Models
	if models == nil {
		models = llm.NewModels(
			opts.Config.ChatModel,
			opts.Config.ScanModel,
			opts.Config.EmbedModel,
			opts.Config.NumCtx,
			opts.Config.KeepAlive,
		)
	}
	s := &Server{
		cfg:         opts.Config,
		hub:         NewHub(),
		diagnostics: diagnostics.NewStore(filepath.Join(opts.Config.Workspace, "diagnostics")),
		manager:     opts.Manager,
		store:       opts.Store,
		llm:         opts.LLM,
		models:      models,
		index:       opts.Index,
		chat:        opts.Chat,
		chatFactory: opts.ChatFactory,
		patches:     opts.Patches,
		pypi:        opts.PyPI,
		registries:  opts.Registries,
		scanner:     opts.Scanner,
		started:     time.Now(),
	}
	return s
}

// Models returns the model set the server is using.
func (s *Server) Models() *llm.Models { return s.models }

// Hub exposes the event hub so the manager can emit progress.
func (s *Server) Hub() *Hub { return s.hub }

// SetManager attaches the audit manager.
//
// The manager is created after the server because the manager's event
// emitter needs the server's hub.
func (s *Server) SetManager(m *audit.Manager) { s.manager = m }

// SetChatFactory installs the per-audit chat engine factory.
func (s *Server) SetChatFactory(f ChatFactory) { s.chatFactory = f }

// Handler returns the configured HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/config", s.handleConfig)
	mux.HandleFunc("GET /api/config/mcp/activity", s.handleMCPActivity)
	mux.HandleFunc("POST /api/config/web-search", s.handleSetWebSearch)
	mux.HandleFunc("POST /api/config/nvd", s.handleSetNVD)
	mux.HandleFunc("GET /api/providers", s.handleProviders)
	mux.HandleFunc("POST /api/providers/test", s.handleProviderTest)
	mux.HandleFunc("POST /api/providers", s.handleSetProvider)

	// The model picker: list the installed models, choose them, and
	// release them from memory.
	mux.HandleFunc("GET /api/models", s.handleModels)
	mux.HandleFunc("POST /api/models", s.handleSetModels)
	mux.HandleFunc("POST /api/models/unload", s.handleUnloadModels)

	mux.HandleFunc("GET /api/packages", s.handlePackageLookup)
	mux.HandleFunc("GET /api/packages/search", s.handlePackageSearch)
	mux.HandleFunc("GET /api/ecosystems", s.handleEcosystems)
	mux.HandleFunc("GET /api/packages/link", s.handleLink)

	mux.HandleFunc("POST /api/audits", s.handleCreateAudit)
	mux.HandleFunc("GET /api/audits", s.handleListAudits)
	mux.HandleFunc("GET /api/audits/{id}", s.handleGetAudit)
	mux.HandleFunc("GET /api/audits/{id}/graph", s.handleGraph)
	mux.HandleFunc("GET /api/audits/{id}/checks", s.handleListChecks)
	mux.HandleFunc("POST /api/audits/{id}/checks/run", s.handleRunChecks)
	mux.HandleFunc("POST /api/audits/{id}/diagnostics/parse", s.handleParseDiagnostics)
	mux.HandleFunc("GET /api/audits/{id}/files", s.handleFiles)
	mux.HandleFunc("GET /api/audits/{id}/file", s.handleFile)
	mux.HandleFunc("GET /api/audits/{id}/ast", s.handleAST)
	mux.HandleFunc("GET /api/audits/{id}/chunks", s.handleChunks)

	mux.HandleFunc("GET /api/audits/{id}/findings", s.handleListFindings)
	mux.HandleFunc("GET /api/audits/{id}/external-scanner", s.handleScannerStatus)
	mux.HandleFunc("POST /api/audits/{id}/external-scanner", s.handleScannerImport)
	mux.HandleFunc("GET /api/audits/{id}/findings/{fid}", s.handleGetFinding)
	mux.HandleFunc("POST /api/audits/{id}/findings/{fid}/state", s.handleSetFindingState)
	mux.HandleFunc("POST /api/audits/{id}/scan", s.handleScan)
	mux.HandleFunc("GET /api/audits/{id}/jobs/{job}", s.handleJob)

	mux.HandleFunc("PUT /api/audits/{id}/file", s.handleSaveFile)
	mux.HandleFunc("POST /api/audits/{id}/complete", s.handleComplete)
	mux.HandleFunc("POST /api/audits/{id}/edit-selection", s.handleEditSelection)
	mux.HandleFunc("POST /api/audits/{id}/propose-fix", s.handleProposeFix)
	mux.HandleFunc("POST /api/audits/{id}/apply-patch", s.handleApplyPatch)
	mux.HandleFunc("POST /api/audits/{id}/reject-patch", s.handleRejectPatch)
	mux.HandleFunc("POST /api/audits/{id}/revert-patch", s.handleRevertPatch)
	mux.HandleFunc("GET /api/audits/{id}/changes", s.handleChanges)
	mux.HandleFunc("DELETE /api/audits/{id}/workspace", s.handleDeleteWorkspace)
	mux.HandleFunc("GET /api/audits/{id}/changes.patch", s.handleChangesPatch)

	mux.HandleFunc("POST /api/audits/{id}/index", s.handleIndex)
	mux.HandleFunc("GET /api/audits/{id}/index/status", s.handleIndexStatus)

	mux.HandleFunc("POST /api/audits/{id}/advisories", s.handleFetchAdvisories)
	mux.HandleFunc("POST /api/audits/{id}/historical", s.handleResolveHistorical)
	mux.HandleFunc("DELETE /api/audits/{id}/historical", s.handleClearHistorical)
	mux.HandleFunc("GET /api/audits/{id}/advisories", s.handleListAdvisories)
	mux.HandleFunc("GET /api/audits/{id}/advisories/checks", s.handleAdvisoryChecks)
	mux.HandleFunc("GET /api/audits/{id}/advisories/diff", s.handleAdvisoryDiff)
	mux.HandleFunc("POST /api/audits/{id}/advisories/recheck", s.handleAdvisoryRecheck)
	mux.HandleFunc("GET /api/advisories/notifications", s.handleAdvisoryNotifications)
	mux.HandleFunc("POST /api/advisories/notifications/read", s.handleReadAdvisoryNotifications)
	mux.HandleFunc("GET /api/advisories/status", s.handleAdvisoryStatus)

	mux.HandleFunc("POST /api/terminals", s.handleOpenTerminal)
	mux.HandleFunc("POST /api/terminals/{id}/input", s.handleTerminalInput)
	mux.HandleFunc("POST /api/terminals/{id}/resize", s.handleTerminalResize)
	mux.HandleFunc("DELETE /api/terminals/{id}", s.handleCloseTerminal)
	mux.HandleFunc("DELETE /api/terminals", s.handleCloseAllTerminals)

	mux.HandleFunc("POST /api/debug", s.handleStartDebug)
	mux.HandleFunc("POST /api/debug/{id}/command", s.handleDebugCommand)
	mux.HandleFunc("DELETE /api/debug/{id}", s.handleStopDebug)

	mux.HandleFunc("POST /api/chat", s.handleChat)
	mux.HandleFunc("POST /api/chat/title", s.handleChatTitle)
	mux.HandleFunc("POST /api/chat/approvals/{id}", s.handleChatApproval)
	mux.HandleFunc("GET /api/chat/capabilities", s.handleChatCapabilities)

	mux.HandleFunc("GET /api/audits/{id}/export", s.handleExport)

	mux.HandleFunc("GET /ws", s.handleWebSocket)

	var handler http.Handler = mux
	if s.cfg.Offline {
		handler = offlineRoutes(mux, s.cfg.OfflineOllamaEnabled() && s.llm != nil)
	}
	return withLogging(withRecover(handler))
}

// ---------------------------------------------------------------- helpers

// apiError is the error envelope defined in docs/API.md.
type apiError struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("server: write response: %v", err)
	}
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	var e apiError
	e.Error.Code = code
	e.Error.Message = msg
	writeJSON(w, status, e)
}

// fail maps an internal error onto an HTTP status and a stable error code.
func fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, audit.ErrOffline):
		writeError(w, http.StatusForbidden, "offline", err.Error())
	case errors.Is(err, findings.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "not found")
	case errors.Is(err, audit.ErrNoAdvisorySource):
		writeError(w, http.StatusServiceUnavailable, "disabled", "advisory lookups are disabled by configuration")
	case errors.Is(err, audit.ErrBadSource):
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
	case strings.Contains(err.Error(), "escapes the audit workspace"):
		writeError(w, http.StatusBadRequest, "path_escape", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
	}
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if r.Body == nil {
		writeError(w, http.StatusBadRequest, "bad_request", "request body is required")
		return false
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request body: "+err.Error())
		return false
	}
	return true
}

// ---------------------------------------------------------------- handlers

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	providers := s.providerInfos(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"version":       version.Short(),
		"workspace":     s.cfg.Workspace,
		"offline":       s.cfg.Offline,
		"uptimeSeconds": int(time.Since(s.started).Seconds()),
		"providers":     providers,
	})
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	redacted := s.cfg.Redacted()
	// The renderer reads the configuration from a "config" key. The API key
	// is never included: only the redacted configuration is exposed.
	writeJSON(w, http.StatusOK, map[string]any{
		"config": map[string]any{
			"workspace":   redacted.Workspace,
			"offline":     redacted.Offline,
			"providers":   s.providerInfos(r.Context()),
			"ollamaUrl":   strings.Join(redacted.OllamaURLs, ","),
			"nvdEnabled":  !redacted.Offline && redacted.NVDEnabled,
			"chatModel":   s.models.Chat(),
			"embedModel":  s.models.Embed(),
			"scanModel":   s.models.Scan(),
			"numCtx":      s.models.NumCtx(),
			"keepAlive":   s.models.KeepAlive(),
			"disableLlm":  !redacted.LLMEnabled() || redacted.Offline && s.llm == nil,
			"webSearch":   !redacted.Offline && redacted.WebSearch,
			"byokBaseUrl": redacted.BYOKBaseURL,
			"byokModel":   redacted.BYOKModel,
		},
	})
}

// providerProbeTimeout bounds the health probe behind the provider list. A
// backend that is down must not hold the settings dialog for seconds.
const providerProbeTimeout = 1500 * time.Millisecond

func (s *Server) providerInfos(ctx context.Context) []model.ProviderInfo {
	if s.llm == nil {
		return []model.ProviderInfo{}
	}
	ctx, cancel := context.WithTimeout(ctx, providerProbeTimeout)
	defer cancel()
	return []model.ProviderInfo{probeProvider(ctx, s.llm)}
}

// probeProvider checks one provider and lists its models.
func probeProvider(ctx context.Context, p llm.Provider) model.ProviderInfo {
	info := model.ProviderInfo{ID: p.ID(), Kind: p.Kind()}
	if u, ok := p.(interface{ URL() string }); ok {
		info.URL = u.URL()
	}
	if err := p.Health(ctx); err != nil {
		info.Error = err.Error()
	} else {
		info.OK = true
		if models, err := p.Models(ctx); err == nil {
			info.Models = models
		}
	}
	return info
}

// providerRequest describes a backend the app wants to use or test.
type providerRequest struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	URL    string `json:"url"`
	Model  string `json:"model"`
	APIKey string `json:"apiKey"`
}

// build turns a provider request into a client.
func (s *Server) buildProvider(req providerRequest) llm.Provider {
	if req.Kind == "" || req.Kind == llm.KindOllama {
		return llm.NewOllama(llm.Options{
			URL: req.URL, Model: req.Model, NumCtx: s.models.NumCtx(),
			KeepAlive: s.models.KeepAlive(), Models: s.models, Timeout: 180 * time.Second,
		})
	}
	key := req.APIKey
	// A saved key is reused when the app switches back to the same service
	// without typing it again.
	if key == "" && req.Kind == s.cfg.ProviderKind {
		key = s.cfg.BYOKAPIKey
	}
	return llm.NewOpenAICompat(llm.Options{
		URL: req.URL, Model: req.Model, APIKey: key, Headers: llm.HostedHeaders(req.Kind, key),
		NumCtx: s.models.NumCtx(), Models: s.models, Timeout: 180 * time.Second,
	})
}

func (s *Server) handleProviders(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"providers": s.providerInfos(r.Context())})
}

func (s *Server) handleProviderTest(w http.ResponseWriter, r *http.Request) {
	var req providerRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.URL == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "url is required")
		return
	}
	if req.Kind == "" {
		req.Kind = llm.KindOllama
	}
	if !llm.IsProviderKind(req.Kind) {
		writeError(w, http.StatusBadRequest, "bad_request", "unknown provider kind "+req.Kind)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	info := probeProvider(ctx, llm.NewSwitchable(s.buildProvider(req), req.Kind, req.URL))
	// The renderer reads the result from a "provider" key, so the envelope
	// is part of the contract.
	writeJSON(w, http.StatusOK, map[string]any{"provider": info})
}

// handleSetProvider switches the backend that scans and chat use, and
// writes the choice to the configuration file so it survives a restart.
func (s *Server) handleSetProvider(w http.ResponseWriter, r *http.Request) {
	var req providerRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.Kind == "" {
		req.Kind = llm.KindOllama
	}
	if !llm.IsProviderKind(req.Kind) {
		writeError(w, http.StatusBadRequest, "bad_request", "unknown provider kind "+req.Kind)
		return
	}
	if strings.TrimSpace(req.URL) == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "url is required")
		return
	}
	sw, ok := s.llm.(*llm.Switchable)
	if !ok || s.cfg.DisableLLM {
		writeError(w, http.StatusServiceUnavailable, "disabled", "LLM features are disabled by configuration")
		return
	}
	hasSavedKey := req.Kind == s.cfg.ProviderKind && s.cfg.BYOKAPIKey != ""
	if llm.IsHostedKind(req.Kind) && req.APIKey == "" && !hasSavedKey {
		writeError(w, http.StatusBadRequest, "bad_request", "an API key is required for "+req.Kind)
		return
	}
	sw.Set(s.buildProvider(req), req.Kind, req.URL)
	if req.Model != "" {
		s.models.Set(req.Model, req.Model, s.models.Embed())
	}

	previousKind := s.cfg.ProviderKind
	s.cfg.ProviderKind = req.Kind
	if req.Kind == llm.KindOllama {
		s.cfg.OllamaURLs = []string{req.URL}
	} else {
		s.cfg.BYOKBaseURL = req.URL
		s.cfg.BYOKModel = req.Model
		if req.APIKey != "" {
			// Kept in memory only and never written to the config file. The
			// desktop app stores it in the OS keychain and passes it back
			// through AISAI_BYOK_API_KEY on the next launch.
			s.cfg.BYOKAPIKey = req.APIKey
		} else if req.Kind != previousKind {
			s.cfg.BYOKAPIKey = ""
		}
	}
	saveErr := ""
	if s.cfg.Path() != "" {
		if err := s.cfg.Save(); err != nil {
			saveErr = err.Error()
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	info := probeProvider(ctx, s.llm)
	if saveErr != "" && info.Error == "" {
		info.Error = "applied, but not saved: " + saveErr
	}
	writeJSON(w, http.StatusOK, map[string]any{"provider": info})
}

func (s *Server) handleCreateAudit(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Package string `json:"package"`
		Version string `json:"version"`
		// Ecosystem is the package index: pypi (the default), npm or cargo.
		Ecosystem string `json:"ecosystem"`
		// Path is a project folder on this computer. When it is set the
		// audit inspects that folder instead of a published package.
		Path          string `json:"path"`
		ResolveOnline bool   `json:"resolveOnline"`
		// URL is a pasted link: a page of a package index, a package URL or a
		// repository to clone.
		URL string `json:"url"`
	}
	if !decodeBody(w, r, &req) {
		return
	}

	var (
		a   *model.Audit
		err error
	)
	switch {
	case strings.TrimSpace(req.Path) != "" && req.ResolveOnline:
		a, err = s.manager.CreateLocalWithRegistryResolution(r.Context(), req.Path)
	case strings.TrimSpace(req.Path) != "":
		a, err = s.manager.CreateLocal(r.Context(), req.Path)
	case strings.TrimSpace(req.URL) != "":
		var l *link.Link
		if l, err = link.Parse(req.URL); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		if l.Kind == link.KindRepo {
			repo, perr := gitsrc.ParseRepo(l.RepoURL)
			if perr != nil {
				writeError(w, http.StatusBadRequest, "bad_request", perr.Error())
				return
			}
			repo.Ref = l.Ref
			a, err = s.manager.CreateRepo(r.Context(), repo)
		} else {
			a, err = s.manager.CreateFor(r.Context(), l.Ecosystem, l.Name, l.Version)
		}
	case strings.TrimSpace(req.Package) != "":
		a, err = s.manager.CreateFor(r.Context(), req.Ecosystem, req.Package, req.Version)
	default:
		writeError(w, http.StatusBadRequest, "bad_request", "package or path is required")
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"audit": a})

	// Run the acquisition asynchronously; progress arrives over the WebSocket.
	go func(id string) {
		defer func() {
			// A panic in the background run must not take the whole server
			// down; it is reported as an audit error instead.
			if rec := recover(); rec != nil {
				log.Printf("audit %s panicked: %v", id, rec)
				s.hub.Broadcast(model.Event{Type: model.EventAuditError, AuditID: id, Error: fmt.Sprintf("audit panicked: %v", rec)})
			}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		if err := s.manager.Run(ctx, id); err != nil {
			s.hub.Broadcast(model.Event{Type: model.EventAuditError, AuditID: id, Error: err.Error()})
		}
	}(a.ID)
}

func (s *Server) handleListAudits(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"audits": s.manager.List()})
}

func (s *Server) handleGetAudit(w http.ResponseWriter, r *http.Request) {
	a, err := s.manager.Snapshot(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"audit": a})
}

func (s *Server) handleGraph(w http.ResponseWriter, r *http.Request) {
	g, err := s.manager.Graph(r.Context(), r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"graph": g})
}

func (s *Server) handleFiles(w http.ResponseWriter, r *http.Request) {
	tree, err := s.manager.FileTree(r.Context(), r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tree": tree})
}

func (s *Server) handleFile(w http.ResponseWriter, r *http.Request) {
	f, err := s.manager.File(r.Context(), r.PathValue("id"), r.URL.Query().Get("path"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"file": f})
}

func (s *Server) handleAST(w http.ResponseWriter, r *http.Request) {
	a, err := s.manager.AST(r.Context(), r.PathValue("id"), r.URL.Query().Get("path"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ast": a})
}

func (s *Server) handleChunks(w http.ResponseWriter, r *http.Request) {
	c, err := s.manager.Chunks(r.Context(), r.PathValue("id"), r.URL.Query().Get("path"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"chunks": c})
}

func (s *Server) handleListFindings(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := findings.Filter{
		Severities: q["severity"],
		CWEs:       q["cwe"],
		Tools:      q["tool"],
		Files:      q["file"],
		States:     q["state"],
		Packages:   q["package"],
	}
	if v := q.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			f.Limit = n
		}
	}
	if v := q.Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			f.Offset = n
		}
	}

	list, err := s.store.List(r.Context(), r.PathValue("id"), f)
	if err != nil {
		fail(w, err)
		return
	}
	total, _ := s.store.Total(r.Context(), r.PathValue("id"))
	writeJSON(w, http.StatusOK, map[string]any{"findings": list, "total": total})
}

func (s *Server) handleGetFinding(w http.ResponseWriter, r *http.Request) {
	f, err := s.store.Get(r.Context(), r.PathValue("id"), r.PathValue("fid"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"finding": f})
}

func (s *Server) handleSetFindingState(w http.ResponseWriter, r *http.Request) {
	var req struct {
		State           string `json:"state"`
		SuppressedUntil string `json:"suppressedUntil"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	var until *time.Time
	if req.SuppressedUntil != "" {
		t, err := time.Parse(time.RFC3339, req.SuppressedUntil)
		if err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "suppressedUntil must be RFC 3339")
			return
		}
		until = &t
	}
	if err := s.store.SetState(r.Context(), r.PathValue("id"), r.PathValue("fid"), req.State, until); err != nil {
		if errors.Is(err, findings.ErrNotFound) {
			fail(w, err)
			return
		}
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	f, _ := s.store.Get(r.Context(), r.PathValue("id"), r.PathValue("fid"))
	writeJSON(w, http.StatusOK, map[string]any{"finding": f})
}

func (s *Server) handleScan(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Engine        string   `json:"engine"`
		Path          string   `json:"path"`
		ExternalTools []string `json:"externalTools"`
		WholeFile     bool     `json:"wholeFile"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	engine := req.Engine
	if engine == "" {
		engine = "sast"
	}
	if s.cfg.Offline && (len(req.ExternalTools) > 0 || engine == "llm" && !(s.cfg.OfflineOllamaEnabled() && s.llm != nil)) {
		fail(w, audit.ErrOffline)
		return
	}
	if engine != "sast" && engine != "llm" {
		writeError(w, http.StatusBadRequest, "bad_request", "engine must be \"sast\" or \"llm\"")
		return
	}
	if engine == "llm" && s.cfg.DisableLLM {
		writeError(w, http.StatusServiceUnavailable, "disabled", "LLM features are disabled by configuration")
		return
	}
	tools, err := sast.ExternalToolNames(req.ExternalTools)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if len(tools) > 0 && (engine != "sast" || strings.TrimSpace(req.Path) != "") {
		writeError(w, http.StatusBadRequest, "bad_request", "external tools are available for full static audits")
		return
	}
	if req.WholeFile && engine != "llm" {
		writeError(w, http.StatusBadRequest, "bad_request", "whole-file mode is available for model scans")
		return
	}

	id := r.PathValue("id")
	jobID := fmt.Sprintf("job-%d", time.Now().UnixNano())
	writeJSON(w, http.StatusAccepted, map[string]any{"jobId": jobID})

	s.jobs.Store(jobID, jobStatus{State: "running"})
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Minute)
		defer cancel()
		var (
			err  error
			list []model.Finding
		)
		switch {
		case engine == "llm" && req.WholeFile:
			list, err = s.manager.ScanLLMWholeFiles(ctx, id, req.Path)
		case engine == "llm":
			list, err = s.manager.ScanLLM(ctx, id, req.Path)
		case strings.TrimSpace(req.Path) != "":
			// One file: re-parse it, run the rules and replace its findings.
			var res *audit.RescanResult
			if res, err = s.manager.RescanFile(ctx, id, req.Path); err == nil {
				// Only the count matters to the job: the findings arrive as events.
				list = make([]model.Finding, len(res.Introduced)+res.Unchanged)
			}
		default:
			list, err = s.manager.ScanWithTools(ctx, id, tools)
		}
		// The end of a scan is announced and remembered, so the app can stop
		// waiting even if it missed the event.
		if err != nil {
			s.jobs.Store(jobID, jobStatus{State: "failed", Error: err.Error()})
			s.hub.Broadcast(model.Event{Type: model.EventScanError, AuditID: id, JobID: jobID, Error: err.Error()})
			return
		}
		s.jobs.Store(jobID, jobStatus{State: "done", Findings: len(list)})
		s.hub.Broadcast(model.Event{Type: model.EventScanDone, AuditID: id, JobID: jobID, Data: map[string]any{"findings": len(list), "engine": engine, "path": req.Path}})
	}()
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if s.index == nil {
		writeError(w, http.StatusServiceUnavailable, "disabled", "the index is not available")
		return
	}
	id := r.PathValue("id")
	jobID := fmt.Sprintf("job-%d", time.Now().UnixNano())
	writeJSON(w, http.StatusAccepted, map[string]any{"jobId": jobID})

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		if s.llm == nil {
			return
		}
		err := s.index.Embed(ctx, id, s.llm, s.models.Embed(), func(done, total int) {
			pct := 0.0
			if total > 0 {
				pct = float64(done) / float64(total)
			}
			s.hub.Broadcast(model.Event{
				Type:    model.EventAuditProgress,
				AuditID: id,
				Phase:   "embedding",
				Percent: pct,
				Message: fmt.Sprintf("Embedded %d/%d chunks", done, total),
			})
		})
		if err != nil {
			s.hub.Broadcast(model.Event{Type: model.EventAuditProgress, AuditID: id, Phase: "embedding", Message: "Embedding unavailable: " + err.Error()})
		}
	}()
}

func (s *Server) handleIndexStatus(w http.ResponseWriter, r *http.Request) {
	if s.index == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ready": false, "phase": "unavailable", "progress": 0.0,
			"chunks": 0, "embedded": 0, "keywordOnly": true, "embedModel": "",
		})
		return
	}
	st, err := s.index.Status(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ready":       st.Ready,
		"phase":       st.Phase,
		"progress":    st.Progress,
		"chunks":      st.Chunks,
		"embedded":    st.Embedded,
		"keywordOnly": st.KeywordOnly,
		"embedModel":  st.EmbedModel,
	})
}

func (s *Server) handleProposeFix(w http.ResponseWriter, r *http.Request) {
	var req struct {
		FindingID string `json:"findingId"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	if s.llm == nil || s.cfg.DisableLLM {
		writeError(w, http.StatusServiceUnavailable, "disabled", "LLM features are disabled by configuration")
		return
	}
	id := r.PathValue("id")
	f, err := s.store.Get(r.Context(), id, req.FindingID)
	if err != nil {
		fail(w, err)
		return
	}

	root, err := s.manager.AuditRoot(id)
	if err != nil {
		fail(w, err)
		return
	}
	abs, err := audit.ResolvePath(root, f.File)
	if err != nil {
		fail(w, err)
		return
	}
	content, err := os.ReadFile(abs)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "the file the finding refers to is not in the workspace")
		return
	}

	recordRejectedProposal := func(err error) {
		if logErr := patch.RecordRejection(root, f.File, err.Error()); logErr != nil {
			log.Printf("patch: could not record rejected proposal: %v", logErr)
		}
	}
	if strings.TrimSpace(f.Patch) != "" {
		if err := patch.ValidateFile(f.File, string(content), f.Patch); err == nil {
			writeJSON(w, http.StatusOK, map[string]any{"patch": model.Patch{
				FindingID: f.ID, Unified: f.Patch, Valid: true, Summary: f.Remediation,
			}})
			return
		} else {
			recordRejectedProposal(err)
		}
	}

	fix, err := scan.ProposeFix(r.Context(), s.llm, s.models.Chat(), s.models.NumCtx(), *f, string(content))
	if err != nil {
		if fix != nil {
			recordRejectedProposal(err)
		}
		// The model failed. The prose remediation is still useful, so it is
		// returned alongside the error rather than swallowed.
		writeJSON(w, http.StatusOK, map[string]any{
			"patch": model.Patch{
				FindingID: f.ID,
				Unified:   "",
				Valid:     false,
				Error:     err.Error(),
				Summary:   f.Remediation,
			},
		})
		return
	}

	valid := true
	verr := ""
	if err := patch.ValidateFile(f.File, string(content), fix.Unified); err != nil {
		valid = false
		verr = err.Error()
		recordRejectedProposal(err)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"patch": model.Patch{
			FindingID: f.ID,
			Unified:   fix.Unified,
			Valid:     valid,
			Error:     verr,
			Summary:   fix.Explanation,
		},
	})
}

func (s *Server) handleRejectPatch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	if s.patches == nil {
		writeError(w, http.StatusServiceUnavailable, "disabled", "patch application is not available")
		return
	}
	root, err := s.manager.WorkspaceRoot(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	if _, err := audit.ResolvePath(root, req.Path); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if err := patch.RecordRejection(root, req.Path, "rejected by the user during review"); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleApplyPatch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path        string `json:"path"`
		Unified     string `json:"unified"`
		VerifyModel bool   `json:"verifyModel"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	if s.patches == nil {
		writeError(w, http.StatusServiceUnavailable, "disabled", "patch application is not available")
		return
	}
	root, err := s.manager.WorkspaceRoot(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	if err := s.patches.Apply(r.Context(), root, req.Path, req.Unified); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}

	// Re-scan the patched file and report what changed. The delta is the
	// evidence that the fix worked; without it, applying a patch would only
	// assert that it did.
	rescan, rerr := s.manager.VerifyPatch(r.Context(), r.PathValue("id"), req.Path, req.VerifyModel)
	if rerr != nil {
		// The patch was applied; only the verification failed. Say so
		// rather than pretending the whole request failed.
		writeJSON(w, http.StatusOK, map[string]any{
			"applied": true,
			"rescan":  nil,
			"error":   rerr.Error(),
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"applied": true,
		"rescan":  rescan,
	})
}

// handleRevertPatch restores the pre-patch contents of a file.
func (s *Server) handleRevertPatch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	if s.patches == nil {
		writeError(w, http.StatusServiceUnavailable, "disabled", "patch application is not available")
		return
	}
	root, err := s.manager.WorkspaceRoot(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	reverted, err := s.patches.Revert(r.Context(), root, req.Path)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if !reverted {
		writeError(w, http.StatusNotFound, "not_found", "no applied change to revert for this file")
		return
	}

	// Re-scan so the findings list matches the restored file.
	rescan, rerr := s.manager.RescanFile(r.Context(), r.PathValue("id"), req.Path)
	resp := map[string]any{"reverted": true}
	if rerr == nil {
		resp["rescan"] = rescan
	} else {
		resp["error"] = rerr.Error()
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleChangesPatch exports the applied changes as a single unified diff
// that can be saved as a .patch file and applied with "git apply".
func (s *Server) handleChangesPatch(w http.ResponseWriter, r *http.Request) {
	if s.patches == nil {
		writeError(w, http.StatusServiceUnavailable, "disabled", "patch application is not available")
		return
	}
	root, err := s.manager.WorkspaceRoot(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	series, err := s.patches.PatchSeries(r.Context(), root)
	if err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/x-patch; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", fmt.Sprintf("aisai-%s.patch", r.PathValue("id"))))
	_, _ = w.Write([]byte(series))
}

func (s *Server) handleChanges(w http.ResponseWriter, r *http.Request) {
	if s.patches == nil {
		writeJSON(w, http.StatusOK, map[string]any{"changes": []model.Change{}})
		return
	}
	root, err := s.manager.WorkspaceRoot(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	changes, err := s.patches.Changes(r.Context(), root)
	if err != nil {
		fail(w, err)
		return
	}
	out := make([]model.Change, 0, len(changes))
	for _, c := range changes {
		out = append(out, model.Change{
			Path:      c.Path,
			Unified:   c.Unified,
			AppliedAt: c.AppliedAt,
			Backup:    c.Backup,
			Reverted:  c.Reverted,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"changes": out})
}

func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AuditID  string        `json:"auditId"`
		Question string        `json:"question"`
		History  []llm.Message `json:"history"`
		// Selection is code selected in the editor; the question is about it.
		Selection *ChatSelection `json:"selection"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	engine := s.chat
	if s.chatFactory != nil {
		engine = s.chatFactory(req.AuditID)
	}
	if engine == nil {
		writeError(w, http.StatusServiceUnavailable, "disabled", "chat is not available")
		return
	}
	if s.cfg.DisableLLM {
		writeError(w, http.StatusServiceUnavailable, "disabled", "LLM features are disabled by configuration")
		return
	}
	if strings.TrimSpace(req.Question) == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "question is required")
		return
	}

	jobID := fmt.Sprintf("chat-%d", time.Now().UnixNano())
	writeJSON(w, http.StatusAccepted, map[string]any{"jobId": jobID})

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		res, err := engine.Ask(ctx, ChatRequest{
			AuditID:   req.AuditID,
			Question:  req.Question,
			History:   req.History,
			Selection: req.Selection,
			OnStep: func(st ChatStep) {
				s.hub.Broadcast(model.Event{Type: model.EventChatStep, JobID: jobID, Data: st})
			},
			Approve: func(ctx context.Context, stepID string) (bool, error) {
				ok, timedOut, err := s.approvals.wait(ctx, jobID+"/"+stepID)
				if timedOut {
					// Nobody answered: say so, instead of letting it look like a refusal.
					s.hub.Broadcast(model.Event{Type: model.EventChatStep, JobID: jobID, Data: ChatStep{Kind: "approval_timeout", ID: stepID}})
				}
				return ok, err
			},
		}, func(token string) {
			s.hub.Broadcast(model.Event{Type: model.EventChatToken, JobID: jobID, Data: map[string]any{"delta": token}})
		})
		if err != nil {
			s.hub.Broadcast(model.Event{Type: model.EventChatError, JobID: jobID, Error: err.Error()})
			return
		}
		cits := make([]map[string]any, 0, len(res.Citations))
		for _, c := range res.Citations {
			cits = append(cits, map[string]any{"file": c.File, "line": c.Line, "symbol": c.Symbol})
		}
		s.hub.Broadcast(model.Event{Type: model.EventChatDone, JobID: jobID, Data: map[string]any{
			"citations": cits,
			"answer":    res.Answer,
		}})
	}()
}

// handleFetchAdvisories queries the advisory source for every package in the
// audit and returns the flattened advisory list.
//
// The "offline" field in the body is accepted for API compatibility. The
// effective mode is fixed when the advisory client is constructed, because
// switching modes mid-session would make the results ambiguous.
// handleResolveHistorical resolves the audited package's tree as it stood on a
// cutoff date (W13). A registry that cannot date its releases is not an error:
// the audit keeps its current tree and the snapshot says "current, not
// historical" in historicalNote.
func (s *Server) handleResolveHistorical(w http.ResponseWriter, r *http.Request) {
	var req struct {
		// Cutoff is an RFC 3339 time or a date (2021-05-11).
		Cutoff string `json:"cutoff"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	cutoff, err := time.Parse(time.RFC3339, req.Cutoff)
	if err != nil {
		cutoff, err = time.Parse("2006-01-02", req.Cutoff)
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_cutoff", "cutoff must be an RFC 3339 time or a date (YYYY-MM-DD)")
		return
	}
	id := r.PathValue("id")
	if _, err := s.manager.ResolveHistorical(r.Context(), id, cutoff); err != nil {
		if errors.Is(err, audit.ErrHistoricalUnavailable) {
			writeError(w, http.StatusBadRequest, "historical_unavailable", err.Error())
			return
		}
		// The resolution failed: the audit already records the fallback, so
		// answer with the snapshot rather than an error.
		snap, serr := s.manager.Snapshot(id)
		if serr != nil {
			fail(w, serr)
			return
		}
		writeJSON(w, http.StatusOK, snap)
		return
	}
	snap, err := s.manager.Snapshot(id)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

// handleClearHistorical returns the audit to its current dependency tree.
func (s *Server) handleClearHistorical(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.manager.ClearHistorical(id); err != nil {
		fail(w, err)
		return
	}
	snap, err := s.manager.Snapshot(id)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleFetchAdvisories(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Offline bool `json:"offline"`
		// Background answers at once and runs the lookup on its own; the
		// app is told by an advisories.ready event. A project with hundreds
		// of locked packages takes a while to look up.
		Background bool `json:"background"`
	}
	if r.ContentLength != 0 {
		if !decodeBody(w, r, &req) {
			return
		}
	}
	id := r.PathValue("id")

	if req.Background {
		if _, _, err := s.manager.AdvisoryState(id); err != nil {
			fail(w, err)
			return
		}
		// A lookup already in flight is not started twice.
		if s.advisoriesRunning(id) {
			writeJSON(w, http.StatusAccepted, map[string]any{"started": false, "running": true, "mode": s.manager.AdvisoryMode()})
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
			defer cancel()
			list, err := s.manager.FetchAdvisories(ctx, id, true)
			if err != nil {
				s.hub.Broadcast(model.Event{Type: model.EventAdvisories, AuditID: id, Error: err.Error()})
				return
			}
			s.hub.Broadcast(model.Event{Type: model.EventAdvisories, AuditID: id, Data: map[string]any{"count": len(list), "mode": s.manager.AdvisoryMode()}})
		}()
		writeJSON(w, http.StatusAccepted, map[string]any{"started": true, "mode": s.manager.AdvisoryMode()})
		return
	}

	advisories, err := s.manager.FetchAdvisories(r.Context(), id, true)
	if err != nil {
		fail(w, err)
		return
	}
	if advisories == nil {
		advisories = []model.Advisory{}
	}
	fetched, checked, _ := s.manager.AdvisoryState(id)
	// A lookup that could not be answered is not the same as a package with
	// no advisories. The packages that failed are named, so a client does not
	// show "no known vulnerabilities" for an audit that never reached its
	// source (for example one run without a network).
	failed := []string{}
	if checks, err := s.manager.Checks(id); err == nil && len(checks) > 0 {
		failed = append(failed, checks[len(checks)-1].Failed...)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"advisories": advisories,
		"mode":       s.manager.AdvisoryMode(),
		"fetched":    fetched,
		"checked":    checked,
		"failed":     failed,
		"complete":   len(failed) == 0,
	})
}

// handleListAdvisories returns the advisories already fetched for an audit.
func (s *Server) handleListAdvisories(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	advisories, err := s.manager.Advisories(id)
	if err != nil {
		fail(w, err)
		return
	}
	if advisories == nil {
		advisories = []model.Advisory{}
	}
	fetched, checked, _ := s.manager.AdvisoryState(id)
	writeJSON(w, http.StatusOK, map[string]any{
		"advisories": advisories,
		"mode":       s.manager.AdvisoryMode(),
		"fetched":    fetched,
		"checked":    checked,
		"running":    s.advisoriesRunning(id),
	})
}

// handleAdvisoryStatus reports whether the advisory source is the live OSV
// service or a local snapshot.
func (s *Server) handleAdvisoryStatus(w http.ResponseWriter, r *http.Request) {
	st := s.manager.AdvisoryStatus()
	writeJSON(w, http.StatusOK, map[string]any{
		"mode": st.Mode,
		"osv": map[string]any{
			"available": st.Available,
			"updatedAt": st.UpdatedAt,
			"count":     st.Count,
		},
	})
}

func (s *Server) handleExport(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	format := r.URL.Query().Get("format")
	if format == "" {
		format = "sarif"
	}
	list, err := s.store.List(r.Context(), id, findings.Filter{})
	if err != nil {
		fail(w, err)
		return
	}

	switch format {
	case "sarif":
		advisories, _ := s.manager.Advisories(id)
		data, err := findings.WriteSARIF(list, findings.SARIFOptions{ToolVersion: version.Short(), Advisories: advisories})
		if err != nil {
			fail(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/sarif+json")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", fmt.Sprintf("aisai-%s.sarif", id)))
		w.Write(data)
	case "json":
		data, err := findings.WriteJSON(list)
		if err != nil {
			fail(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", fmt.Sprintf("aisai-%s.json", id)))
		w.Write(data)
	case "html":
		opts := findings.ReportOptions{AuditID: id, ToolVersion: version.Short()}
		if snap, err := s.manager.Snapshot(id); err == nil {
			opts.Package = snap.Package
			opts.Version = snap.Version
		}
		// The dependencies' known vulnerabilities, when they were looked up.
		if fetched, checked, err := s.manager.AdvisoryState(id); err == nil && fetched {
			opts.AdvisoriesChecked = checked
			opts.Advisories, _ = s.manager.Advisories(id)
		}
		data, err := findings.WriteHTMLReport(list, opts)
		if err != nil {
			fail(w, err)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", fmt.Sprintf("aisai-%s-report.html", id)))
		w.Write(data)
	case "cyclonedx", "spdx":
		data, ext, contentType, err := s.writeSBOM(r, id, format, list)
		if err != nil {
			fail(w, err)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", fmt.Sprintf("aisai-%s.%s", id, ext)))
		w.Write(data)
	default:
		writeError(w, http.StatusBadRequest, "bad_request", "format must be html, sarif, cyclonedx, spdx or json")
	}
}

// writeSBOM builds a software bill of materials for an audit.
func (s *Server) writeSBOM(r *http.Request, id, format string, list []model.Finding) ([]byte, string, string, error) {
	ctx := r.Context()

	packages, err := s.manager.Packages(ctx, id)
	if err != nil {
		return nil, "", "", err
	}
	advisories, err := s.manager.Advisories(id)
	if err != nil {
		return nil, "", "", err
	}

	opts := sbom.Options{
		ToolVersion: version.Short(),
		AuditID:     id,
	}
	if snap, err := s.manager.Snapshot(id); err == nil {
		opts.PackageName = snap.Package
		opts.PackageVersion = snap.Version
	}

	switch format {
	case "cyclonedx":
		graph, err := s.manager.Graph(ctx, id)
		if err != nil {
			return nil, "", "", err
		}
		opts.Edges = graph.Edges
		data, err := sbom.WriteCycloneDX(packages, advisories, list, opts)
		if err != nil {
			return nil, "", "", err
		}
		return data, "cdx.json", "application/vnd.cyclonedx+json", nil
	default:
		data, err := sbom.WriteSPDX(packages, advisories, list, opts)
		if err != nil {
			return nil, "", "", err
		}
		return data, "spdx.json", "application/spdx+json", nil
	}
}

// ---------------------------------------------------------------- middleware

func withLogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		log.Printf("%s %s %s", r.Method, r.URL.Path, time.Since(start).Round(time.Millisecond))
	})
}

// withRecover converts a panic into a 500 rather than killing the process.
func withRecover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("server: panic in %s %s: %v", r.Method, r.URL.Path, rec)
				writeError(w, http.StatusInternalServerError, "internal", "internal error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// Logf writes to the server log. Used by the audit manager.
func (s *Server) Logf(format string, args ...any) {
	log.Printf(format, args...)
}

// EnsureWorkspace creates the data directory.
func (s *Server) EnsureWorkspace() error {
	if err := s.cfg.EnsureWorkspace(); err != nil {
		return err
	}
	return os.MkdirAll(filepath.Join(s.cfg.Workspace, "audits"), 0o755)
}
