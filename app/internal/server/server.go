// Package server exposes the HTTP API and the embedded UI. It binds to
// loopback and asks nothing of whoever reaches it there — agenttik is a local
// tool and the window's own connection is that loopback one. The desktop
// shell can expose the same server further, on a host and port of the user's
// choosing, through app/internal/netserver; that listener alone can be put
// behind a password and an authenticator code, which is what
// app/internal/netauth is and what the routes under /api/server/auth set up.
package server

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/adaptor"
	"github.com/gofiber/fiber/v2/middleware/compress"
	"github.com/gofiber/fiber/v2/middleware/filesystem"
	"github.com/gofiber/fiber/v2/middleware/recover"

	"github.com/pausan/agenttik/app/internal/agent"
	"github.com/pausan/agenttik/app/internal/netauth"
	"github.com/pausan/agenttik/app/internal/netserver"
	"github.com/pausan/agenttik/app/internal/quicktunnel"
	"github.com/pausan/agenttik/app/internal/remote"
	"github.com/pausan/agenttik/app/internal/runner"
	"github.com/pausan/agenttik/app/internal/screen"
	"github.com/pausan/agenttik/app/internal/smartsearch"
	"github.com/pausan/agenttik/app/internal/speech"
	"github.com/pausan/agenttik/app/internal/store"
	"github.com/pausan/agenttik/app/internal/terminals"
	"github.com/pausan/agenttik/app/internal/update"
	"github.com/pausan/agenttik/web"
)

type Server struct {
	updater       *update.Service
	updateToken   string
	updateContext context.Context

	profiles *profileManager
	remotes  *remoteManager // nil on added profiles; the catalog is the instance's
	apiRoot  *Server
	app      *fiber.App
	version  string
	store    *store.Store
	runner   *runner.Runner
	registry *agent.Registry
	gitLocks sync.Map // canonical checkout path -> *sync.Mutex
	watchers *watchers
	search   *smartsearch.Service
	speech   speechEngine

	// terminals are the shells behind the terminal tabs, held here rather
	// than in the store because a shell only exists while this process does.
	// See specs/073-terminals.md.
	terminals *terminals.Manager

	// screen is this machine's screen for Screen tabs and agents. Only the
	// instance's own server uses it; profiles answer from that one. See
	// specs/096-screen.md.
	screen *screen.Manager

	// closing is closed by Shutdown to release the SSE handlers. Fiber waits
	// for every open connection, and a live stream never ends on its own, so
	// without this the process could not quit.
	closing   chan struct{}
	closeOnce sync.Once
	// closingContext is cancelled along with closing, for requests to other
	// machines that must not outlive the app.
	closingContext context.Context
	cancelClosing  context.CancelFunc

	// foreground raises the app's window, and says whether there was one to
	// raise. Set by the desktop shell before serving starts; nil in web mode.
	foreground    func() bool
	desktopStatus func() string
	drop          desktopDrop

	// network is the desktop shell's optional exposed-server manager, and the
	// host and port it falls back to when nothing has been saved yet. Set by
	// the desktop shell before serving starts; nil in web mode, where the
	// process is already the server on whatever address it was started with.
	network            *netserver.Manager
	networkDefaultHost string
	networkDefaultPort int
	// tunnel is the optional public trycloudflare.com address in front of
	// that same backend and lock; nil wherever network is.
	tunnel *quicktunnel.Client
	// listenAddr is the address Listener serves on: the whole server in web
	// mode, loopback for the desktop window.
	listenAddr string

	// auth is the lock that listener can be put behind. It exists in every
	// mode so the routes that set it up have something to call; only the
	// exposed listener is ever actually wrapped in it.
	//
	// creds is what it checks against, held here rather than read from
	// SQLite per request: the gate sees every request that listener takes,
	// including each frame of an open stream. The two routes that write
	// credentials are the only things that invalidate it, so a change is
	// still in force for the very next request.
	auth  *netauth.Gate
	creds atomic.Pointer[netauth.Credentials]

	// previewKey signs HTML preview tokens. It lives as long as the process;
	// a preview opened again after a restart fetches a fresh one.
	previewKey []byte

	// flat is what the flat view has learned about where tasks and terminals
	// live. See flat.go.
	flat flatState
}

func New(s *store.Store, reg *agent.Registry, r *runner.Runner) *Server {
	app := fiber.New(fiber.Config{
		AppName:               "agenttik",
		DisableStartupMessage: true,
		ErrorHandler:          errorHandler,
		// A 2 MiB hex edit needs two characters per byte plus JSON fields.
		BodyLimit: 2*maxFileBytes + (64 << 10),
		// Without this, Query and Params hand back strings that point into
		// fasthttp's request buffer, which is recycled for the next request.
		// Session ids and stream topics outlive their handler — they end up
		// as map keys in the runner and the hub — so an aliased string turns
		// into a different one later and the entry can never be found again.
		// One copy per accessor is nothing next to the work a turn does.
		Immutable: true,
	})
	app.Use(recover.New())
	// The UI is over a megabyte of script and stylesheet, and the task list
	// behind the sidebar is a few hundred kilobytes of JSON. Over loopback
	// that costs nothing either way, but Settings › Server can put this same
	// UI in front of a browser on another machine ([043]), and there it is
	// the difference between a window that opens at once and one that spends
	// a second downloading itself. Best speed rather than best size: the
	// saving is already most of the bytes, and the rest is not worth spending
	// a local CPU on.
	//
	// The stream is left alone. It is a connection that stays open and is
	// read a frame at a time; compressing it would hold those frames in a
	// buffer waiting for more, which is the one thing it cannot do.
	app.Use(compress.New(compress.Config{
		Level: compress.LevelBestSpeed,
		Next:  func(c *fiber.Ctx) bool { return isStreamPath(c.Path()) },
	}))

	srv := &Server{app: app, store: s, runner: r, registry: reg,
		watchers: newWatchers(r.Hub()), terminals: terminals.NewManager(), screen: screen.NewManager(screen.Open),
		closing: make(chan struct{}), previewKey: make([]byte, 32)}
	srv.closingContext, srv.cancelClosing = context.WithCancel(context.Background())
	if _, err := rand.Read(srv.previewKey); err != nil {
		panic(err)
	}
	srv.auth = netauth.New(srv.credentials)
	if id, err := s.MachineID(); err == nil {
		srv.auth.UseTrust(id, trustList{s})
	}
	srv.search = smartsearch.New(filepath.Join(s.Dir(), "smart-search"), func() ([]store.Session, error) {
		return s.ListSessions(store.SessionFilter{})
	})
	srv.remotes = newRemoteManager(s.Dir(), s.MachineID, s.ServerName)
	r.SetFlatProject(srv.FlatProjectID)
	srv.speech = speech.New(filepath.Join(s.Dir(), "speech"))
	app.Use(routeHTMLScope)
	app.Use(srv.routeFlat)
	app.Use(srv.routeRemote)
	app.Use(srv.routeProfile)
	srv.routes()

	// The UI is a Vite build, so a binary made without it says so rather than
	// serving a blank page.
	if web.Built() {
		app.Use("/", filesystem.New(filesystem.Config{
			Root:         http.FS(web.Assets()),
			Index:        "index.html",
			MaxAge:       0,
			NotFoundFile: "index.html",
		}))
	} else {
		app.Use("/", uiMissing)
	}
	return srv
}

func isStreamPath(path string) bool {
	return strings.HasPrefix(path, "/api/stream")
}

// uiMissing answers when the binary carries no compiled UI.
func uiMissing(c *fiber.Ctx) error {
	c.Type("txt")
	return c.Status(fiber.StatusServiceUnavailable).SendString(
		"The web UI is not built into this binary. Run `make ui`, rebuild, and start agenttik again.\n")
}

// SetVersion supplies the build version before the server starts listening.
func (s *Server) SetVersion(version string) { s.version = version }

func (s *Server) routes() {
	s.app.Get(remote.VersionPath, func(c *fiber.Ctx) error {
		c.Set("Cache-Control", "no-store")
		version := s.version
		if version == "" {
			version = "dev"
		}
		name, err := s.store.ServerName()
		if err != nil {
			return err
		}
		id, err := s.store.MachineID()
		if err != nil {
			return err
		}
		return c.JSON(remote.Info{Application: "agenttik", Version: version, Name: name, ID: id})
	})
	s.app.Post(remote.ConnectPath, adaptor.HTTPHandler(remote.ConnectHandler(func(u *url.URL) string { return u.String() + "/" })))
	s.app.Post(remote.CheckPath, adaptor.HTTPHandler(remote.ConnectHandler(func(u *url.URL) string { return u.String() + "/" })))
	api := s.app.Group("/api")
	api.Get("/updates", s.getUpdate)
	api.Post("/updates/ignore", s.ignoreUpdate)
	api.Post("/updates/install", s.installUpdate)
	api.Put("/server/name", s.putServerName)
	api.Get("/remotes", s.listRemotes)
	api.Post("/remotes", s.addRemote)
	api.Post("/remotes/discovery", s.discoverMachines)
	api.Get("/remotes/discovery", s.discoveryStatus)
	api.Delete("/remotes/discovery", s.pauseMachineDiscovery)
	api.Delete("/remotes/:id", s.deleteRemote)
	api.Post("/remotes/:id/connect", s.connectRemote)
	api.Post("/remotes/:id/login", s.signInRemote)
	api.Post("/remotes/:id/find", s.findRemote)
	api.Get("/remotes/:id/find", s.findRemoteStatus)
	api.Delete("/remotes/:id/find", s.stopFindRemote)
	api.Get("/profiles", s.listProfiles)
	api.Put("/profiles/order", s.reorderProfiles)
	api.Post("/profiles", s.createProfile)
	api.Post("/profiles/:id/projects/:projectID/move", s.moveProjectProfile)
	api.Patch("/profiles/:id", s.renameProfile)
	api.Delete("/profiles/:id", s.deleteProfile)
	api.Get("/smart-search", s.smartSearchStatus)
	api.Post("/smart-search/index", s.refreshSmartSearch)
	api.Post("/smart-search/query", s.querySmartSearch)
	api.Post("/attachments", s.uploadAttachment)
	api.Get("/attachments/:name", s.getAttachment)

	api.Get("/providers", s.listProviders)
	api.Post("/providers/:provider/api", s.addAPIProvider)
	api.Put("/providers/:provider/api", s.configureAPIProvider)
	api.Delete("/providers/:provider/api", s.removeAPIProviderKey)
	api.Get("/providers/:provider/subscription-limits", s.subscriptionLimits)
	api.Post("/providers/:provider/accounts", s.createAccount)
	api.Put("/providers/:provider/account", s.setDefaultAccount)
	api.Patch("/providers/:provider/accounts/:account", s.updateAccount)
	api.Delete("/providers/:provider/accounts/:account", s.deleteAccount)
	api.Get("/providers/:provider/accounts/:account/usage", s.accountUsage)
	api.Post("/providers/:provider/accounts/:account/login", s.loginAccount)
	api.Put("/providers/:provider/accounts/:account/connection", s.configureAccount)
	api.Get("/fs", s.browseDir)
	api.Post("/fs/dir", s.makeDir)
	api.Post("/fs/clone", s.cloneRepo)
	api.Post("/fs/remote", s.checkRemote)
	api.Post("/foreground", s.raiseWindow)
	api.Get("/desktop", s.getDesktopConfig)
	api.Put("/desktop", s.putDesktopConfig)
	api.Get("/desktop/drop", s.listDrop)
	api.Get("/desktop/drop/file", s.readDrop)
	api.Get("/action-models", s.getActionModels)
	api.Put("/action-models/:action", s.putActionModel)
	api.Get("/general", s.getGeneralConfig)
	api.Get("/speech", s.getSpeech)
	api.Put("/speech", s.putSpeech)
	api.Post("/speech/prepare", s.prepareSpeech)
	api.Post("/speech/transcribe", s.transcribeSpeech)
	api.Put("/general", s.putGeneralConfig)
	api.Post("/general/reset", s.resetPreferences)
	api.Get("/server", s.getServerConfig)
	api.Put("/server", s.putServerConfig)
	api.Put("/server/auth", s.putServerAuth)
	api.Post("/server/auth/totp", s.resetServerTOTP)
	api.Get("/server/auth/totp.png", s.serverTOTPQR)
	api.Get("/server/auth/code", s.serverTOTPCode)
	api.Get("/server/trusted", s.listTrustedMachines)
	api.Delete("/server/trusted/:key", s.forgetTrustedMachine)
	api.Put("/server/tunnel", s.putServerTunnel)
	api.Get("/server/addresses", s.serverAddresses)
	api.Get("/orchestrator", s.getOrchestratorConfig)
	api.Put("/orchestrator", s.putOrchestratorConfig)
	api.Post("/orchestrator/prompt/reset", s.resetOrchestratorPrompt)

	api.Get("/modes", s.listModes)
	api.Post("/modes", s.createMode)
	api.Patch("/modes/:id", s.updateMode)
	api.Delete("/modes/:id", s.deleteMode)

	api.Get("/analytics", s.analytics)
	api.Get("/projects", s.listProjects)
	api.Post("/projects", s.createProject)
	api.Post("/projects/order", s.reorderProjects)
	api.Get("/projects/:id", s.getProject)
	api.Patch("/projects/:id", s.updateProject)
	api.Delete("/projects/:id", s.deleteProject)
	api.Get("/projects/:id/stats", s.projectStats)
	api.Get("/projects/:id/metrics", s.projectMetrics)
	api.Get("/projects/:id/tree", s.projectTree)
	api.Get("/projects/:id/repositories", s.projectRepositories)
	api.Get("/projects/:id/changes", s.projectChanges)
	api.Post("/projects/:id/stage", s.projectStage)
	api.Post("/projects/:id/unstage", s.projectUnstage)
	api.Post("/projects/:id/revert", s.projectRevert)
	api.Post("/projects/:id/commit", s.createCommit)
	api.Post("/projects/:id/commit-message", s.generateCommitMessage)
	api.Get("/projects/:id/log", s.projectLog)
	api.Post("/projects/:id/branches/:action", s.branchAction)
	api.Get("/projects/:id/commit", s.projectCommit)
	api.Get("/projects/:id/commit/diff", s.projectCommitDiff)
	api.Get("/projects/:id/file", s.projectFile)
	api.Get("/projects/:id/file-info", s.projectFileInfo)
	api.Put("/projects/:id/file", s.saveProjectFile)
	api.Post("/projects/:id/entry", s.createEntry)
	api.Post("/projects/:id/entry/rename", s.renameEntry)
	api.Delete("/projects/:id/entry", s.deleteEntry)
	api.Put("/projects/:id/upload", s.uploadEntry)
	api.Delete("/projects/:id/upload", s.cancelUpload)
	api.Post("/projects/:id/open", s.openEntry)
	api.Get("/projects/:id/diff", s.projectDiff)
	api.Get("/projects/:id/raw", s.projectRawFile)
	api.Get("/projects/:id/preview-token", s.getPreviewToken)
	api.Get("/projects/:id/preview/:token/:root/*", s.projectHTMLAsset)
	api.Get("/projects/:id/video", s.projectVideo)
	api.Get("/projects/:id/video-info", s.projectVideoInfo)
	api.Get("/projects/:id/terminals", s.listTerminals)
	api.Post("/projects/:id/terminals", s.openTerminalTab)
	api.Get("/projects/:id/worktrees", s.listWorktrees)
	api.Post("/projects/:id/worktrees", s.openWorktree)
	api.Delete("/projects/:id/worktrees", s.removeWorktree)
	api.Post("/projects/:id/move-task", s.moveTask)
	api.Post("/projects/:id/sessions/order", s.reorderSessions)
	api.Post("/projects/:id/schedules/order", s.reorderSchedules)

	api.Get("/sessions", s.listSessions)
	api.Post("/sessions", s.createSession)
	api.Get("/sessions/:id", s.getSession)
	api.Delete("/sessions/:id", s.deleteSession)
	api.Patch("/sessions/:id", s.updateSession)
	api.Post("/sessions/:id/messages", s.postMessage)
	api.Post("/sessions/:id/threads", s.createThread)
	api.Post("/sessions/:id/spawn", s.spawnThread)
	api.Post("/sessions/:id/messages/:message/edit", s.editMessage)
	api.Post("/sessions/:id/messages/:message/send", s.sendUnprocessed)
	api.Post("/sessions/:id/messages/:message/queue", s.queueUnprocessed)
	api.Post("/sessions/:id/queue", s.enqueueMessage)
	api.Patch("/sessions/:id/queue/:queuedID", s.updateQueuedMessage)
	api.Delete("/sessions/:id/queue/:queuedID", s.deleteQueuedMessage)
	api.Post("/sessions/:id/queue/force", s.forceQueuedMessage)
	api.Post("/sessions/:id/stop", s.stopSession)
	api.Get("/approvals", s.listApprovals)
	api.Post("/sessions/:id/approvals/:approval", s.answerApproval)
	api.Post("/sessions/:id/approvals/:approval/hold", s.holdApproval)

	api.Get("/schedules", s.listSchedules)
	api.Post("/schedules", s.createSchedule)
	api.Get("/schedules/:id", s.getSchedule)
	api.Patch("/schedules/:id", s.updateSchedule)
	api.Delete("/schedules/:id", s.deleteSchedule)
	api.Post("/schedules/:id/run", s.runScheduleNow)

	api.Delete("/terminals/:id", s.closeTerminalTab)
	api.Post("/terminals/:id/input", s.writeTerminal)
	api.Post("/terminals/:id/resize", s.resizeTerminal)

	// One stream for every open tab. See streamAll.
	api.Get("/stream", s.streamAll)
	// Terminal output has a stream of its own. See streamTerminals.
	api.Get("/stream/terminals", s.streamTerminals)
	// So does each Screen tab. See api_screen.go.
	api.Get("/stream/screen", s.streamScreen)
	api.Get("/screen", s.getScreen)
	api.Put("/screen", s.putScreen)
	api.Post("/screen/input", s.screenInput)
	api.Get("/screen/clipboard", s.getScreenClipboard)
	api.Put("/screen/clipboard", s.putScreenClipboard)
	api.Get("/screen/shot", s.screenShot)
	api.Post("/screen/actions", s.screenActions)

	api.Get("/stars", s.listStars)
	api.Post("/stars", s.addStar)
	api.Delete("/stars", s.removeStar)
	api.Put("/stars/order", s.reorderStars)
	api.Get("/model-visibility", s.listModelVisibility)
	api.Put("/model-visibility", s.setModelVisibility)
}

// shutdownTimeout bounds how long Shutdown waits for open connections.
const shutdownTimeout = 3 * time.Second

// Listen serves on addr until Shutdown is called.
func (s *Server) Listen(addr string) error { return s.app.Listen(addr) }

// Listener serves on an already-open listener, which desktop mode uses so it
// can learn the port before the window opens.
func (s *Server) Listener(ln net.Listener) error {
	s.listenAddr = ln.Addr().String()
	return s.app.Listener(retryAccept{ln})
}

// Shutdown releases the live streams first, then waits briefly for the
// remaining connections. The timeout is a backstop: a stuck client must never
// keep the app alive after the window is closed.
func (s *Server) Shutdown() error {
	if s.apiRoot == nil {
		s.speech.Close()
	}
	if s.tunnel != nil {
		s.tunnel.Stop() // tell the edge first, while the backend still answers
	}
	s.CloseProfiles()
	if s.remotes != nil {
		s.remotes.stop()
	}
	s.terminals.Shutdown()
	s.screen.Close()
	s.closeOnce.Do(func() { close(s.closing); s.cancelClosing(); s.search.Close() })
	return s.app.ShutdownWithTimeout(shutdownTimeout)
}

// Handler adapts the app to net/http, for the desktop shell's asset server.
func (s *Server) Handler() http.Handler { return adaptor.FiberApp(s.app) }

// OnForeground registers how to raise the app's window. Call it during wiring,
// before serving starts: nothing guards the field afterwards.
func (s *Server) OnForeground(raise func() bool) { s.foreground = raise }

// SetNetworkManager wires in the desktop shell's optional exposed-server
// manager, and the host and port to report and to bind when no explicit
// choice has ever been saved. Call during wiring, before serving starts, like
// OnForeground; leave unset in web mode, where GET /api/server answers that
// there is nothing to configure.
func (s *Server) SetNetworkManager(m *netserver.Manager, defaultHost string, defaultPort int) {
	m.Use(s.auth.Wrap)
	s.network = m
	version := s.version
	if version == "" {
		version = "dev"
	}
	s.tunnel = quicktunnel.New(m.Target(), s.auth.Wrap, version)
	s.networkDefaultHost = defaultHost
	s.networkDefaultPort = defaultPort
}

// ApplyStoredNetworkConfig starts the exposed listener if the saved setting
// says to. Call once, after SetNetworkManager and before the window opens. A
// failure — the saved port taken by something else since the last run — is
// not fatal: ApplyStoredNetworkConfig only leaves it unbound, and Status
// carries the reason to GET /api/server rather than stopping the app from
// opening at all.
func (s *Server) ApplyStoredNetworkConfig() {
	if s.network == nil {
		return
	}
	cfg, err := s.store.GetServerConfig()
	if err != nil {
		return
	}
	if cfg.Enabled {
		s.network.Start(net.JoinHostPort(s.withDefaults(cfg)))
	}
	if cfg.TunnelEnabled {
		s.startTunnel(cfg.TunnelCredentials)
	}
}

// credentials is what the gate on the exposed listener checks a login
// against. It is read on every attempt rather than cached, so a password set
// in Settings is in force for the very next request; a read that fails
// answers "enabled with nothing to check", which netauth treats as closed.
func (s *Server) credentials() netauth.Credentials {
	if c := s.creds.Load(); c != nil {
		return *c
	}
	return s.reloadCredentials()
}

// reloadCredentials re-reads the lock from SQLite and caches it. Two
// goroutines racing here both do the same read and store the same answer, so
// the only cost of the race is the second read. A failed read answers
// "enabled with nothing to check", which netauth closes rather than opens,
// and is not cached — the next request tries again.
func (s *Server) reloadCredentials() netauth.Credentials {
	cfg, err := s.store.GetServerConfig()
	if err != nil {
		log.Printf("server: read auth config: %v", err)
		return netauth.Credentials{Enabled: true}
	}
	c := netauth.Credentials{
		Enabled:      cfg.AuthEnabled,
		TOTPDisabled: cfg.TOTPDisabled,
		PasswordHash: cfg.PasswordHash,
		Secret:       cfg.TOTPSecret,
	}
	s.creds.Store(&c)
	return c
}

// withDefaults fills in the app's compiled-in host and port wherever cfg
// holds the zero value, i.e. nothing has ever been saved for it.
func (s *Server) withDefaults(cfg store.ServerConfig) (host, port string) {
	host = cfg.Host
	if host == "" {
		host = s.networkDefaultHost
	}
	port = strconv.Itoa(cfg.Port)
	if cfg.Port == 0 {
		port = strconv.Itoa(s.networkDefaultPort)
	}
	return host, port
}

// raiseWindow answers the request a second launch makes instead of starting
// its own copy of the app. See app/cmd/agenttik and app/internal/single.
func (s *Server) raiseWindow(c *fiber.Ctx) error {
	return c.JSON(fiber.Map{"raised": s.foreground != nil && s.foreground()})
}

// apiError is the body returned for any failed API call.
type apiError struct {
	Error string `json:"error"`
}

// choiceConflict is the body of a prompt refused because the running turn
// takes prompts only on another choice than the prompt's.
type choiceConflict struct {
	Error   string        `json:"error"`
	Running runner.Choice `json:"running"`
	Wanted  runner.Choice `json:"wanted"`
}

func errorHandler(c *fiber.Ctx, err error) error {
	// The window asks what to do from the two choices, so they come along.
	if mismatch := (*runner.ChoiceError)(nil); errors.As(err, &mismatch) {
		return c.Status(fiber.StatusConflict).JSON(choiceConflict{Error: err.Error(),
			Running: mismatch.Running, Wanted: mismatch.Wanted})
	}
	code := fiber.StatusInternalServerError
	switch {
	case errors.Is(err, store.ErrNotFound):
		code = fiber.StatusNotFound
	case errors.Is(err, store.ErrPathInUse):
		code = fiber.StatusConflict
	case errors.Is(err, store.ErrModeTitleTaken):
		code = fiber.StatusConflict
	case errors.Is(err, runner.ErrBusy):
		code = fiber.StatusConflict
	case errors.Is(err, runner.ErrNotRunning):
		code = fiber.StatusConflict
	case errors.Is(err, runner.ErrForcePending):
		code = fiber.StatusConflict
	case errors.Is(err, runner.ErrNotUnprocessed):
		code = fiber.StatusConflict
	case errors.Is(err, runner.ErrPromptKept):
		code = fiber.StatusConflict
	case errors.Is(err, runner.ErrApprovalGone):
		code = fiber.StatusConflict
	case errors.Is(err, runner.ErrBadReply), errors.Is(err, runner.ErrOtherProject):
		code = fiber.StatusBadRequest
	case errors.Is(err, runner.ErrUnknownAccount), errors.Is(err, runner.ErrAccountSignedOut):
		// Not a server fault: the task names a subscription that has been
		// removed, or one nothing has signed into yet. Signing in, or picking
		// another subscription for the task, is the fix.
		code = fiber.StatusBadRequest
	case errors.Is(err, terminals.ErrNotFound):
		code = fiber.StatusNotFound
	case errors.Is(err, agent.ErrNotImplemented):
		code = fiber.StatusNotImplemented
	default:
		var fe *fiber.Error
		if errors.As(err, &fe) {
			code = fe.Code
		}
	}
	return c.Status(code).JSON(apiError{Error: err.Error()})
}

func badRequest(format string, args ...any) error {
	return fiber.NewError(fiber.StatusBadRequest, fmt.Sprintf(format, args...))
}
