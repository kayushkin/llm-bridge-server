package server

import (
	"fmt"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/automation/backgroundwork"
	"github.com/kayushkin/llm-bridge-server/internal/automation/backgroundwork/workerprograms"
	"github.com/kayushkin/llm-bridge-server/internal/config"
	"github.com/kayushkin/llm-bridge-server/internal/httproutes"
)

// composeWorkerPrograms builds the background work tasks that run the worker
// programs deploy.sh installs. Each run reaches this server at the address a
// harness child gets (httproutes.PublicBaseURL of the listen address), with a
// token minted by the login service for the task's own principal.
func (s *Server) composeWorkerPrograms() {
	programs, err := workerprograms.New(workerprograms.Dependencies{
		Store:                  s.store,
		PrincipalStore:         func() workerprograms.PrincipalStore { return s.principalStore },
		ServicePrincipalTokens: s.login,
		ServerURL:              func() string { return httproutes.PublicBaseURL(s.cfg.ListenAddr) },
		ProgramsDirectory: func() string {
			return s.settings.String(config.SettingBackgroundWorkProgramsDirectory)
		},
		StartSessionsAsPrincipalID: func() string {
			return s.settings.String(config.SettingSchedulerAgentJobPrincipalID)
		},
		ProcessStartedAt: time.Now(),
	})
	if err != nil {
		panic(fmt.Sprintf("background work: %v", err))
	}
	s.workerPrograms = programs
}

// WorkerProgramTasks answers the scheduled tasks that run the worker
// programs, for the server's background work registry.
func (s *Server) WorkerProgramTasks() []backgroundwork.Task {
	return s.workerPrograms.Tasks()
}

// RevokeBackgroundWorkTokensFromEarlierStarts revokes every token an earlier
// process of this server issued for a worker program's task. Call it at
// start, before the scheduler runs anything.
func (s *Server) RevokeBackgroundWorkTokensFromEarlierStarts() error {
	return s.workerPrograms.RevokeTokensIssuedBeforeThisStart()
}
