package protocol

type WorkspacePath struct {
	Path string `json:"path"`
	Dir  bool   `json:"dir"`
}

type WorkspacePathQuery struct {
	Query  string
	Folder bool
	Dir    string
	Prefix string
	Limit  int
}
