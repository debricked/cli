package conda

import (
	"regexp"
	"strings"

	"github.com/debricked/cli/internal/resolution/job"
	"github.com/debricked/cli/internal/resolution/pm/util"
)

const (
	executableNotFoundErrRegex = `executable file not found`
)

type Job struct {
	job.BaseJob
	cmdFactory ICmdFactory
}

func NewJob(file string, cmdFactory ICmdFactory) *Job {
	return &Job{
		BaseJob:    job.NewBaseJob(file),
		cmdFactory: cmdFactory,
	}
}

func (j *Job) Run() {
	status := "generating " + lockFileName
	j.SendStatus(status)

	lockCmd, err := j.cmdFactory.MakeLockCmd(j.GetFile())
	if err != nil {
		j.handleError(j.createError(err.Error(), "", status))

		return
	}

	if output, err := lockCmd.Output(); err != nil {
		exitErr := j.GetExitError(err, string(output))
		errorMessage := strings.Join([]string{string(output), exitErr.Error()}, "")
		j.handleError(j.createError(errorMessage, lockCmd.String(), status))

		return
	}
}

func (j *Job) createError(errorStr string, cmd string, status string) job.IError {
	cmdError := util.NewPMJobError(errorStr)
	cmdError.SetCommand(cmd)
	cmdError.SetStatus(status)

	return cmdError
}

func (j *Job) handleError(cmdError job.IError) {
	if regexp.MustCompile(executableNotFoundErrRegex).MatchString(cmdError.Error()) {
		cmdError.SetDocumentation(j.GetExecutableNotFoundErrorDocumentation(executable))
	}
	j.Errors().Append(cmdError)
}
