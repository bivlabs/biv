//go:build !darwin

package loginstart

func New() (Registrar, error) {
	return nil, ErrUnsupported
}
