// Package steward carries the steward's pass (pass.py) into the binary, so
// `comebye steward pass` and the server's steward stage run the copy that
// shipped with this release rather than a checkout's. See README.md.
package steward

import _ "embed"

// Pass is pass.py.
//
//go:embed pass.py
var Pass []byte
