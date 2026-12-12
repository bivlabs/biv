package quota

import "time"

const FreshFor = 30 * time.Second

type Recorder interface {
	List() ([]Status, error)
	Record(status Status) error
	Routing() ([]Status, error)
}
