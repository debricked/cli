package conda

import (
	"errors"
	"testing"

	jobTestdata "github.com/debricked/cli/internal/resolution/job/testdata"
	"github.com/debricked/cli/internal/resolution/pm/conda/testdata"
	"github.com/stretchr/testify/assert"
)

func TestNewJob(t *testing.T) {
	j := NewJob("file", testdata.CmdFactoryMock{})
	assert.Equal(t, "file", j.GetFile())
	assert.False(t, j.Errors().HasError())
}

func TestRunCmdErrExecutableNotFound(t *testing.T) {
	execErr := errors.New("exec: \"conda-lock\": executable file not found in $PATH")
	j := NewJob("file", testdata.CmdFactoryMock{Err: execErr})

	go jobTestdata.WaitStatus(j)
	j.Run()

	errs := j.Errors().GetAll()
	assert.Len(t, errs, 1)
	assert.Contains(t, errs[0].Error(), "executable file not found")
	assert.Contains(t, errs[0].Documentation(), "conda-lock wasn't found")
}

func TestRunLockCmdFailure(t *testing.T) {
	j := NewJob("file", testdata.CmdFactoryMock{Name: "false"})

	go jobTestdata.WaitStatus(j)
	j.Run()

	errs := j.Errors().GetAll()
	assert.Len(t, errs, 1)
	assert.Equal(t, "generating conda-lock.yml", errs[0].Status())
	assert.NotContains(t, errs[0].Documentation(), "wasn't found")
}

func TestRunSuccess(t *testing.T) {
	j := NewJob("file", testdata.CmdFactoryMock{Name: "echo", Arg: "ok"})

	go jobTestdata.WaitStatus(j)
	j.Run()

	assert.False(t, j.Errors().HasError())
}
