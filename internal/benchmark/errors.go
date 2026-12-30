package benchmark

import "errors"

var errGit = errors.New("git")

// Internal only: keep the run open and its runtime identity for reconciliation.
// No cookie, process environment, or filesystem path belongs in this error.
var errProcessReconciliation = errors.New("benchmark process requires reconciliation")
