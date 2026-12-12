package settings

type Settings struct {
	OutputPath string
	Title      string
	Retries    int
}

func DefaultSettings() Settings {
	return Settings{OutputPath: "unset", Title: "unset", Retries: 0}
}
