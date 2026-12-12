package browser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	ErrNoPage   = errors.New("no browser page is open in this run; call browser_open first")
	ErrStaleRef = errors.New("stale ref: it belongs to an earlier snapshot, the page navigated, or the element is gone; call browser_snapshot again and use its refs")
)

type View struct {
	Size   string  `json:"size"`
	Width  int     `json:"width"`
	Height int     `json:"height"`
	Scale  float64 `json:"device_scale"`
	Mobile bool    `json:"mobile"`
	Theme  string  `json:"theme"`
}

var Sizes = map[string]View{
	"desktop": {Size: "desktop", Width: 1280, Height: 800, Scale: 1},
	"mobile":  {Size: "mobile", Width: 390, Height: 844, Scale: 2, Mobile: true},
}

func (v View) with(size, theme string) (View, error) {
	if size != "" {
		next, ok := Sizes[size]
		if !ok {
			return v, errors.New("size must be desktop or mobile")
		}
		next.Theme = v.Theme
		v = next
	}
	if theme != "" {
		if theme != "light" && theme != "dark" {
			return v, errors.New("theme must be light or dark")
		}
		v.Theme = theme
	}
	return v, nil
}

type OpenRequest struct {
	devPreview    bool
	checked       *checkedDocument
	document      string
	preview       bool
	kept          string
	URL           string
	Dev           bool
	Loop          bool
	Visible       bool
	Masked        bool
	HTML          string
	Size          string
	Theme         string
	Interactive   bool
	Workspace     string
	RunID         string
	RequestID     string
	Visits        *Visits
	Site          SiteAccess
	SaveDownloads bool

	CheckDevOwner func(context.Context) error `json:"-"`
}

type PageInfo struct {
	StateLocator   string    `json:"state_locator,omitempty"`
	Path           string    `json:"path,omitempty"`
	DocumentSHA256 string    `json:"document_sha256,omitempty"`
	Notice         string    `json:"notice,omitempty"`
	Mode           string    `json:"mode"`
	RequestedURL   string    `json:"requested_url,omitempty"`
	Origin         string    `json:"origin,omitempty"`
	URL            string    `json:"url"`
	Title          string    `json:"title,omitempty"`
	View           View      `json:"view"`
	Settled        bool      `json:"settled"`
	Blocked        int       `json:"blocked_requests"`
	OpenedAt       time.Time `json:"opened_at"`
}

type Page struct {
	app         appOrigin
	checked     *checkedDocument
	m           *Manager
	key         string
	mode        string
	Masked      bool
	origin      string
	kept        string
	console     *consoleLog
	conn        driver
	executable  string
	runCtx      context.Context
	window      bool
	preview     atomic.Bool
	target      string
	gateMu      sync.Mutex
	authorized  string
	navigation  uint64
	visits      *Visits
	workers     map[string]string
	site        SiteAccess
	downloadDir string
	session     string
	mainFrame   string
	ctx         context.Context
	cancel      context.CancelFunc
	release     func()
	dataDir     string
	loopDone    chan struct{}
	closeOnce   sync.Once
	closeErr    error
	idle        *time.Timer
	stopRun     func() bool
	unlock      func() error

	checkDevOwner func(context.Context) error

	mu   sync.Mutex
	view View
	snap *snapshotState

	dialog    publicDialog
	interrupt context.CancelFunc
	authHint  bool
	ev        sync.Mutex
	changed   chan struct{}
	children  map[string]string
	inflight  map[string]bool
	idleLoads map[string]bool
	loads     *loadedDocuments
	navigated bool
	document  string
	requests  map[string]string
	blocked   atomic.Int64
}

func (p *Page) attach(ctx context.Context, target string) error {
	p.target = target
	var attached struct {
		Session string `json:"sessionId"`
	}
	if err := p.conn.call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": target, "flatten": true}, &attached); err != nil {
		return err
	}
	p.ev.Lock()
	p.session = attached.Session
	p.ev.Unlock()
	if err := p.gateSession(ctx, p.session); err != nil {
		return err
	}
	if p.mode == "dev" && !p.window {
		if err := p.conn.call(ctx, p.session, "Page.bringToFront", map[string]any{}, nil); err != nil {
			return err
		}
		if err := p.conn.call(ctx, p.session, "Emulation.setFocusEmulationEnabled", map[string]any{"enabled": true}, nil); err != nil {
			return err
		}
	}
	if err := p.conn.call(ctx, "", "Browser.setDownloadBehavior", map[string]any{"behavior": "deny"}, nil); err != nil {
		return err
	}
	if err := p.applyView(ctx, p.view); err != nil {
		return err
	}
	var frame struct {
		Tree struct {
			Frame struct {
				ID string `json:"id"`
			} `json:"frame"`
		} `json:"frameTree"`
	}
	if err := p.conn.call(ctx, p.session, "Page.getFrameTree", map[string]any{}, &frame); err != nil {
		return err
	}
	p.ev.Lock()
	p.mainFrame = frame.Tree.Frame.ID
	p.ev.Unlock()
	return nil
}

func (p *Page) gateSession(ctx context.Context, session string) error {
	sockets := []string{"ws://*", "wss://*"}
	if p.mode == "dev" && p.checkDevOwner == nil {
		sockets = []string{}
	}
	commands := []struct {
		method string
		params any
	}{
		{"Page.enable", map[string]any{}},
		{"Network.enable", map[string]any{}},
		{"Network.setBypassServiceWorker", map[string]any{"bypass": true}},
		{"Network.setBlockedURLs", map[string]any{"urls": sockets}},
		{"Page.setLifecycleEventsEnabled", map[string]any{"enabled": true}},
		{"Fetch.enable", map[string]any{"patterns": []map[string]any{{"urlPattern": "*", "requestStage": "Request"}}, "handleAuthRequests": true}},
		{"Target.setAutoAttach", map[string]any{"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true}},
	}
	switch p.mode {
	case "local":
		commands = append(commands, struct {
			method string
			params any
		}{"Emulation.setScriptExecutionDisabled", map[string]any{"value": true}})
	case "dev":
		commands = append(commands, struct {
			method string
			params any
		}{"Runtime.enable", map[string]any{}}, struct {
			method string
			params any
		}{"Log.enable", map[string]any{}})
	}
	for _, command := range commands {
		if err := p.conn.call(ctx, session, command.method, command.params, nil); err != nil {
			return err
		}
	}
	if p.Masked {
		return installMaskStyle(ctx, p.conn, session)
	}
	return nil
}

func (p *Page) applyView(ctx context.Context, view View) error {
	if err := p.conn.call(ctx, p.session, "Emulation.setDeviceMetricsOverride", map[string]any{
		"width": view.Width, "height": view.Height, "deviceScaleFactor": view.Scale, "mobile": view.Mobile,
	}, nil); err != nil {
		return err
	}
	return p.conn.call(ctx, p.session, "Emulation.setEmulatedMedia", map[string]any{
		"features": []map[string]string{{"name": "prefers-color-scheme", "value": view.Theme}},
	}, nil)
}

func (p *Page) navigate(ctx context.Context, rawURL string) (bool, error) {
	var nav struct {
		FrameID   string `json:"frameId"`
		LoaderID  string `json:"loaderId"`
		ErrorText string `json:"errorText"`
	}
	if err := p.conn.call(ctx, p.session, "Page.navigate", map[string]any{"url": rawURL}, &nav); err != nil {
		return false, err
	}
	if nav.ErrorText != "" {
		return false, fmt.Errorf("browser navigation: %s", nav.ErrorText)
	}
	if p.window && nav.LoaderID == "" {
		return true, nil
	}
	load, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	for {
		p.ev.Lock()
		settled, changed := p.idleLoads[nav.LoaderID], p.changed
		p.ev.Unlock()
		if settled {
			return true, nil
		}
		select {
		case <-changed:
		case <-load.Done():
			return false, ctx.Err()
		case <-p.conn.disconnected():
			return false, fmt.Errorf("Chromium disconnected before the page settled: %w", p.conn.failure())
		}
	}
}

func (p *Page) setContent(ctx context.Context, html string) error {
	document := "data:text/html;charset=utf-8;base64," + base64.StdEncoding.EncodeToString([]byte(html))
	if _, err := loadDocument(ctx, p.conn, p.session, document, p.loads); err != nil {
		return err
	}
	_, err := p.evaluate(ctx, `document.fonts.ready.then(() => true)`, nil)
	return err
}

type location struct {
	URL   string `json:"url"`
	Title string `json:"title"`
}

func (p *Page) location(ctx context.Context) (location, error) {
	value, err := p.documentLocation(ctx)
	if p.Masked {
		value.URL = MaskURL(value.URL)
	}
	return value, err
}

func (p *Page) documentLocation(ctx context.Context) (location, error) {
	var value location
	_, err := p.evaluate(ctx, `({url: location.href, title: document.title.slice(0, 1024)})`, &value)
	if p.app.local != "" && err == nil {
		source := p.app.source(value.URL)
		if source == value.URL {
			return value, ErrPreviewRedirect
		}
		value.URL = source
	}
	if p.mode == "local" {
		value.URL = localDocumentURL
	}
	return value, err
}

func (p *Page) evaluate(ctx context.Context, expression string, value any) (json.RawMessage, error) {
	world, err := p.world(ctx)
	if err != nil {
		return nil, err
	}
	return p.run(ctx, "Runtime.evaluate", map[string]any{
		"expression": expression, "contextId": world, "returnByValue": true, "awaitPromise": true,
	}, value)
}

func (p *Page) world(ctx context.Context) (int, error) {
	var world struct {
		ID int `json:"executionContextId"`
	}
	err := p.conn.call(ctx, p.session, "Page.createIsolatedWorld",
		map[string]any{"frameId": p.mainFrame, "worldName": "biv-core-page"}, &world)
	return world.ID, err
}

func (p *Page) callOn(ctx context.Context, function string, options any, refs []string, value any) error {
	backends := make([]int, 0, len(refs))
	for _, ref := range refs {
		target, err := p.resolve(ref)
		if err != nil {
			return err
		}
		if target.Session != p.session || target.Frame != "" {
			return fmt.Errorf("ref %s is inside a frame; this check reads the main document", ref)
		}
		backends = append(backends, target.Backend)
	}
	return p.callNodes(ctx, function, options, backends, value)
}

func (p *Page) callNodes(ctx context.Context, function string, options any, backends []int, value any) error {
	world, err := p.world(ctx)
	if err != nil {
		return err
	}
	arguments := []map[string]any{{"value": options}}
	for _, backend := range backends {
		var resolved struct {
			Object struct {
				ID string `json:"objectId"`
			} `json:"object"`
		}
		if err := p.conn.call(ctx, p.session, "DOM.resolveNode", map[string]any{
			"backendNodeId": backend, "executionContextId": world}, &resolved); err != nil {
			if cdpGone(err) {
				return fmt.Errorf("%w: %v", ErrStaleRef, err)
			}
			return err
		}
		arguments = append(arguments, map[string]any{"objectId": resolved.Object.ID})
	}
	_, err = p.run(ctx, "Runtime.callFunctionOn", map[string]any{"functionDeclaration": function,
		"executionContextId": world, "arguments": arguments, "returnByValue": true, "awaitPromise": true}, value)
	return err
}

func (p *Page) run(ctx context.Context, method string, params map[string]any, value any) (json.RawMessage, error) {
	var reply struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		Exception *struct {
			Text      string `json:"text"`
			Exception struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	if err := p.conn.call(ctx, p.session, method, params, &reply); err != nil {
		return nil, err
	}
	if reply.Exception != nil {
		return nil, fmt.Errorf("page evaluation failed: %s %s", reply.Exception.Text, reply.Exception.Exception.Description)
	}
	if value != nil {
		if err := json.Unmarshal(reply.Result.Value, value); err != nil {
			return nil, err
		}
	}
	return reply.Result.Value, nil
}

func (p *Page) bump() {
	close(p.changed)
	p.changed = make(chan struct{})
}

func (p *Page) loop() {
	defer close(p.loopDone)
	for {
		select {
		case <-p.ctx.Done():
			return
		case <-p.conn.disconnected():
			return
		case event := <-p.conn.eventStream():
			if err := handlePageEvent(p, event); err != nil && p.ctx.Err() == nil {
				p.conn.fail(fmt.Errorf("browser page event: %w", err))
				return
			}
		}
	}
}

func (p *Page) handle(event packet) error {
	switch event.Method {
	case "Page.javascriptDialogClosed":
		if p.Masked && p.window && event.SessionID == p.mainSession() {
			p.ev.Lock()
			p.dialog.Origin = ""
			p.ev.Unlock()
		}
	case "Fetch.requestPaused", "Fetch.authRequired", "Page.javascriptDialogOpening":
		return p.networkEvent(event)
	case "Target.attachedToTarget":
		var value struct {
			Session string `json:"sessionId"`
			Target  struct {
				ID   string `json:"targetId"`
				Type string `json:"type"`
				URL  string `json:"url"`
			} `json:"targetInfo"`
		}
		if err := json.Unmarshal(event.Params, &value); err != nil {
			return err
		}
		if value.Target.Type != "iframe" {
			if value.Target.Type == "worker" && event.SessionID == p.mainSession() && p.authorized != "" && siteOrigin(value.Target.URL) == p.authorized {
				return p.startWorker(value.Session)
			}
			p.blocked.Add(1)
			if p.mode == "dev" && strings.Contains(value.Target.Type, "worker") {
				p.console.add(ConsoleEntry{Kind: "worker_paused", Level: "warning", Text: "a " + value.Target.Type + " was not started"})
			}
			return nil
		}
		if err := p.gateSession(p.ctx, value.Session); err != nil {
			return err
		}
		p.ev.Lock()
		p.children[value.Target.ID] = value.Session
		p.bump()
		p.ev.Unlock()
		return p.conn.call(p.ctx, value.Session, "Runtime.runIfWaitingForDebugger", map[string]any{}, nil)
	case "Target.detachedFromTarget":
		var value struct {
			Session string `json:"sessionId"`
		}
		if err := json.Unmarshal(event.Params, &value); err != nil {
			return err
		}
		p.ev.Lock()
		delete(p.workers, value.Session)
		for frame, session := range p.children {
			if session == value.Session {
				delete(p.children, frame)
			}
		}
		p.bump()
		p.ev.Unlock()
	case "Page.lifecycleEvent":
		var value lifecycle
		if err := json.Unmarshal(event.Params, &value); err != nil {
			return err
		}
		if value.Name == "load" && event.SessionID == p.mainSession() {
			p.loads.add(value.LoaderID)
		}
		if value.Name == "networkIdle" && event.SessionID == p.mainSession() {
			p.ev.Lock()
			p.idleLoads[value.LoaderID] = true
			p.bump()
			p.ev.Unlock()
		}
	case "Page.frameNavigated":
		var value struct {
			Frame struct {
				ParentID string `json:"parentId"`
				LoaderID string `json:"loaderId"`
				URL      string `json:"url"`
			} `json:"frame"`
		}
		if err := json.Unmarshal(event.Params, &value); err != nil {
			return err
		}
		if value.Frame.ParentID == "" && event.SessionID == p.mainSession() {
			if p.Masked {
				p.navigation++
				if err := p.committedSite(value.Frame.URL); err != nil {
					return err
				}
				if p.m.checkURL(value.Frame.URL, nil) == nil {
					p.visits.Record(value.Frame.URL)
				}
			}
			p.ev.Lock()
			p.navigated, p.document = true, value.Frame.LoaderID
			p.bump()
			p.ev.Unlock()
		}
	case "Network.requestWillBeSent", "Network.loadingFinished", "Network.loadingFailed":
		var value struct {
			ID      string `json:"requestId"`
			Request struct {
				URL string `json:"url"`
			} `json:"request"`
			ErrorText string `json:"errorText"`
			Canceled  bool   `json:"canceled"`
		}
		if err := json.Unmarshal(event.Params, &value); err != nil {
			return err
		}
		key := event.SessionID + "/" + value.ID
		p.ev.Lock()
		url := p.requests[key]
		if event.Method == "Network.requestWillBeSent" {
			p.inflight[key] = true
			if p.mode == "dev" && len(p.requests) < maxTrackedRequests {
				p.requests[key] = value.Request.URL
			}
		} else {
			delete(p.inflight, key)
			delete(p.requests, key)
		}
		p.bump()
		p.ev.Unlock()
		if p.mode == "dev" && event.Method == "Network.loadingFailed" && !value.Canceled &&
			!strings.Contains(value.ErrorText, "ERR_BLOCKED_BY_CLIENT") {
			p.console.add(ConsoleEntry{Kind: "request_failed", Level: "error", URL: url, Text: value.ErrorText})
		}
	case "Network.responseReceived", "Runtime.consoleAPICalled", "Runtime.exceptionThrown", "Log.entryAdded":
		if p.mode == "dev" {
			return p.console.record(event)
		}
	}
	return nil
}

func (p *Page) mainSession() string {
	p.ev.Lock()
	defer p.ev.Unlock()
	return p.session
}
