package processes

import (
	"path/filepath"
	"slices"

	"github.com/bivlabs/biv/core/internal/store/recordlog"
)

func (m *Manager) Problems() []recordlog.Problem {
	m.mu.Lock()
	defer m.mu.Unlock()
	problems := slices.Clone(m.problems)
	slices.SortFunc(problems, func(a, b recordlog.Problem) int {
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		if a.File < b.File {
			return -1
		}
		if a.File > b.File {
			return 1
		}
		return 0
	})
	return problems
}

func (m *Manager) Release(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.problems = slices.DeleteFunc(m.problems, func(problem recordlog.Problem) bool { return problem.ID == id })
	m.heldWorkspaces, m.opaqueHold = make(map[string]bool), false
	for _, problem := range m.problems {
		if problem.Attributed {
			m.heldWorkspaces[filepath.Clean(problem.Workspace)] = true
		} else {
			m.opaqueHold = true
		}
	}
}

func (m *Manager) noteProblem(problem recordlog.Problem) {
	m.problems = append(m.problems, problem)
	m.quarantined[problem.ID] = true
	if problem.Attributed {
		m.reservedStarts[startKey{problem.OwnerRunID, problem.RequestID}] = true
		m.heldWorkspaces[filepath.Clean(problem.Workspace)] = true
	} else {
		m.opaqueHold = true
	}
}
