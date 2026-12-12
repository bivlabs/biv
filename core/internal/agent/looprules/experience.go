package looprules

type ExperienceLevel string

const (
	Novice      ExperienceLevel = "novice"
	Some        ExperienceLevel = "some"
	Experienced ExperienceLevel = "experienced"
)

type Experience struct {
	Inferred   ExperienceLevel `json:"inferred,omitempty"`
	Correction ExperienceLevel `json:"correction,omitempty"`
}

func (e Experience) Level() ExperienceLevel {
	for _, level := range [...]ExperienceLevel{e.Correction, e.Inferred} {
		switch level {
		case Novice, Some, Experienced:
			return level
		}
	}
	return Novice
}

func (e Experience) Update(inferred, correction ExperienceLevel) Experience {
	switch inferred {
	case Novice, Some, Experienced:
		e.Inferred = inferred
	}
	switch correction {
	case Novice, Some, Experienced:
		e.Correction = correction
	}
	return e
}
