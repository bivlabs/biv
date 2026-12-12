package browser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
)

func observeHTMLPage(ctx context.Context, conn *pipe, request HTMLRequest) (result Result, err error) {
	result.Mode = "local"
	ctx, fail := context.WithCancelCause(ctx)
	defer fail(nil)
	var target struct {
		ID string `json:"targetId"`
	}
	if err := conn.call(ctx, "", "Target.createTarget", map[string]any{"url": "about:blank", "background": true}, &target); err != nil {
		return result, err
	}
	var attached struct {
		Session string `json:"sessionId"`
	}
	if err := conn.call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": target.ID, "flatten": true}, &attached); err != nil {
		return result, err
	}
	session := attached.Session
	var blocked atomic.Int64
	loads := newLoadedDocuments()
	eventsCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := blockObservationRequests(eventsCtx, conn, session, &blocked, loads); eventsCtx.Err() == nil {
			fail(err)
		}
	}()
	defer func() {
		stop()
		<-done
		result.Blocked = int(blocked.Load())
		if err != nil && context.Cause(ctx) != nil {
			err = errors.Join(err, context.Cause(ctx))
		}
	}()
	for _, command := range []struct {
		method string
		params any
	}{
		{"Page.enable", map[string]any{}},
		{"Page.setLifecycleEventsEnabled", map[string]any{"enabled": true}},
		{"Network.setBypassServiceWorker", map[string]any{"bypass": true}},
		{"Emulation.setScriptExecutionDisabled", map[string]any{"value": true}},
		{"Emulation.setDeviceMetricsOverride", map[string]any{"width": request.Width, "height": request.Height, "deviceScaleFactor": 1, "mobile": false}},
		{"Fetch.enable", map[string]any{"patterns": []map[string]any{{"urlPattern": "*", "requestStage": "Request"}}, "handleAuthRequests": true}},
		{"Target.setAutoAttach", map[string]any{"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true}},
	} {
		if err := conn.call(ctx, session, command.method, command.params, nil); err != nil {
			return result, err
		}
	}
	if err := conn.call(ctx, "", "Browser.setDownloadBehavior", map[string]any{"behavior": "deny"}, nil); err != nil {
		return result, err
	}
	document := "data:text/html;charset=utf-8;base64," + base64.StdEncoding.EncodeToString([]byte(request.HTML))
	nav, err := loadDocument(ctx, conn, session, document, loads)
	if err != nil {
		return result, err
	}
	var world struct {
		ID int `json:"executionContextId"`
	}
	if err := conn.call(ctx, session, "Page.createIsolatedWorld",
		map[string]any{"frameId": nav.FrameID, "worldName": "biv-core-local-observation"}, &world); err != nil {
		return result, err
	}
	var snapshot struct {
		Result struct {
			Value struct {
				URL       string `json:"url"`
				Title     string `json:"title"`
				Text      string `json:"text"`
				Truncated bool   `json:"truncated"`
				Layout    Layout `json:"layout"`
			} `json:"value"`
		} `json:"result"`
		Exception json.RawMessage `json:"exceptionDetails"`
	}
	if err := conn.call(ctx, session, "Runtime.evaluate", map[string]any{
		"expression": localObservationScript, "contextId": world.ID, "returnByValue": true, "awaitPromise": true,
	}, &snapshot); err != nil {
		return result, err
	}
	if len(snapshot.Exception) != 0 || snapshot.Result.Value.URL != document {
		return result, errors.New("local document observation failed or navigated away")
	}
	value := snapshot.Result.Value
	result.FinalURL, result.Title, result.Text = localDocumentURL, value.Title, value.Text
	result.Truncated, result.Layout, result.Settled = value.Truncated, &value.Layout, true
	return result, nil
}

const localDocumentURL = "data:text/html"

type loadedDocuments struct {
	mu      sync.Mutex
	loaders map[string]bool
	changed chan struct{}
}

func newLoadedDocuments() *loadedDocuments {
	return &loadedDocuments{loaders: make(map[string]bool), changed: make(chan struct{})}
}

func (l *loadedDocuments) add(loader string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.loaders[loader] = true
	close(l.changed)
	l.changed = make(chan struct{})
}

func (l *loadedDocuments) wait(ctx context.Context, loader string, gone <-chan struct{}) error {
	for {
		l.mu.Lock()
		loaded, changed := l.loaders[loader], l.changed
		l.mu.Unlock()
		if loaded {
			return nil
		}
		select {
		case <-changed:
		case <-gone:
			return errors.New("Chromium disconnected before the local document loaded")
		case <-ctx.Done():
			return fmt.Errorf("local document did not finish loading: %w", ctx.Err())
		}
	}
}

type navigation struct {
	FrameID   string `json:"frameId"`
	LoaderID  string `json:"loaderId"`
	ErrorText string `json:"errorText"`
}

func loadDocument(ctx context.Context, conn driver, session, document string, loads *loadedDocuments) (navigation, error) {
	var nav navigation
	if err := conn.call(ctx, session, "Page.navigate", map[string]any{"url": document}, &nav); err != nil {
		return nav, err
	}
	if nav.ErrorText != "" {
		return nav, fmt.Errorf("local document did not load: %s", nav.ErrorText)
	}
	return nav, loads.wait(ctx, nav.LoaderID, conn.disconnected())
}

func blockObservationRequests(ctx context.Context, conn *pipe, session string, blocked *atomic.Int64, loads *loadedDocuments) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-conn.done:
			return conn.failure()
		case event := <-conn.events:
			if event.SessionID != session {
				continue
			}
			switch event.Method {
			case "Page.lifecycleEvent":
				var value lifecycle
				if err := json.Unmarshal(event.Params, &value); err != nil {
					return err
				}
				if value.Name == "load" {
					loads.add(value.LoaderID)
				}
			case "Fetch.requestPaused", "Fetch.authRequired":
				var request struct {
					ID string `json:"requestId"`
				}
				if err := json.Unmarshal(event.Params, &request); err != nil {
					return err
				}
				blocked.Add(1)
				method := "Fetch.failRequest"
				params := map[string]any{"requestId": request.ID, "errorReason": "BlockedByClient"}
				if event.Method == "Fetch.authRequired" {
					method = "Fetch.continueWithAuth"
					params = map[string]any{"requestId": request.ID, "authChallengeResponse": map[string]any{"response": "CancelAuth"}}
				}
				if err := conn.call(ctx, session, method, params, nil); err != nil {
					return err
				}
			case "Target.attachedToTarget":
				blocked.Add(1)
			}
		}
	}
}

const localObservationScript = `(async () => {
await document.fonts.ready;
const root = document.documentElement, text = document.body ? document.body.innerText : "";
const boxes = [], walker = document.createTreeWalker(document.body || root, NodeFilter.SHOW_TEXT);
let node, truncated = text.length > 32768;
while ((node = walker.nextNode())) {
  if (!node.nodeValue.trim()) continue;
  const range = document.createRange(); range.selectNodeContents(node);
  for (const rect of range.getClientRects()) {
    if (!rect.width || !rect.height) continue;
    if (boxes.length === 256) { truncated = true; break; }
    boxes.push({text: node.nodeValue.trim().slice(0, 80), x: rect.x, y: rect.y, width: rect.width, height: rect.height});
  }
  if (boxes.length === 256) { truncated = true; break; }
}
return {url: location.href, title: document.title.slice(0, 1024), text: text.slice(0, 32768), truncated,
layout: {width: innerWidth, height: innerHeight, document_width: root.scrollWidth, document_height: root.scrollHeight,
horizontal_overflow: root.scrollWidth > innerWidth, text_rects: boxes}};
})()`
