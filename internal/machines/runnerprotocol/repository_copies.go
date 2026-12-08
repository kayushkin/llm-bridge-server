package runnerprotocol

// RunnerMsgRepositoryCopies carries the runner's reading of every git work
// tree directly under its user's ~/repos (package repositorycopies), in
// RunnerMessage.RepositoryCopies. Runner → server, at connect and every ten
// minutes. The server files it under the machine the runner's token belongs
// to, replacing the one before.
const RunnerMsgRepositoryCopies RunnerMessageType = "repository_copies"
