package conda

import (
	"os"
	"os/exec"
	"path/filepath"
)

const (
	executable   = "conda-lock"
	lockFileName = "conda-lock.yml"
)

type ICmdFactory interface {
	MakeLockCmd(manifestFile string) (*exec.Cmd, error)
}

type IExecPath interface {
	LookPath(file string) (string, error)
}

type ExecPath struct{}

func (ExecPath) LookPath(file string) (string, error) {
	return exec.LookPath(file)
}

type CmdFactory struct {
	execPath IExecPath
}

func (cmdf CmdFactory) MakeLockCmd(manifestFile string) (*exec.Cmd, error) {
	condaLockPath, err := cmdf.execPath.LookPath(executable)
	if err != nil {
		return nil, err
	}

	manifestFile = filepath.Clean(manifestFile)

	return &exec.Cmd{
		Path: condaLockPath,
		Args: []string{
			executable,
			"lock",
			"--file", filepath.Base(manifestFile),
			"--lockfile", lockFileName,
		},
		Dir: filepath.Dir(manifestFile),
		Env: os.Environ(),
	}, nil
}
