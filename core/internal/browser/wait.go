package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const networkQuiet = 500 * time.Millisecond

type WaitRequest struct {
	Text        string
	TextGone    string
	Content     bool
	NetworkIdle bool
	Timeout     time.Duration
}

type WaitResult struct {
	Condition string `json:"condition"`
	Value     string `json:"value,omitempty"`
	Met       bool   `json:"met"`
	ElapsedMS int64  `json:"elapsed_ms"`
	Limit     int64  `json:"limit_ms"`
	URL       string `json:"url,omitempty"`
}

func (m *Manager) Wait(ctx context.Context, workspace, runID string, request WaitRequest) (result WaitResult, err error) {
	set := 0
	for _, chosen := range []bool{request.Text != "", request.TextGone != "", request.Content, request.NetworkIdle} {
		if chosen {
			set++
		}
	}
	if set != 1 || len(request.Text) > 512 || len(request.TextGone) > 512 {
		return result, errors.New("wait needs exactly one of text, text_gone, content or network_idle (texts up to 512 bytes)")
	}
	if request.Timeout == 0 {
		request.Timeout = 10 * time.Second
	}
	if request.Timeout < time.Second || request.Timeout > 30*time.Second {
		return result, errors.New("timeout_seconds must be 1..30")
	}
	result.Limit = request.Timeout.Milliseconds()
	switch {
	case request.Text != "":
		result.Condition, result.Value = "text", request.Text
	case request.TextGone != "":
		result.Condition, result.Value = "text_gone", request.TextGone
	case request.Content:
		result.Condition = "content"
	default:
		result.Condition = "network_idle"
	}
	started := time.Now()
	err = m.action(ctx, workspace, runID, func(ctx context.Context, p *Page) error {
		bounded, cancel := context.WithTimeout(ctx, request.Timeout)
		defer cancel()
		var err error
		if request.NetworkIdle {
			result.Met, err = p.networkIdle(bounded)
		} else {
			result.Met, err = p.domCondition(bounded, request)
		}
		if err != nil {
			return err
		}
		where, err := p.location(ctx)
		result.URL = where.URL
		return err
	})
	result.ElapsedMS = time.Since(started).Milliseconds()
	if err == nil && !result.Met {
		err = fmt.Errorf("condition %s was not met within %s", result.Condition, request.Timeout)
	}
	return result, err
}

func (p *Page) networkIdle(ctx context.Context) (bool, error) {
	var quiet *time.Timer
	defer func() {
		if quiet != nil {
			quiet.Stop()
		}
	}()
	for {
		p.ev.Lock()
		busy, changed := len(p.inflight) > 0, p.changed
		p.ev.Unlock()
		if busy && quiet != nil {
			quiet.Stop()
			quiet = nil
		} else if !busy && quiet == nil {
			quiet = time.NewTimer(networkQuiet)
		}
		var fired <-chan time.Time
		if quiet != nil {
			fired = quiet.C
		}
		select {
		case <-changed:
		case <-fired:
			return true, nil
		case <-ctx.Done():
			return false, nil
		case <-p.conn.disconnected():
			return false, p.conn.failure()
		}
	}
}

func (p *Page) domCondition(ctx context.Context, request WaitRequest) (bool, error) {
	want, gone := request.Text, false
	if request.TextGone != "" {
		want, gone = request.TextGone, true
	}
	literal, err := json.Marshal(want)
	if err != nil {
		return false, err
	}
	deadline, _ := ctx.Deadline()
	expression := fmt.Sprintf(`(async () => {
const want = %s, gone = %t, content = %t, limit = %d;
const check = () => {
  const text = document.body ? document.body.innerText : "";
  if (content) return text.trim().length > 0 || !!document.querySelector("img, canvas, svg, video");
  return gone ? !text.includes(want) : text.includes(want);
};
if (check()) return true;
return await new Promise(resolve => {
  const observer = new MutationObserver(() => {
    if (check()) { observer.disconnect(); clearTimeout(timer); resolve(true); }
  });
  observer.observe(document, {subtree: true, childList: true, characterData: true, attributes: true});
  const timer = setTimeout(() => { observer.disconnect(); resolve(check()); }, limit);
});
})()`, literal, gone, request.Content, time.Until(deadline).Milliseconds())
	var met bool
	if _, err := p.evaluate(ctx, expression, &met); err != nil {
		if ctx.Err() != nil {
			return false, nil
		}
		return false, err
	}
	return met, nil
}
