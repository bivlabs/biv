package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"time"
)

type lifecycle struct {
	Name     string `json:"name"`
	FrameID  string `json:"frameId"`
	LoaderID string `json:"loaderId"`
}

func (m *Manager) readPage(ctx context.Context, conn *pipe, rawURL string, origins []string, initial Result) (result Result, err error) {
	result = initial
	ctx, fail := context.WithCancelCause(ctx)
	defer fail(nil)
	defer func() {
		if err != nil && context.Cause(ctx) != nil {
			err = errors.Join(err, context.Cause(ctx))
		}
	}()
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
	life := make(chan lifecycle, 32)
	handlerErr := make(chan error, 1)
	eventsCtx, cancelEvents := context.WithCancel(ctx)
	var blocked atomic.Int64
	handlerDone := make(chan struct{})
	go func() {
		defer close(handlerDone)
		err := m.handleEvents(eventsCtx, conn, session, origins, life, &blocked)
		handlerErr <- err
		if eventsCtx.Err() == nil {
			fail(err)
		}
	}()
	defer func() {
		cancelEvents()
		<-handlerDone
	}()
	for _, command := range []struct {
		method string
		params any
	}{
		{"Page.enable", map[string]any{}},
		{"Network.setBypassServiceWorker", map[string]any{"bypass": true}},
		{"Network.setBlockedURLs", map[string]any{"urls": []string{"ws://*", "wss://*"}}},
		{"Page.setLifecycleEventsEnabled", map[string]any{"enabled": true}},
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
	var nav struct {
		FrameID   string `json:"frameId"`
		LoaderID  string `json:"loaderId"`
		ErrorText string `json:"errorText"`
	}
	if err := conn.call(ctx, session, "Page.navigate", map[string]any{"url": rawURL}, &nav); err != nil {
		return result, err
	}
	if nav.ErrorText != "" {
		return result, fmt.Errorf("browser navigation: %s", nav.ErrorText)
	}
	loadCtx, cancelLoad := context.WithTimeout(ctx, 25*time.Second)
	defer cancelLoad()
	var loadErr error
waiting:
	for {
		select {
		case event := <-life:
			if event.FrameID == nav.FrameID && event.LoaderID == nav.LoaderID && event.Name == "networkIdle" {
				result.Settled = true
				break waiting
			}
		case err := <-handlerErr:
			return result, err
		case <-loadCtx.Done():
			loadErr = fmt.Errorf("browser page did not settle: %w", loadCtx.Err())
			break waiting
		case <-conn.done:
			return result, fmt.Errorf("Chromium disconnected before the page settled: %w", conn.failure())
		}
	}
	var world struct {
		ID int `json:"executionContextId"`
	}
	if err := conn.call(ctx, session, "Page.createIsolatedWorld",
		map[string]any{"frameId": nav.FrameID, "worldName": "biv-core-read"}, &world); err != nil {
		return result, errors.Join(loadErr, err)
	}
	var snapshot struct {
		Result struct {
			Value struct {
				URL       string `json:"url"`
				Title     string `json:"title"`
				Text      string `json:"text"`
				Links     []Link `json:"links"`
				Truncated bool   `json:"truncated"`
			} `json:"value"`
		} `json:"result"`
		Exception json.RawMessage `json:"exceptionDetails"`
	}
	expression := `(() => {
const text = document.body ? document.body.innerText : "";
return {url: location.href, title: document.title.slice(0, 1024),
text: text.slice(0, 262146), truncated: text.length > 262146,
links: Array.from(document.querySelectorAll("a[href]")).slice(0, 300)
.map(a => ({text: (a.innerText || "").trim().slice(0, 512), url: a.href.slice(0, 8192)}))
.filter(a => a.text && a.url.startsWith("https://")).slice(0, 100)};
})()`
	if err := conn.call(ctx, session, "Runtime.evaluate", map[string]any{
		"expression": expression, "contextId": world.ID, "returnByValue": true,
	}, &snapshot); err != nil {
		return result, errors.Join(loadErr, err)
	}
	if len(snapshot.Exception) > 0 {
		return result, errors.Join(loadErr, errors.New("rendered text extraction failed"))
	}
	value := snapshot.Result.Value
	result.FinalURL, result.Title, result.Text = value.URL, value.Title, value.Text
	result.Links, result.Truncated, result.Blocked = value.Links, value.Truncated, int(blocked.Load())
	if err := m.checkURL(result.FinalURL, origins); err != nil {
		return Result{RequestedURL: rawURL, Mode: result.Mode, Profile: result.Profile}, err
	}
	trimResult(&result)
	return result, loadErr
}

func (m *Manager) handleEvents(ctx context.Context, conn *pipe, session string, origins []string,
	life chan<- lifecycle, blocked *atomic.Int64) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-conn.done:
			return fmt.Errorf("Chromium event connection closed: %w", conn.failure())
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
				if value.Name != "networkIdle" {
					continue
				}
				select {
				case life <- value:
				case <-ctx.Done():
					return ctx.Err()
				default:
					return errors.New("Chromium lifecycle event buffer exceeded")
				}
			case "Fetch.requestPaused":
				var value struct {
					ID      string `json:"requestId"`
					Request struct {
						URL    string `json:"url"`
						Method string `json:"method"`
					} `json:"request"`
				}
				if err := json.Unmarshal(event.Params, &value); err != nil {
					return err
				}
				method := "Fetch.continueRequest"
				params := map[string]any{"requestId": value.ID}
				if !m.allowRequest(value.Request.Method, value.Request.URL, origins) {
					blocked.Add(1)
					method, params["errorReason"] = "Fetch.failRequest", "BlockedByClient"
				}
				if err := conn.call(ctx, session, method, params, nil); err != nil {
					return err
				}
			case "Fetch.authRequired":
				var value struct {
					ID string `json:"requestId"`
				}
				if err := json.Unmarshal(event.Params, &value); err != nil {
					return err
				}
				blocked.Add(1)
				if err := conn.call(ctx, session, "Fetch.continueWithAuth", map[string]any{
					"requestId": value.ID, "authChallengeResponse": map[string]any{"response": "CancelAuth"},
				}, nil); err != nil {
					return err
				}
			case "Page.javascriptDialogOpening":
				blocked.Add(1)
				if err := conn.call(ctx, session, "Page.handleJavaScriptDialog", map[string]any{"accept": false}, nil); err != nil {
					return err
				}
			case "Target.attachedToTarget":
				blocked.Add(1)
			}
		}
	}
}
