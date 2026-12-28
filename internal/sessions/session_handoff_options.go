package sessions

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/kayushkin/llm-bridge-server/internal/access/grantcheck"
	"github.com/kayushkin/llm-bridge-server/internal/harness"
	"github.com/kayushkin/llm-bridge-server/internal/harnesscatalog"
	"github.com/kayushkin/llm-bridge-server/internal/httpjson"
	"github.com/kayushkin/llm-bridge-server/internal/store"
	"github.com/kayushkin/llm-bridge-server/internal/usagerefusals"
	"github.com/kayushkin/llm-bridge/msg"
)

// HandleSessionHandoffOptions is GET /sessions/{id}/handoff-options: every
// instance the session could run on, each with why it cannot when it cannot,
// how loaded its machine is and whether its subscription is used up. It is
// asked with the checks POST /sessions/{id}/handoff makes, so what it offers
// is what that route takes.
func (s *Service) HandleSessionHandoffOptions(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	session, err := s.Store.GetSession(sessionID)
	if err != nil {
		httpjson.WriteSessionReadError(w, sessionID, err)
		return
	}
	options, err := s.handoffOptions(r.Context(), session)
	if err != nil {
		httpjson.WriteJSONError(w, http.StatusInternalServerError, "handoff_options_unavailable", err.Error())
		return
	}
	httpjson.WriteJSON(w, options)
}

func (s *Service) handoffOptions(ctx context.Context, session *store.Session) (msg.SessionHandoffOptions, error) {
	current, err := s.runsOn(session)
	if err != nil {
		return msg.SessionHandoffOptions{}, err
	}
	answer := msg.SessionHandoffOptions{SessionID: session.SessionID, Current: current, UsageLimit: usageLimitRefusing(session), Options: []msg.SessionHandoffOption{}}
	if refusal := checkSessionCanBeHandedOff(session); refusal != nil {
		answer.RefusedBecause = refusal.Error()
	}
	if answer.UsageLimit != nil {
		answer.UsageLimitIsForModelOnly = usagerefusals.HoldsOneModelOnly(*answer.UsageLimit)
		unanswered, err := s.messageRefusedForUsageLimit(session)
		if err != nil {
			return msg.SessionHandoffOptions{}, err
		}
		answer.HasUnansweredMessage = unanswered != nil
	}

	instances, err := s.HarnessStore().ListInstances()
	if err != nil {
		return msg.SessionHandoffOptions{}, fmt.Errorf("list the instances: %w", err)
	}
	readings, err := s.Store.LatestMachineStats()
	if err != nil {
		return msg.SessionHandoffOptions{}, err
	}
	dispatch, err := s.dispatchGrantsOfSession(ctx, session)
	if err != nil {
		return msg.SessionHandoffOptions{}, err
	}
	files, err := s.filesOfSessionByMachine(session, current)
	if err != nil {
		return msg.SessionHandoffOptions{}, err
	}
	runs := runsOnHarness{service: s, session: session, byHarness: map[msg.Harness]runOnHarness{}}
	for _, listed := range instances {
		isCurrent := listed.ID == session.InstanceID
		if _, hasNoSessions := harnesscatalog.OneShotOnlyHarnesses[listed.HarnessType]; !isCurrent && (!listed.Enabled || hasNoSessions) {
			continue
		}
		instance, err := s.HarnessStore().GetInstanceWithMachine(listed.ID)
		if err != nil {
			return msg.SessionHandoffOptions{}, fmt.Errorf("read instance %s: %w", listed.ID, err)
		}
		option, err := s.handoffOptionOn(ctx, session, instance, isCurrent, readings, dispatch, &runs)
		if err != nil {
			return msg.SessionHandoffOptions{}, err
		}
		if option.UnavailableBecause == "" {
			if option.Files, err = files(instance.MachineID); err != nil {
				return msg.SessionHandoffOptions{}, err
			}
		}
		option.UsageLimitReached = s.usageLimitReachedFor(ctx, option.RunsOn, current, answer.UsageLimit)
		answer.Options = append(answer.Options, option)
	}
	return answer, nil
}

// filesOfSessionByMachine says what of the session's folder is on each
// machine, as planConversationAndFolder would find it, asking once a machine.
func (s *Service) filesOfSessionByMachine(session *store.Session, current msg.SessionRunsOn) (func(machineID string) (msg.SessionHandoffFiles, error), error) {
	instance, err := s.HarnessStore().GetInstanceWithMachine(session.InstanceID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("read instance %s: %w", session.InstanceID, err)
	}
	folder, _ := harness.WorkingDirForSession(session, instance)
	known := map[string]msg.SessionHandoffFiles{current.MachineID: msg.SessionHandoffFilesSame}
	return func(machineID string) (msg.SessionHandoffFiles, error) {
		if files, asked := known[machineID]; asked {
			return files, nil
		}
		files := msg.SessionHandoffFilesAbsent
		if folder != "" && current.MachineID != "" {
			_, matches, err := s.MachineRoutes.MatchingRepositoryFolder(current.MachineID, folder, machineID)
			if err != nil {
				return "", fmt.Errorf("find the folder on %s that matches %s: %w", machineID, folder, err)
			}
			if matches {
				files = msg.SessionHandoffFilesMatchingFolder
			}
		}
		known[machineID] = files
		return files, nil
	}, nil
}

// dispatchGrantsOfSession is where the session's principal may run, nil for a
// session that runs as nobody, which no grant holds.
func (s *Service) dispatchGrantsOfSession(ctx context.Context, session *store.Session) (*grantcheck.DispatchGrants, error) {
	if session.PrincipalID == "" {
		return nil, nil //nolint:nilnil // Nobody's session is held to no grants.
	}
	subject, err := s.grantSubjectOfSession(session)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	grants, err := s.GrantChecker.DispatchGrantsOf(ctx, subject)
	if err != nil {
		return nil, fmt.Errorf("read where %s may run sessions: %w", subject, err)
	}
	return &grants, nil
}

func (s *Service) handoffOptionOn(ctx context.Context, session *store.Session, instance *msg.Instance, isCurrent bool, readings map[string]msg.MachineStats, dispatch *grantcheck.DispatchGrants, runs *runsOnHarness) (msg.SessionHandoffOption, error) {
	placed, err := s.placementOptionFor(ctx, *instance, readings, false)
	if err != nil {
		return msg.SessionHandoffOption{}, err
	}
	if dispatch != nil && !dispatch.Permits(instance.ID, instance.MachineID) {
		placed.refusedByGrants = "the principal's grants do not allow it: " + dispatch.Describe()
	}
	run := runs.on(ctx, instance)
	option := msg.SessionHandoffOption{
		RunsOn: msg.SessionRunsOn{Harness: instance.HarnessType, InstanceID: instance.ID, MachineID: instance.MachineID,
			MachineName: instance.Machine.Name, Model: run.model},
		IsCurrentInstance:    isCurrent,
		AvailableMemoryBytes: max(placed.availableMemoryBytes, 0),
		Sessions:             placed.sessions,
		BusyBecause:          placed.whyBusy(),
	}
	option.UnavailableBecause = s.whyInstanceCannotTake(session, instance, placed, run)
	if option.UnavailableBecause != "" || isCurrent {
		return option, nil
	}
	_, option.CarriesOnEarlierConversation, err = s.earlierConversationOn(session, instance)
	return option, err
}

// whyInstanceCannotTake says what stands in the way of running the session on
// the instance, and is empty when nothing does.
func (s *Service) whyInstanceCannotTake(session *store.Session, instance *msg.Instance, placed placementOption, run runOnHarness) string {
	if refusal := checkInstanceTakesHandoffs(session, instance); refusal != nil {
		return refusal.Error()
	}
	if why := placed.whyNot(nil); why != "" {
		return why
	}
	if run.refusal != nil {
		return run.refusal.Error()
	}
	next := *run.next
	next.InstanceID = instance.ID
	if refusal := s.MachineRoutes.CheckComputerUse(&next, instance, s.Harness.RunnerComputerUse); refusal != nil {
		return refusal.Error()
	}
	return ""
}

// runsOnHarness keeps how the session would run on each harness: the settings
// do not depend on which of a harness's instances it goes to.
type runsOnHarness struct {
	service   *Service
	session   *store.Session
	byHarness map[msg.Harness]runOnHarness
}

type runOnHarness struct {
	next    *store.Session
	model   string
	refusal error
}

func (runs *runsOnHarness) on(ctx context.Context, instance *msg.Instance) runOnHarness {
	if run, known := runs.byHarness[instance.HarnessType]; known {
		return run
	}
	var run runOnHarness
	run.next, run.refusal = runs.service.sessionAsItWouldRunOn(ctx, runs.session, instance, "")
	if run.refusal == nil {
		run.model, run.refusal = modelOfSession(run.next)
	}
	runs.byHarness[instance.HarnessType] = run
	return run
}

// usageLimitReachedFor says which limit holds a session that would run so, as
// far as anyone knows: the one the session itself was refused for, while it
// lasts, or one usage-store reads as used up. Empty when neither does.
func (s *Service) usageLimitReachedFor(ctx context.Context, option, current msg.SessionRunsOn, refusedFor *msg.StatusRateLimit) string {
	usageProvider, billed := harnesscatalog.HarnessUsageProvider[option.Harness]
	if !billed {
		return ""
	}
	if refusedFor != nil && usageProvider == harnesscatalog.HarnessUsageProvider[current.Harness] &&
		(refusedFor.ResetsAt == 0 || time.Now().Unix() < refusedFor.ResetsAt) &&
		(!usagerefusals.HoldsOneModelOnly(*refusedFor) || option.Model == current.Model) {
		return describeUsageLimit(*refusedFor) + " reached"
	}
	router := s.OneShotRouter()
	if router == nil || router.Limits == nil {
		return ""
	}
	exhausted, err := router.Limits.ExhaustedWindow(ctx, usageProvider)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			log.Printf("[handoff] ERROR usage-store's limits for %s could not be read, so no option shows them: %v", usageProvider, err)
		}
		return ""
	}
	return exhausted
}
