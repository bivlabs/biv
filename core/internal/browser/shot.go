package browser

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/bivlabs/biv/core/internal/images"
)

const jpegAbove = 3 << 20

type Rect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type ShotRequest struct {
	Kind   string
	Ref    string
	Region *Rect
	Scale  float64
	Size   string
	Theme  string
}

type Shot struct {
	Data      []byte    `json:"-"`
	MediaType string    `json:"media_type"`
	Bytes     int       `json:"bytes"`
	Width     int       `json:"width"`
	Height    int       `json:"height"`
	SHA256    string    `json:"sha256"`
	Kind      string    `json:"kind"`
	Ref       string    `json:"ref,omitempty"`
	Clip      *Rect     `json:"clip,omitempty"`
	Scale     float64   `json:"scale"`
	View      View      `json:"view"`
	URL       string    `json:"url"`
	Title     string    `json:"title,omitempty"`
	Truncated bool      `json:"truncated"`
	TakenAt   time.Time `json:"taken_at"`
	Target    *Target   `json:"-"`
}

func (request ShotRequest) normalized() (ShotRequest, error) {
	switch request.Kind {
	case "viewport", "full_page":
		if request.Ref != "" || request.Region != nil || request.Scale != 0 && request.Scale != 1 {
			return request, errors.New("viewport and full_page take no ref, region or scale")
		}
		request.Scale = 1
	case "element":
		if request.Ref == "" || request.Region != nil {
			return request, errors.New("an element screenshot needs a ref and no region")
		}
		if request.Scale == 0 {
			request.Scale = 1
		}
	case "region":
		if request.Region == nil || request.Ref != "" {
			return request, errors.New("a region screenshot needs x, y, width and height and no ref")
		}
		if r := request.Region; r.X < 0 || r.Y < 0 || r.Width < 1 || r.Height < 1 {
			return request, errors.New("a region needs x, y >= 0 and width, height >= 1 CSS pixels")
		}
		if request.Scale == 0 {
			request.Scale = 2
		}
	default:
		return request, errors.New("kind must be viewport, full_page, element or region")
	}
	if request.Scale < 1 || request.Scale > 4 {
		return request, errors.New("scale must be 1..4")
	}
	return request, nil
}

func fit(clip Rect, pixelScale float64) (Rect, bool, error) {
	maxSide := float64(images.MaxDimension) / pixelScale
	if clip.Width > maxSide {
		return clip, false, fmt.Errorf("the capture is wider than %d pixels at this scale; use a smaller scale or region", images.MaxDimension)
	}
	maxHeight := math.Min(maxSide, float64(images.MaxPixels)/(clip.Width*pixelScale*pixelScale))
	if clip.Height > maxHeight {
		clip.Height = math.Floor(maxHeight)
		return clip, true, nil
	}
	return clip, false, nil
}

type layoutMetrics struct {
	Content struct {
		Width  float64 `json:"width"`
		Height float64 `json:"height"`
	} `json:"cssContentSize"`
	Visual struct {
		PageX float64 `json:"pageX"`
		PageY float64 `json:"pageY"`
	} `json:"cssVisualViewport"`
}

func (p *Page) metrics(ctx context.Context) (layoutMetrics, error) {
	var value layoutMetrics
	err := p.conn.call(ctx, p.session, "Page.getLayoutMetrics", map[string]any{}, &value)
	return value, err
}

func (p *Page) quad(ctx context.Context, target refTarget, which string) (Rect, error) {
	var box struct {
		Model map[string]any `json:"model"`
	}
	if err := p.conn.call(ctx, target.Session, "DOM.getBoxModel", map[string]any{"backendNodeId": target.Backend}, &box); err != nil {
		if cdpGone(err) {
			return Rect{}, fmt.Errorf("%w: %v", ErrStaleRef, err)
		}
		return Rect{}, err
	}
	points, _ := box.Model[which].([]any)
	if len(points) != 8 {
		return Rect{}, errors.New("the element has no box")
	}
	minX, minY, maxX, maxY := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for i, point := range points {
		value, _ := point.(float64)
		if i%2 == 0 {
			minX, maxX = math.Min(minX, value), math.Max(maxX, value)
		} else {
			minY, maxY = math.Min(minY, value), math.Max(maxY, value)
		}
	}
	return Rect{X: minX, Y: minY, Width: maxX - minX, Height: maxY - minY}, nil
}

func (p *Page) box(ctx context.Context, target refTarget) (Rect, error) {
	for owner := target.Owner; owner != nil; owner = owner.Owner {
		if err := p.conn.call(ctx, owner.Session, "DOM.scrollIntoViewIfNeeded", map[string]any{"backendNodeId": owner.Backend}, nil); err != nil && cdpGone(err) {
			return Rect{}, fmt.Errorf("%w: %v", ErrStaleRef, err)
		}
	}
	if err := p.conn.call(ctx, target.Session, "DOM.scrollIntoViewIfNeeded", map[string]any{"backendNodeId": target.Backend}, nil); err != nil && cdpGone(err) {
		return Rect{}, fmt.Errorf("%w: %v", ErrStaleRef, err)
	}
	rect, err := p.quad(ctx, target, "border")
	if err != nil {
		return Rect{}, err
	}
	for owner := target.Owner; owner != nil; owner = owner.Owner {
		frame, err := p.quad(ctx, *owner, "content")
		if err != nil {
			return Rect{}, err
		}
		rect.X, rect.Y = rect.X+frame.X, rect.Y+frame.Y
	}
	if rect.Width < 1 || rect.Height < 1 {
		return Rect{}, errors.New("the element has no visible box")
	}
	return rect, nil
}

func (p *Page) capture(ctx context.Context, params map[string]any) ([]byte, error) {
	var reply struct {
		Data string `json:"data"`
	}
	if err := p.conn.call(ctx, p.session, "Page.captureScreenshot", params, &reply); err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(reply.Data)
}

func (m *Manager) Screenshot(ctx context.Context, workspace, runID string, request ShotRequest) (shot Shot, err error) {
	request, err = request.normalized()
	if err != nil {
		return shot, err
	}
	shot.Kind, shot.Ref, shot.Scale = request.Kind, request.Ref, request.Scale
	err = m.action(ctx, workspace, runID, func(ctx context.Context, p *Page) error {
		shot, err = p.shoot(ctx, request, false)
		return err
	})
	return shot, err
}

func (p *Page) shoot(ctx context.Context, request ShotRequest, lossless bool) (Shot, error) {
	shot := Shot{Kind: request.Kind, Ref: request.Ref, Scale: request.Scale}
	view, err := p.view.with(request.Size, request.Theme)
	if err != nil {
		return shot, err
	}
	if view != p.view {
		if err := p.applyView(ctx, view); err != nil {
			return shot, err
		}
		p.view = view
	}
	shot.View = view
	metrics, err := p.metrics(ctx)
	if err != nil {
		return shot, err
	}
	var clip *Rect
	switch request.Kind {
	case "full_page":
		clip = &Rect{Width: math.Ceil(metrics.Content.Width), Height: math.Ceil(metrics.Content.Height)}
	case "element":
		target, err := p.resolve(request.Ref)
		if err != nil {
			return shot, err
		}
		shot.Target = p.snap.target(request.Ref)
		box, err := p.box(ctx, target)
		if err != nil {
			return shot, err
		}
		if metrics, err = p.metrics(ctx); err != nil {
			return shot, err
		}
		box.X, box.Y = box.X+metrics.Visual.PageX, box.Y+metrics.Visual.PageY
		clip = &box
	case "region":
		region := *request.Region
		if region.X >= metrics.Content.Width || region.Y >= metrics.Content.Height {
			return shot, fmt.Errorf("the region starts outside the page (%.0fx%.0f CSS pixels)", metrics.Content.Width, metrics.Content.Height)
		}
		region.Width = math.Min(region.Width, metrics.Content.Width-region.X)
		region.Height = math.Min(region.Height, metrics.Content.Height-region.Y)
		clip = &region
	}
	params := map[string]any{"format": "png"}
	if clip != nil {
		fitted, cut, err := fit(*clip, view.Scale*request.Scale)
		if err != nil {
			return shot, err
		}
		clip, shot.Truncated = &fitted, cut
		params["captureBeyondViewport"] = true
		params["clip"] = map[string]any{"x": clip.X, "y": clip.Y, "width": clip.Width, "height": clip.Height, "scale": request.Scale}
	}
	data, err := p.capture(ctx, params)
	if err != nil {
		return shot, err
	}
	if len(data) > jpegAbove && !lossless {
		params["format"], params["quality"] = "jpeg", 80
		if data, err = p.capture(ctx, params); err != nil {
			return shot, err
		}
	}
	ref, err := images.Inspect(data)
	if err != nil {
		return shot, fmt.Errorf("the screenshot is not a usable image: %w", err)
	}
	where, err := p.location(ctx)
	if err != nil {
		return shot, err
	}
	sum := sha256.Sum256(data)
	shot.Data, shot.MediaType, shot.Bytes, shot.Width, shot.Height = data, ref.MediaType, ref.Bytes, ref.Width, ref.Height
	shot.SHA256, shot.Clip, shot.URL, shot.Title = hex.EncodeToString(sum[:]), clip, where.URL, where.Title
	shot.TakenAt = time.Now().UTC()
	return shot, nil
}
