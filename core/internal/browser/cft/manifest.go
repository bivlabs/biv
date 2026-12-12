package cft

const version = "158.0.8127.88"

type release struct {
	platform string
	size     int64
	digest   string
}

var pins = map[string]release{
	"arm64": {"mac-arm64", 200337306, "6caf16b007aafaf6d4a4db252262be8ebbf0d91a2af005257e388996dbe463d6"},
	"amd64": {"mac-x64", 213548436, "4529a2bdbea10cf69f79b8b0ff43a5a23e8dc8b033da85cbe873afb81855579a"},
}

func (p release) url() string {
	return "https://storage.googleapis.com/chrome-for-testing-public/" + version + "/" + p.platform + "/chrome-" + p.platform + ".zip"
}
