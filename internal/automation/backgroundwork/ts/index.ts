// The Background work contract's generated wire types (tygo.yaml). Task and
// Registry are rendered too, because tygo renders a whole file, but they hold
// functions and never cross the wire, so they are not exported here.
export type { Group, JobView, Kind, RunView, SwitchedBy, TaskView, View } from "./background-work";
export {
  GroupModels, GroupProjectsAndWork, GroupRecords, GroupSessions, GroupUpkeep,
  KindContinuous, KindScheduled,
  SwitchedByModelRole, SwitchedByNothing, SwitchedBySchedulerJob, SwitchedBySetting,
} from "./background-work";
