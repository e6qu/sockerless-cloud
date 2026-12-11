package sim

import "embed"

// ProcImageSource is the procimage package's source, which the node agent's
// guestinit compiles on the engine to read a guest process's memory image.
//
//go:embed procimage/*.go
var ProcImageSource embed.FS
