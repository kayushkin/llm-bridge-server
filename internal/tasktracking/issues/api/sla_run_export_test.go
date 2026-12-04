package api

// RunSLAExportNow runs one export job on the calling goroutine, so a test
// can change what the job reads between its being accepted and its rows
// being collected.
func (a *API) RunSLAExportNow(exportID string) { a.runSLAExport(exportID) }
