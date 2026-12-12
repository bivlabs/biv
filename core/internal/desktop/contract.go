package desktop

import (
	"context"
	"errors"
)

type Helper interface {
	Ensure(context.Context) (*Client, error)
}

var ErrUnavailable = errors.New("No Biv screen answered, so Biv can't use this Mac right now.")

const Version = 1

const (
	HelloMethod       = "helper/hello"
	ListMethod        = "apps/list"
	ObserveMethod     = "window/observe"
	ResolveMethod     = "target/resolve"
	ActMethod         = "window/act"
	PermissionsMethod = "permissions/open"
	TaskBeginMethod   = "task/begin"
	TaskEndMethod     = "task/end"

	AppLaunched          = "app_launched"
	FocusedWindowChanged = "focused_window_changed"
	Stopped              = "stopped"
	Intervened           = "intervened"
	PermissionsChanged   = "permissions_changed"
)

type Permissions struct {
	Accessibility   bool `json:"accessibility"`
	ScreenRecording bool `json:"screen_recording"`
}

type Hello struct {
	Token       string      `json:"token"`
	Version     int         `json:"version"`
	Permissions Permissions `json:"permissions"`
	Hosts       []App       `json:"hosts,omitempty"`
	Refused     string      `json:"refused,omitempty"`
}

const (
	RefusedMultiplexer = "multiplexer"
	RefusedRemoteLogin = "remote_login"
	RefusedStopKey     = "stop_key"
	RefusedNoTerminal  = "no_terminal"
)

type Refusal struct{ Reason string }

func (r Refusal) Error() string {
	switch r.Reason {
	case RefusedMultiplexer:
		return "Biv can't use the Mac from a terminal multiplexer. Open Biv directly in a terminal app."
	case RefusedRemoteLogin:
		return "Biv can't use this Mac from a remote login. Open Biv in a terminal on the Mac itself."
	case RefusedStopKey:
		return "Biv could not set up its stop key, so it controls nothing on this Mac."
	case RefusedNoTerminal:
		return "Biv could not find the terminal app it runs in, so it can't use this Mac."
	}
	return "Biv can't use this Mac from where it runs."
}

type HelloResult struct {
	Version int `json:"version"`
}

type App struct {
	BundleID string `json:"bundle_id"`
	Name     string `json:"name"`
}

type AppsResult struct {
	Apps []App `json:"apps"`
}

type Window struct {
	App string `json:"app"`
}

type AXNode struct {
	Ref         string   `json:"ref"`
	Role        string   `json:"role"`
	Subrole     string   `json:"subrole,omitempty"`
	Title       string   `json:"title,omitempty"`
	Description string   `json:"description,omitempty"`
	Identifier  string   `json:"identifier,omitempty"`
	Value       string   `json:"value,omitempty"`
	Children    []AXNode `json:"children,omitempty"`
}

type Shot struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

type ObserveResult struct {
	Tree       AXNode `json:"tree"`
	Screenshot Shot   `json:"screenshot"`
}

type ActionKind string

const (
	Press    ActionKind = "press"
	SetValue ActionKind = "set_value"
	Focus    ActionKind = "focus"
	Click    ActionKind = "click"
	Type     ActionKind = "type"
	Key      ActionKind = "key"
	Scroll   ActionKind = "scroll"
)

type Action struct {
	App    string     `json:"app"`
	Action ActionKind `json:"action"`
	Ref    string     `json:"ref,omitempty"`
	X      *int       `json:"x,omitempty"`
	Y      *int       `json:"y,omitempty"`
	Text   string     `json:"text,omitempty"`
	Key    string     `json:"key,omitempty"`
	DeltaX int        `json:"delta_x,omitempty"`
	DeltaY int        `json:"delta_y,omitempty"`
}

type Target struct {
	Origin      string `json:"origin,omitempty"`
	BundleID    string `json:"bundle_id"`
	Role        string `json:"role"`
	Subrole     string `json:"subrole"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Identifier  string `json:"identifier"`
	SecureField bool   `json:"secure_field"`
}

type ActResult struct {
	Applied bool `json:"applied"`
}

type Pane string

const (
	Accessibility   Pane = "accessibility"
	ScreenRecording Pane = "screen_recording"
)

type OpenPermission struct {
	Pane Pane `json:"pane"`
}

type Event struct {
	Method      string
	Permissions Permissions
}
