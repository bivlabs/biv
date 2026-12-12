package release

import (
	"debug/buildinfo"
	"debug/macho"
	"strconv"
)

func identity(member, module string, e *Entry) Reason {
	m, err := macho.Open(member)
	if err != nil {
		return InvalidMachO
	}
	defer m.Close()
	if m.Type != macho.TypeExec {
		return InvalidMachO
	}
	switch m.Cpu {
	case macho.CpuArm64:
		e.Architecture = "arm64"
	case macho.CpuAmd64:
		e.Architecture = "amd64"
	default:
		e.Architecture = m.Cpu.String()
	}
	if module == "" {
		return OK
	}
	info, err := buildinfo.ReadFile(member)
	if err != nil {
		return InvalidIdentity
	}
	id := GoIdentity{Command: info.Path, ModuleVersion: info.Main.Version}
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			id.Revision = s.Value
		case "vcs.modified":
			modified, err := strconv.ParseBool(s.Value)
			if err != nil {
				return InvalidIdentity
			}
			id.Modified = &modified
		}
	}
	e.Go = &id
	if info.Main.Path != module || info.Path != module+"/cmd/"+e.Program {
		return InvalidIdentity
	}
	return OK
}
