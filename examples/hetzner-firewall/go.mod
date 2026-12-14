module github.com/mitstack-eu/block-kit/examples/hetzner-firewall

go 1.26.0

require github.com/mitstack-eu/block-kit v0.4.0

require (
	golang.org/x/crypto v0.59.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
)

// These lines build the example against the kit beside it; a copy deletes them and runs go mod tidy.
replace (
	github.com/mitstack-eu/block-kit => ../..
	github.com/mitstack-eu/block-kit/helpers/egressnames => ../../helpers/egressnames
)
