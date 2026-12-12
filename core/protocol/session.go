package protocol

type Change struct {
	Seq uint64 `json:"seq"`
}

type Empty struct{}

type BlobRef string

type ClientInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type EngineInfo struct {
	Version string `json:"version"`
}

type InitializeParams struct {
	Protocol     string     `json:"protocol"`
	Client       ClientInfo `json:"client"`
	Features     []Feature  `json:"features"`
	Experimental bool       `json:"experimental,omitempty"`
	Credential   string     `json:"credential,omitempty"`
}

type InitializeResult struct {
	Language      string     `json:"language,omitempty" wirevalues:"[\"ko\",\"en\"]"`
	Protocol      string     `json:"protocol"`
	Engine        EngineInfo `json:"engine"`
	Features      []Feature  `json:"features"`
	Incarnation   string     `json:"incarnation,omitempty"`
	PicturesLocal bool       `json:"pictures_local,omitempty"`
}

type AttachParams struct {
	After       *uint64 `json:"after,omitempty"`
	Incarnation string  `json:"incarnation,omitempty"`
}

type AttachMode string

const (
	AttachReplay   AttachMode = "replay"
	AttachSnapshot AttachMode = "snapshot"
)

type AttachResult struct {
	Mode        AttachMode `json:"mode"`
	From        uint64     `json:"from,omitempty"`
	Seq         uint64     `json:"seq"`
	Snapshot    *Snapshot  `json:"snapshot,omitempty"`
	Incarnation string     `json:"incarnation,omitempty"`
}

type Snapshot struct {
	Threads   []Thread        `json:"threads"`
	Running   []Turn          `json:"running"`
	Approvals []Approval      `json:"approvals"`
	Questions []Question      `json:"questions"`
	Slots     []ModelSlot     `json:"slots,omitempty"`
	Quota     []QuotaWindow   `json:"quota,omitempty"`
	Auth      []AuthState     `json:"auth,omitempty"`
	Computer  *Computer       `json:"computer,omitempty"`
	Provider  string          `json:"provider,omitempty"`
	Removed   []ThreadRemoved `json:"removed,omitempty"`
}

type BlobReadParams struct {
	Blob   BlobRef `json:"blob"`
	Offset int64   `json:"offset,omitempty"`
	Length int     `json:"length,omitempty"`
}

type BlobReadResult struct {
	Data []byte `json:"data"`
	Size int64  `json:"size"`
	EOF  bool   `json:"eof"`
}

type BlobUploadParams struct {
	RequestKey string   `json:"request_key"`
	Thread     ThreadID `json:"thread"`
	Type       string   `json:"type"`
	Size       int64    `json:"size"`
	SHA256     string   `json:"sha256"`
	Offset     int64    `json:"offset"`
	Data       []byte   `json:"data"`
	Last       bool     `json:"last"`
}

type BlobUploadResult struct {
	Ref      BlobRef `json:"ref,omitempty"`
	Received int64   `json:"received"`
}

type SettingsLanguageParams struct {
	RequestKey string `json:"request_key"`
	Language   string `json:"language"`
}

type SettingsUpdated struct {
	Change
	Language      string `json:"language"`
	PicturesLocal *bool  `json:"pictures_local,omitempty"`
}

type CancelParams struct {
	ID string `json:"id"`
}

type ProgressParams struct {
	Change
	Token   string   `json:"token"`
	Display *Display `json:"display,omitempty"`
	Done    int      `json:"done,omitempty"`
	Total   int      `json:"total,omitempty"`
}
