package protocol

import (
	"fmt"
	"strings"
)

const (
	FolderSkillsAllowed   = "allowed"
	FolderSkillsDeclined  = "declined"
	FolderSkillsUndecided = "undecided"
	FolderSkillsUserRoot  = "user_root"
)

type FolderSkills struct {
	Workspace string          `json:"workspace"`
	Folder    string          `json:"folder"`
	Decision  string          `json:"decision"`
	Count     int             `json:"count"`
	Skills    []FolderSkillID `json:"skills"`
}

type FolderSkillID struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (f FolderSkills) Validate(workspace string) error {
	switch f.Decision {
	case FolderSkillsAllowed, FolderSkillsDeclined, FolderSkillsUndecided, FolderSkillsUserRoot:
	default:
		return fmt.Errorf("%w: unknown folder skills decision", ErrProtocol)
	}
	if f.Workspace != workspace || f.Count < 0 || len(f.Skills) > f.Count {
		return fmt.Errorf("%w: the folder skills status does not match the folder", ErrProtocol)
	}
	return nil
}

func (f FolderSkills) Names(limit int) string {
	var names []string
	for i, s := range f.Skills {
		if i == limit {
			break
		}
		name := s.Name
		if name == "" {
			name = s.ID
		}
		names = append(names, name)
	}
	if more := f.Count - len(names); more > 0 {
		names = append(names, fmt.Sprintf("%d more", more))
	}
	return strings.Join(names, ", ")
}
