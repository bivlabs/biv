package signin

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
)

type Program struct{ cmd *exec.Cmd }

func New(argv []string, env map[string]string) (*Program, error) {
	if len(argv) == 0 || !filepath.IsAbs(argv[0]) {
		return nil, errors.New("the sign-in program is not named by an absolute path")
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = os.Environ()
	for key, value := range env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	return &Program{cmd: cmd}, nil
}

func (p *Program) Run() error            { return p.cmd.Run() }
func (p *Program) SetStdin(r io.Reader)  { p.cmd.Stdin = r }
func (p *Program) SetStdout(w io.Writer) { p.cmd.Stdout = w }
func (p *Program) SetStderr(w io.Writer) { p.cmd.Stderr = w }
