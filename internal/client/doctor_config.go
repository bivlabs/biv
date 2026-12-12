package client

type DoctorConfig struct {
	Socket           string
	RegistrationPath string
	CapabilityFile   string
	Workspace        string
	BoundSocket      string
	ExplicitSocket   bool
	RemoteWorkspace  bool
	BivCore          string
}
