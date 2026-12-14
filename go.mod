// block-kit is the mitstack block-operator contract, kept as one
// implementation every operator imports rather than as copies kept in sync
// by hand. Beyond the standard library it requires the kit's own egressnames
// module and one exception, golang.org/x/crypto and the golang.org/x/sys it
// builds on: hand-written cryptography is a security risk, and this library
// is the Go team's own.
module github.com/mitstack-eu/block-kit

go 1.26.0

toolchain go1.27.5

require (
	github.com/mitstack-eu/block-kit/helpers/egressnames v0.1.0
	golang.org/x/crypto v0.59.0
)

require golang.org/x/sys v0.50.0 // indirect

replace github.com/mitstack-eu/block-kit/helpers/egressnames => ./helpers/egressnames
