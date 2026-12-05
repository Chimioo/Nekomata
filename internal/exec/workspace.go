package exec

import "nekomata/internal/sandbox"

// WorkspaceSession is re-exported for existing callers (tool/agent/tests).
// The guard definition lives in sandbox so workspace routing does not have to
// depend on the exec package (Plan 13 S1 layering).
type WorkspaceSession = sandbox.WorkspaceSession
