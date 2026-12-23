// block-kit is the mitstack block-operator contract, kept as one
// implementation every operator imports rather than as copies kept in sync
// by hand. Beside the kit's own healthz module it requires nothing beyond the
// standard library, with two exceptions from the Go team: golang.org/x/crypto
// and the golang.org/x/sys it builds on, since hand-written cryptography is a
// security risk, and golang.org/x/net for the Public Suffix List a reach
// template is checked against.
module github.com/mitstack-eu/block-kit

go 1.26.0

toolchain go1.27.5

require (
	github.com/mitstack-eu/block-kit/helpers/healthz v0.1.0
	golang.org/x/crypto v0.60.0
	golang.org/x/net v0.64.0
)

require golang.org/x/sys v0.50.0 // indirect
