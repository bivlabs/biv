package looprules

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

var errTasteReference = errors.New("invalid design reference")

func bivTaste(c Choice) bool {
	return c.Class == "taste" && (c.Provenance == "files" || c.Provenance == "technical_default")
}

func webReference(ref string) bool {
	return strings.HasPrefix(ref, "http://") || strings.HasPrefix(ref, "https://")
}

func (b Brief) validateReference(c Choice) error {
	ref := c.Reference
	switch {
	case ref == "" && bivTaste(c):
		return fmt.Errorf("%w: taste choice %q chosen by Biv needs a reference: the URL of a study reference read in this run or an existing workspace file; without one, record the choice after reading one, or put it in open_choices", errTasteReference, c.ID)
	case ref == "":
		return nil
	case webReference(ref):
		if b.Study != nil && slices.ContainsFunc(b.Study.References, func(r StudyReference) bool { return studyAddress(r.URL) == studyAddress(ref) }) {
			return nil
		}
	case utf8.RuneCountInString(ref) <= 2048 && ref != "." && filepath.IsLocal(ref) && path.Clean(ref) == ref:
		return nil
	}
	return fmt.Errorf("%w: choice %q must cite the URL of one of this brief's study references or a clean workspace-relative path", errTasteReference, c.ID)
}

func (b Brief) CheckReferences(exists func(string) bool, read []string) error {
	seen := readAddresses(read)
	for _, c := range b.Choices {
		switch ref := c.Reference; {
		case ref == "":
		case webReference(ref):
			if !seen[studyAddress(ref)] {
				return fmt.Errorf("%w: choice %q cites %s, which this run has not read; read that page first, then call set_brief again", errTasteReference, c.ID, ref)
			}
		case !exists(ref):
			return fmt.Errorf("%w: choice %q cites %q, which is not in the workspace", errTasteReference, c.ID, ref)
		}
	}
	return nil
}
